import asyncio

import httpx

from faas_sdk import (
    GREGALE_ASYNC_HOP_HEADER,
    GregaleReleaseMiddleware,
    GregaleReleaseTransport,
    current_gregale_async_hop,
    with_gregale_request_context,
)
from faas_sdk._transport import AsyncIdempotencyTransport, IdempotencyTransport


def _recording_client(seen):
    def handler(request):
        seen.append(request.headers.get(GREGALE_ASYNC_HOP_HEADER))
        return httpx.Response(200, json={})

    return httpx.Client(transport=IdempotencyTransport(httpx.MockTransport(handler)))


def test_api_mutations_forward_the_delivery_hop():
    seen = []
    client = _recording_client(seen)
    with with_gregale_request_context({GREGALE_ASYNC_HOP_HEADER: "3"}):
        assert current_gregale_async_hop() == "3"
        client.post("https://api.gregale.test/v1/apps/a/invocations", json={})
        client.post("https://api.gregale.test/v1/apps/a/events", json={}, headers={GREGALE_ASYNC_HOP_HEADER: "9"})
        client.get("https://api.gregale.test/v1/apps/a")
    client.post("https://api.gregale.test/v1/apps/a/invocations", json={})
    # Forwarded, explicit wins, reads carry nothing, outside a delivery nothing.
    assert seen == ["3", "9", None, None]


def test_invalid_inbound_hop_is_not_forwarded():
    seen = []
    client = _recording_client(seen)
    for bad in ["0", "-1", "abc", "1.5", "12345678901"]:
        with with_gregale_request_context({GREGALE_ASYNC_HOP_HEADER: bad}):
            assert current_gregale_async_hop() is None, bad
            client.post("https://api.gregale.test/v1/x", json={})
    with with_gregale_request_context([(GREGALE_ASYNC_HOP_HEADER, "2"), (GREGALE_ASYNC_HOP_HEADER, "3")]):
        assert current_gregale_async_hop() is None
    assert seen == [None] * 5


def test_async_transport_and_asgi_middleware_forward_the_hop():
    seen = []

    def handler(request):
        seen.append(request.headers.get(GREGALE_ASYNC_HOP_HEADER))
        return httpx.Response(200, json={})

    async def app(scope, receive, send):
        async with httpx.AsyncClient(transport=AsyncIdempotencyTransport(httpx.MockTransport(handler))) as client:
            await client.post("https://api.gregale.test/v1/apps/a/invocations", json={})

    middleware = GregaleReleaseMiddleware(app)

    async def run():
        await asyncio.gather(
            middleware({"type": "http", "headers": [(b"x-gregale-async-hop", b"4")]}, None, None),
            middleware({"type": "http", "headers": []}, None, None),
        )

    asyncio.run(run())
    assert sorted(seen, key=str) == ["4", None]
    assert current_gregale_async_hop() is None


def test_managed_service_calls_forward_the_hop_and_external_calls_do_not():
    seen = []

    def handler(request):
        seen.append((request.url.host, request.headers.get(GREGALE_ASYNC_HOP_HEADER)))
        return httpx.Response(202)

    client = httpx.Client(transport=GregaleReleaseTransport(httpx.MockTransport(handler)))
    with with_gregale_request_context({GREGALE_ASYNC_HOP_HEADER: "7"}):
        client.post("http://mailer.internal:10081/", json={}, headers={"X-Gregale-Invoke": "async"})
        client.post("https://payments.example.test/", json={})
    assert seen == [("mailer.internal", "7"), ("payments.example.test", None)]


def test_event_publication_forwards_the_delivery_hop():
    import uuid

    from faas_sdk.preview.event_publication import _EventTransport
    from faas_sdk.preview.pipeline_state import PipelineScope

    seen = []

    def handler(request):
        seen.append(request.headers.get(GREGALE_ASYNC_HOP_HEADER))
        return httpx.Response(202, json={})

    scope = PipelineScope(
        base_url="https://api.gregale.test", account_id=str(uuid.uuid4()), app_id=str(uuid.uuid4()), app_slug="app"
    )
    transport = _EventTransport(scope, "tok", {"transport": httpx.MockTransport(handler)}, forward_hop=True)
    recovery = _EventTransport(scope, "tok", {"transport": httpx.MockTransport(handler)})

    async def run():
        with with_gregale_request_context({GREGALE_ASYNC_HOP_HEADER: "4"}):
            await transport.send("app", "{}", timeout=5)
        await transport.send("app", "{}", timeout=5)
        # Outbox recovery publishes rows other requests staged: never the recovering request's hop.
        with with_gregale_request_context({GREGALE_ASYNC_HOP_HEADER: "16"}):
            await recovery.send("app", "{}", timeout=5)

    asyncio.run(run())
    assert seen == ["4", None, None]
