"""ADR-20261212122309: AI gateway calls made while handling a verified
customer's request name that customer; an explicit header wins, and no other
destination ever receives it."""

import asyncio

import httpx
import pytest

from gregale import (
    AsyncGregaleReleaseTransport,
    GregaleReleaseMiddleware,
    GregaleReleaseTransport,
    current_gregale_customer,
    with_gregale_request_context,
)
from gregale.preview import AI_CUSTOMER_HEADER, AIGatewayError, ai_gateway_headers, is_valid_ai_customer

TENANT = "3f2b6c1e-8d4a-4b2f-9c7e-1a2b3c4d5e6f"
TENANT_HEADER = "X-Faas-Platform-Tenant-Id"


def _client(seen: list[str | None]) -> httpx.Client:
    def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.headers.get(AI_CUSTOMER_HEADER))
        return httpx.Response(200, json={})

    return httpx.Client(transport=GregaleReleaseTransport(httpx.MockTransport(handler)))


def test_is_valid_ai_customer() -> None:
    assert is_valid_ai_customer(TENANT)
    assert is_valid_ai_customer("ref:acme")
    assert is_valid_ai_customer("ref:" + "x" * 256)
    for bad in ("acme", "ref:", "ref:" + "x" * 257, "00000000-0000-0000-0000-000000000000", "ref:a\nb"):
        assert not is_valid_ai_customer(bad), bad
    assert ai_gateway_headers(customer="ref:acme") == {AI_CUSTOMER_HEADER: "ref:acme"}
    with pytest.raises(AIGatewayError):
        ai_gateway_headers(customer="acme")


def test_request_context_carries_only_a_verified_tenant_uuid() -> None:
    assert current_gregale_customer() is None
    with with_gregale_request_context({TENANT_HEADER: TENANT.upper()}):
        assert current_gregale_customer() == TENANT
    with with_gregale_request_context({TENANT_HEADER: "not-a-uuid"}):
        assert current_gregale_customer() is None
    assert current_gregale_customer() is None


def test_transport_names_the_customer_only_on_ai_gateway_calls(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GREGALE_OUTBOUND_URL", "http://127.0.0.1:2774/")
    seen: list[str | None] = []
    with _client(seen) as client:
        with with_gregale_request_context({TENANT_HEADER: TENANT}):
            client.post("http://127.0.0.1:2774/i/int-1/v1/chat/completions")
            client.get("http://127.0.0.1:2774/r/route-1/v1/chat/completions")
            client.post("http://127.0.0.1:2774/p/support-reply")
            client.post("http://127.0.0.1:2774/p/x", headers={AI_CUSTOMER_HEADER: "ref:acme"})
            client.get("http://127.0.0.1:2774/healthz")
            client.get("https://api.openai.com/v1/chat/completions")
            client.get("http://billing.svc.gregale/i/int-1")
        client.post("http://127.0.0.1:2774/i/int-1/v1/chat/completions")
    assert seen == [TENANT, TENANT, TENANT, "ref:acme", None, None, None, None]


def test_asgi_middleware_and_async_transport(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GREGALE_OUTBOUND_URL", "http://127.0.0.1:2774")
    seen: list[str | None] = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.headers.get(AI_CUSTOMER_HEADER))
        return httpx.Response(200, json={})

    async def app(scope, receive, send) -> None:
        async with httpx.AsyncClient(transport=AsyncGregaleReleaseTransport(httpx.MockTransport(handler))) as client:
            await client.post("http://127.0.0.1:2774/i/int-1/v1/chat/completions")

    async def run() -> None:
        scope = {"type": "http", "headers": [(TENANT_HEADER.lower().encode(), TENANT.encode())]}
        await GregaleReleaseMiddleware(app)(scope, None, None)

    asyncio.run(run())
    assert seen == [TENANT]
    assert current_gregale_customer() is None
