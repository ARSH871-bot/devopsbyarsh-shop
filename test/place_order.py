#!/usr/bin/python

# Copyright The OpenTelemetry Authors
# SPDX-License-Identifier: Apache-2.0

"""Place one order through the shop's public address and check the result.

    python3 test/place_order.py                        # http://localhost:8080
    python3 test/place_order.py https://shop.example   # any other address

Exits with 0 when the order comes back with an order number and the right item,
and with 1 at the first step that goes wrong. Needs only Python 3.
"""

import argparse
import datetime
import http.client
import json
import sys
import urllib.error
import urllib.request
import uuid

# Longer than the proxy's own 15 second limit, so that a stuck service is
# reported with the proxy's answer instead of a plain timeout.
REQUEST_TIMEOUT_SECONDS = 20


class CheckFailed(Exception):
    pass


def call(method, url, body=None):
    """Send one request and return the decoded JSON answer."""
    request = urllib.request.Request(
        url,
        method=method,
        data=None if body is None else json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(request, timeout=REQUEST_TIMEOUT_SECONDS) as response:
            text = response.read().decode(errors="replace")
    except urllib.error.HTTPError as error:
        answer = error.read().decode(errors="replace").strip()[:200]
        raise CheckFailed(f"{method} {url} returned HTTP {error.code}: {answer}")
    except (OSError, http.client.HTTPException) as error:
        reason = getattr(error, "reason", error)
        if isinstance(reason, TimeoutError):
            reason = f"no answer within {REQUEST_TIMEOUT_SECONDS} seconds"
        raise CheckFailed(f"{method} {url} failed: {reason}")
    try:
        return json.loads(text)
    except ValueError:
        raise CheckFailed(f"{method} {url} did not return JSON: {text[:200]}")


def list_products(shop):
    products = call("GET", f"{shop}/api/products")
    if not isinstance(products, list) or not products or not products[0].get("id"):
        raise CheckFailed(f"expected a list of products, got: {str(products)[:200]}")
    return products


def add_to_cart(shop, customer, item):
    cart = call("POST", f"{shop}/api/cart", {"userId": customer, "item": item})
    if cart.get("items") != [item]:
        raise CheckFailed(f"expected the cart to hold {item}, got: {cart.get('items')}")


def check_out(shop, customer, item):
    order = call("POST", f"{shop}/api/checkout", {
        "userId": customer,
        "email": "someone@example.com",
        "address": {
            "streetAddress": "1600 Amphitheatre Parkway",
            "city": "Mountain View",
            "state": "CA",
            "country": "United States",
            "zipCode": "94043",
        },
        "userCurrency": "USD",
        # A test card that is never out of date.
        "creditCard": {
            "creditCardNumber": "4432-8015-6152-0454",
            "creditCardCvv": 672,
            "creditCardExpirationMonth": 1,
            "creditCardExpirationYear": datetime.date.today().year + 1,
        },
    })
    if not order.get("orderId"):
        raise CheckFailed(f"the order has no order number: {str(order)[:200]}")
    ordered = [
        {"productId": line["item"]["productId"], "quantity": line["item"]["quantity"]}
        for line in order.get("items", [])
    ]
    if ordered != [item]:
        raise CheckFailed(f"expected the order to hold {item}, got: {ordered}")
    return order["orderId"]


def main():
    parser = argparse.ArgumentParser(description="Place one order through the running shop.")
    parser.add_argument("address", nargs="?", default="http://localhost:8080",
                        help="public address of the shop (default: %(default)s)")
    shop = parser.parse_args().address.rstrip("/")
    if not shop.startswith(("http://", "https://")):
        parser.error("the address must start with http:// or https://")

    # A new customer each time, so the cart starts empty.
    customer = str(uuid.uuid4())
    step = "list products"
    try:
        products = list_products(shop)
        item = {"productId": products[0]["id"], "quantity": 1}
        print(f"ok: {step} ({len(products)} found)", flush=True)

        step = "add to cart"
        add_to_cart(shop, customer, item)
        print(f"ok: {step} ({item['productId']}, {products[0].get('name')})", flush=True)

        step = "check out"
        order_id = check_out(shop, customer, item)
        print(f"ok: {step} (order {order_id})", flush=True)
    except CheckFailed as error:
        print(f"FAILED at '{step}': {error}", file=sys.stderr)
        return 1
    except (AttributeError, KeyError, TypeError) as error:
        print(f"FAILED at '{step}': the answer has an unexpected shape: {error!r}", file=sys.stderr)
        return 1
    print(f"PASSED: {shop} takes orders")
    return 0


if __name__ == "__main__":
    sys.exit(main())
