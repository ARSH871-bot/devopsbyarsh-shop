# Service Testing

The OpenTelemetry Demo uses traced-based testing to validate the
functionality of the services and the traces they generate.

The trace-based tests will each service and validate the traces they
generate and stored in Jaeger, to a known working trace for the same operation.

## Checking that the shop takes orders

`place_order.py` places one order through the shop's public address, as a
customer would. It lists the products, adds one to a new cart, checks out, and
confirms that the order has a number and the right item. It needs only Python 3.

```sh
python3 test/place_order.py                        # http://localhost:8080
python3 test/place_order.py https://shop.example   # any other address
```

It stops at the first step that fails, says what it received, and exits with 1.
A request without an answer fails after 20 seconds. A stack that has just been
started can need more than a minute before it takes its first order.

A pass does not mean that every service works. Orders still go through after
`email`, `kafka`, `accounting` or `fraud-detection` stops, so the check does not
notice a missing confirmation email or an order event that is never processed.
Orders fail without `flagd`, and usually without `otel-collector`.

## Testing services with Trace-based tests

To run the entire test suite of trace-based tests, run the command:

```sh
make run-tracetesting
#or
docker compose run traceBasedTests
```

To run tests for specific services, pass the name of the service as a
parameter (using the folder names located [here](./tracetesting/)):

```sh
make run-tracetesting SERVICES_TO_TEST="service-1 service-2 ..."
#or
docker compose run traceBasedTests "service-1 service-2 ..."
```

For instance, if you need to run the tests for `ad` and `payment`, you can run
them with:

```sh
make run-tracetesting SERVICES_TO_TEST="ad payment"
```
