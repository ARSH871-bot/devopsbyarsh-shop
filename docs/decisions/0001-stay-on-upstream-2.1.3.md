# 1. Stay on upstream release 2.1.3

**Status:** accepted, 31 December 2026

## Context

This repository began as a copy of the OpenTelemetry Demo and ran three versions
of it at once: source from January 2025, release 2.1.3 images in Docker Compose,
and release 1.12.0 images in Kubernetes. Settings and images did not match, and
some services could not be built from the source here.

Upstream has since published 2.2.0, 3.0.0, 3.1.0 and 3.2.0. From 2.2.0 it adds
features that this product has decided not to carry. They reach into the shop
pages, the feature flags, the load generator and the settings, so they would have
to be removed again at every upgrade.

## Decision

Use release 2.1.3 everywhere: source, Compose and Kubernetes. Maintain it here
instead of following newer upstream releases.

2.1.3 is the last release without those features. Compose already runs it, and
its images exist for amd64 and arm64.

## Consequences

- Fixes no longer arrive from upstream. Updating dependencies, base images and
  third-party images is this repository's work.
- A fix from a newer release can still be copied when it is useful. Credit it in
  the commit message.
- Files are imported unchanged from the release tag, and local edits go in
  separate commits, so the difference from upstream stays easy to see.
- Until a service is built here, its upstream 2.1.3 image is used.

The source and Kubernetes have not moved yet. They follow in later steps.

## Settings that differ from the release

| Setting | Release 2.1.3 | Here | Why |
|---|---|---|---|
| flagd | 0.12.8 | 0.20.0 | The flag library in this repository's `product-catalog` needs the newer interface |
| flagd's collector address | no scheme | `http://` | Newer flagd versions send no telemetry without it |
| `FLAGD_CACHE` for `product-catalog` | not set | `disabled` | The first flag value could otherwise stay in use |
| Docker API version in the collector | not set | `1.44` | Docker Engine 29 refuses the older default |
| Linux and PostgreSQL dashboards | two hosted data sources filtered out | one | Neither exists here |
| Quote panel in the demo dashboard | job `quote` | job `opentelemetry-demo/quote` | That is the name the metric arrives with, so the panel would be empty |
| Service details panel in the collector dashboard | query with a fallback | older query, without it | Prometheus rejects the fallback here, so the panel would be empty |
| Grafana | 12.1.0 | 12.2.0 | Already in use here before this decision |

## When to look at this again

- A serious problem in 2.1.3 cannot reasonably be fixed here.
- Upstream makes the added features optional and separate from the shop.
