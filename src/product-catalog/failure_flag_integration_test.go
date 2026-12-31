// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	pb "github.com/opentelemetry/opentelemetry-demo/src/product-catalog/genproto/oteldemo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"gopkg.in/yaml.v3"
)

// This test runs the service against the flagd version each deployment pins,
// with the flag file and FLAGD_* settings that deployment uses. The flag
// library and flagd are upgraded separately and have to agree on an API; when
// they do not, the service answers normally and the flag does nothing.
//
// It needs Docker:
//
//	go test -v -tags integration -run TestFailureFlagFollowsFlagd ./...
const (
	repoRoot         = "../.."
	failureFlag      = "productCatalogFailure"
	failureProductID = "OLJCESPC7Z"

	// Kubernetes sets no start order. In a fresh deployment the service was up
	// one to three seconds before flagd.
	flagdDelay = 2 * time.Second

	startTimeout  = 60 * time.Second
	changeTimeout = 10 * time.Second
)

type deployment struct {
	name       string
	flagdImage string
	flags      []byte
	// settings holds the FLAGD_* variables set on product-catalog, other than
	// the address, which the test provides.
	settings []string
}

func TestFailureFlagFollowsFlagd(t *testing.T) {
	binary := buildService(t)

	for _, d := range []deployment{composeDeployment(t), kubernetesDeployment(t)} {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			t.Logf("flagd image %s, product-catalog settings %v", d.flagdImage, d.settings)

			t.Run("flagd starts first", func(t *testing.T) {
				t.Parallel()
				fd := newFlagd(t, d)
				fd.start(t)
				svc := startService(t, binary, d, fd.port)
				checkFlagIsFollowed(t, fd, svc)
			})

			t.Run("service starts first", func(t *testing.T) {
				t.Parallel()
				fd := newFlagd(t, d)
				svc := startService(t, binary, d, fd.port)
				time.Sleep(flagdDelay)
				fd.start(t)
				checkFlagIsFollowed(t, fd, svc)
			})
		})
	}
}

func checkFlagIsFollowed(t *testing.T, fd *flagdServer, svc pb.ProductCatalogServiceClient) {
	t.Helper()
	for _, on := range []bool{false, true, false, true} {
		fd.setFlag(t, on)

		want := codes.OK
		if on {
			want = codes.Internal
		}
		var got codes.Code
		if !eventually(changeTimeout, func() bool {
			_, err := svc.GetProduct(t.Context(), &pb.GetProductRequest{Id: failureProductID})
			got = status.Code(err)
			return got == want
		}) {
			t.Fatalf("flagd serves %s=%t, but GetProduct(%s) returned %v, want %v",
				failureFlag, on, failureProductID, got, want)
		}
	}
}

// flagdServer is a flagd container that reads a flag file the test can change.
type flagdServer struct {
	image string
	name  string
	port  int
	dir   string
	flags []byte
}

func newFlagd(t *testing.T, d deployment) *flagdServer {
	t.Helper()
	dir := t.TempDir()
	// flagd runs as an unprivileged user and t.TempDir is private to this one.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	fd := &flagdServer{
		image: d.flagdImage,
		name:  fmt.Sprintf("product-catalog-flag-test-%d", port),
		port:  port,
		dir:   dir,
		flags: d.flags,
	}
	fd.writeFlags(t, false)
	return fd
}

func (fd *flagdServer) start(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "20", fd.name).CombinedOutput()
			t.Logf("flagd output:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "--force", fd.name).Run()
	})
	out, err := exec.Command("docker", "run", "--detach", "--name", fd.name,
		"--publish", fmt.Sprintf("127.0.0.1:%d:8013", fd.port),
		"--volume", fd.dir+":/etc/flagd",
		fd.image, "start", "--uri", "file:./etc/flagd/demo.flagd.json",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("starting %s: %v\n%s", fd.image, err, out)
	}
	fd.waitUntilServed(t, false, startTimeout)
}

func (fd *flagdServer) setFlag(t *testing.T, on bool) {
	t.Helper()
	fd.writeFlags(t, on)
	fd.waitUntilServed(t, on, changeTimeout)
}

func (fd *flagdServer) writeFlags(t *testing.T, on bool) {
	t.Helper()
	var file map[string]any
	if err := json.Unmarshal(fd.flags, &file); err != nil {
		t.Fatalf("parsing flag file: %v", err)
	}
	flags, _ := file["flags"].(map[string]any)
	flag, ok := flags[failureFlag].(map[string]any)
	if !ok {
		t.Fatalf("the flag file does not define %s", failureFlag)
	}
	flag["defaultVariant"] = map[bool]string{true: "on", false: "off"}[on]

	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fd.dir, "demo.flagd.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitUntilServed asks flagd directly, over the v1 API that every version
// serves, so a slow file change is not mistaken for a fault in the service.
func (fd *flagdServer) waitUntilServed(t *testing.T, want bool, timeout time.Duration) {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/flagd.evaluation.v1.Service/ResolveBoolean", fd.port)
	body := fmt.Sprintf(`{"flagKey":%q,"context":{}}`, failureFlag)

	var last string
	if !eventually(timeout, func() bool {
		res, err := http.Post(url, "application/json", strings.NewReader(body))
		if err != nil {
			last = err.Error()
			return false
		}
		defer func() { _ = res.Body.Close() }()
		data, _ := io.ReadAll(res.Body)
		last = string(data)

		var answer struct {
			Value *bool `json:"value"`
		}
		return json.Unmarshal(data, &answer) == nil && answer.Value != nil && *answer.Value == want
	}) {
		t.Fatalf("flagd did not serve %s=%t within %s; last answer: %s", failureFlag, want, timeout, last)
	}
}

func buildService(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "product-catalog")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("building the service: %v\n%s", err, out)
	}
	return binary
}

func startService(t *testing.T, binary string, d deployment, flagdPort int) pb.ProductCatalogServiceClient {
	t.Helper()
	port := freePort(t)
	var output bytes.Buffer

	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("PRODUCT_CATALOG_PORT=%d", port),
		"FLAGD_HOST=127.0.0.1",
		fmt.Sprintf("FLAGD_PORT=%d", flagdPort),
	)
	cmd.Env = append(cmd.Env, d.settings...)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the service: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("service output:\n%s", output.String())
		}
	})

	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	svc := pb.NewProductCatalogServiceClient(conn)
	ctx, cancel := context.WithTimeout(t.Context(), startTimeout)
	defer cancel()
	if _, err := svc.ListProducts(ctx, &pb.Empty{}, grpc.WaitForReady(true)); err != nil {
		t.Fatalf("the service did not become ready: %v", err)
	}
	return svc
}

func composeDeployment(t *testing.T) deployment {
	t.Helper()
	d := deployment{
		name:  "compose",
		flags: readRepoFile(t, "src/flagd/demo.flagd.json"),
	}
	for line := range strings.Lines(string(readRepoFile(t, ".env"))) {
		if image, ok := strings.CutPrefix(strings.TrimSpace(line), "FLAGD_IMAGE="); ok {
			d.flagdImage = image
		}
	}
	if d.flagdImage == "" {
		t.Fatal(".env does not set FLAGD_IMAGE")
	}

	var file struct {
		Services map[string]struct {
			Environment []string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(readRepoFile(t, "docker-compose.yml"), &file); err != nil {
		t.Fatalf("parsing docker-compose.yml: %v", err)
	}
	service, ok := file.Services["product-catalog"]
	if !ok {
		t.Fatal("docker-compose.yml has no product-catalog service")
	}
	for _, entry := range service.Environment {
		if name, value, ok := strings.Cut(entry, "="); ok {
			d.addSetting(name, value)
		}
	}
	return d
}

func kubernetesDeployment(t *testing.T) deployment {
	t.Helper()
	d := deployment{name: "kubernetes"}

	for _, m := range readManifests(t, "kubernetes/flagd/cm.yaml") {
		if flags, ok := m.Data["demo.flagd.json"]; ok {
			d.flags = []byte(flags)
		}
	}
	for _, m := range readManifests(t, "kubernetes/flagd/deploy.yaml") {
		for _, c := range m.Spec.Template.Spec.Containers {
			if c.Name == "flagd" {
				d.flagdImage = c.Image
			}
		}
	}
	for _, m := range readManifests(t, "kubernetes/productcatalog/deploy.yaml") {
		for _, c := range m.Spec.Template.Spec.Containers {
			for _, e := range c.Env {
				d.addSetting(e.Name, e.Value)
			}
		}
	}
	if d.flagdImage == "" || d.flags == nil {
		t.Fatal("the Kubernetes manifests do not name a flagd image and a flag file")
	}
	return d
}

func (d *deployment) addSetting(name, value string) {
	if strings.HasPrefix(name, "FLAGD_") && name != "FLAGD_HOST" && name != "FLAGD_PORT" {
		d.settings = append(d.settings, name+"="+value)
	}
}

type manifest struct {
	Data map[string]string `yaml:"data"`
	Spec struct {
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string `yaml:"name"`
					Image string `yaml:"image"`
					Env   []struct {
						Name  string `yaml:"name"`
						Value string `yaml:"value"`
					} `yaml:"env"`
				} `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

func readManifests(t *testing.T, path string) []manifest {
	t.Helper()
	var manifests []manifest
	decoder := yaml.NewDecoder(bytes.NewReader(readRepoFile(t, path)))
	for {
		var m manifest
		err := decoder.Decode(&m)
		if errors.Is(err, io.EOF) {
			return manifests
		}
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		manifests = append(manifests, m)
	}
}

func readRepoFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func eventually(timeout time.Duration, done func() bool) bool {
	for deadline := time.Now().Add(timeout); ; time.Sleep(100 * time.Millisecond) {
		if done() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}
