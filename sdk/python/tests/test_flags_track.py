"""ADR 20261115163113 §2: track() records conversion events for the request's
verified customer and sends them in batches to /v1/runtime/flags/events."""

import json
from datetime import datetime, timezone

import httpx
import pytest

from gregale.flags import GREGALE_FLAG_CONTEXT_HEADER, GregaleFlags

TENANT = "00000000-0000-4000-8000-000000000001"
NOW_MS = datetime(2026, 11, 15, 12, tzinfo=timezone.utc).timestamp() * 1000


def flags_client(status: int = 200, accepted: int | None = None) -> tuple[GregaleFlags, list[dict]]:
    sent: list[dict] = []

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.host == "127.0.0.1":
            return httpx.Response(200, json={"access_token": "workload-token"})
        body = json.loads(request.content)
        sent.append({"url": str(request.url), "body": body, "capabilities": request.headers.get("x-faas-flags-capabilities", "")})
        return httpx.Response(status, json={"accepted": len(body["events"]) if accepted is None else accepted})

    client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    flags = GregaleFlags("https://api.example.test", "http://127.0.0.1:8082/token", async_client=client, now=lambda: NOW_MS)
    return flags, sent


@pytest.mark.asyncio
async def test_track_sends_customer_name_value_and_time():
    flags, sent = flags_client()
    async with flags.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
        assert flags.track("order_completed", 1200)
        assert flags.track("signup")
    await flags.flush()
    assert len(sent) == 1
    assert sent[0]["url"] == "https://api.example.test/v1/runtime/flags/events"
    assert "track-v1" in sent[0]["capabilities"]
    assert sent[0]["body"]["events"] == [
        {"name": "order_completed", "customer_id": TENANT, "at": "2026-11-15T12:00:00Z", "value": 1200},
        {"name": "signup", "customer_id": TENANT, "at": "2026-11-15T12:00:00Z"},
    ]
    assert flags.dropped_events() == 0


@pytest.mark.asyncio
async def test_track_sends_properties_subject_and_request_flags():
    """ADR 20261117084505 §1: events carry properties, the request's subject
    and every flag decision the request made before track()."""
    flags, sent = flags_client()
    async with flags.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
        async with flags.for_subject("user-1"):
            flags.boolean("new-checkout", False)
            flags.variant("pricing", "control")
            assert flags.track("order_completed", properties={"plan": "pro"})
            assert flags.track("signup", subject="user-2")
            assert not flags.track("signup", properties={"Bad Key": "x"})
            assert not flags.track("signup", properties={f"k{i}": "v" for i in range(11)})
            assert not flags.track("signup", properties={"plan": "x" * 257})
    await flags.flush()
    assert "track-v2" in sent[0]["capabilities"]
    decisions = {"new-checkout": "false", "pricing": "control"}
    assert sent[0]["body"]["events"] == [
        {"name": "order_completed", "customer_id": TENANT, "at": "2026-11-15T12:00:00Z", "subject": "user-1",
         "properties": {"plan": "pro"}, "flags": decisions},
        {"name": "signup", "customer_id": TENANT, "at": "2026-11-15T12:00:00Z", "subject": "user-2", "flags": decisions},
    ]
    assert flags.dropped_events() == 3


@pytest.mark.asyncio
async def test_track_drops_without_verified_customer_or_valid_input():
    flags, sent = flags_client()
    assert not flags.track("signup")  # outside run_request
    async with flags.run_request({}):
        assert not flags.track("signup")  # no verified customer
    async with flags.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
        assert not flags.track("Bad Name")
        assert not flags.track("signup", 1.5)  # type: ignore[arg-type]
        assert not flags.track("signup", 2 * 10**12)
        assert not flags.track("signup", True)  # booleans are not values
    await flags.flush()
    assert sent == []
    assert flags.dropped_events() == 6


@pytest.mark.asyncio
async def test_flush_batches_and_counts_refused_events():
    flags, sent = flags_client(accepted=90)
    async with flags.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
        for _ in range(150):
            flags.track("page_view")
    await flags.flush()
    assert [len(s["body"]["events"]) for s in sent] == [100, 50]
    assert flags.dropped_events() == 10  # 90 of 100 accepted; all 50 of the second batch

    down, _ = flags_client(status=503)
    async with down.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
        down.track("signup")
    await down.flush()
    assert down.dropped_events() == 1


@pytest.mark.asyncio
async def test_flush_reuses_identity_token_and_gives_its_fetch_room():
    """A cold instance's first token can take up to 4 s (guest-init's host
    fetch); the identity request gets 5 s and the token is reused until shortly
    before it expires, then dropped when the API refuses it."""
    now = [NOW_MS]
    identity_timeouts: list[float] = []
    statuses = [200, 401, 200]

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.host == "127.0.0.1":
            identity_timeouts.append(request.extensions["timeout"]["read"])
            return httpx.Response(200, json={"access_token": f"token-{len(identity_timeouts)}", "expires_in": 300})
        body = json.loads(request.content)
        status = statuses.pop(0) if statuses else 200
        return httpx.Response(status, json={"accepted": len(body["events"])})

    client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    flags = GregaleFlags("https://api.example.test", "http://127.0.0.1:8082/token", async_client=client, now=lambda: now[0])

    async def send_one() -> None:
        async with flags.run_request({GREGALE_FLAG_CONTEXT_HEADER: TENANT}):
            flags.track("signup")
        await flags.flush()

    await send_one()
    assert identity_timeouts == [5.0]
    await send_one()  # cached token; the API answers 401, so it is forgotten
    assert len(identity_timeouts) == 1
    await send_one()  # a fresh token after the 401
    assert len(identity_timeouts) == 2
    now[0] += 239_000
    await send_one()  # still before expires_in - 60 s
    assert len(identity_timeouts) == 2
    now[0] += 2_000
    await send_one()
    assert len(identity_timeouts) == 3
    assert flags.dropped_events() == 1  # only the batch the API refused


@pytest.mark.asyncio
async def test_identify_sends_identities_and_refuses_invalid_identifiers():
    """ADR-20261220100138 §1: identify() queues identities and flush() sends
    them without events; invalid identifiers are refused and counted."""
    flags, sent = flags_client()
    assert flags.identify("anon-1", "user-1")
    assert not flags.identify("bad id", "user-1")
    assert not flags.identify("anon-2", "")
    await flags.flush()
    assert len(sent) == 1
    assert "identify-v1" in sent[0]["capabilities"]
    assert sent[0]["body"] == {"events": [], "identities": [{"anonymous_id": "anon-1", "subject": "user-1"}]}
    assert flags.dropped_events() == 2


@pytest.mark.asyncio
async def test_set_profile_sends_profile_changes_and_refuses_invalid_ones():
    """ADR-20261220100138 §4: set_profile() queues profile changes and flush()
    sends them without events; invalid changes are refused and counted."""
    flags, sent = flags_client()
    assert flags.set_profile("user-1", {"plan": "pro"}, ["company"])
    assert not flags.set_profile("bad id", {"plan": "pro"})
    assert not flags.set_profile("user-1")
    assert not flags.set_profile("user-1", {"Bad Key": "x"})
    assert not flags.set_profile("user-1", unset=["Bad Key"])
    await flags.flush()
    assert len(sent) == 1
    assert "profile-v1" in sent[0]["capabilities"]
    assert sent[0]["body"] == {
        "events": [],
        "profiles": [{"subject": "user-1", "properties": {"plan": "pro"}, "unset": ["company"]}],
    }
    assert flags.dropped_events() == 4
