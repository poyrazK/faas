"""Request-scoped Gregale release and deadline propagation for managed calls."""

from __future__ import annotations

import math
import os
import re
import time
from collections.abc import Iterable, Mapping
from contextlib import contextmanager
from contextvars import Context, ContextVar
from typing import Any

import httpx

GREGALE_REVISION_HEADER = "X-Gregale-Revision"
GREGALE_RELEASE_HEADER = "X-Gregale-Release"
GREGALE_REQUEST_DEADLINE_HEADER = "X-Gregale-Request-Deadline"
# Time the request may still run, in milliseconds. Gregale sets it on every
# request it forwards to an app; on a call to another app's service it tells
# the service proxy when the caller's own request runs out, so the call ends
# then (ADR-20261102082606).
GREGALE_DEADLINE_MS_HEADER = "X-Faas-Deadline-Ms"
_DEADLINE_MS_MAX = 24 * 60 * 60 * 1000
# How many async enqueues led to the delivery being handled. Gregale sets it on
# each async delivery; the SDK forwards it on the API calls a handler makes, so
# work enqueued from a handler counts one hop more and a loop between functions
# is dead-lettered at the hop limit.
GREGALE_ASYNC_HOP_HEADER = "X-Gregale-Async-Hop"

_release_context: ContextVar[str | None] = ContextVar("faas_sdk_gregale_release", default=None)
_deadline_context: ContextVar[str | None] = ContextVar("faas_sdk_gregale_deadline", default=None)
# time.monotonic() at which the current request runs out.
_deadline_at_context: ContextVar[float | None] = ContextVar("faas_sdk_gregale_deadline_at", default=None)
_async_hop_context: ContextVar[str | None] = ContextVar("faas_sdk_gregale_async_hop", default=None)
# The verified customer (platform tenant) of the current request.
_customer_context: ContextVar[str | None] = ContextVar("faas_sdk_gregale_customer", default=None)

# Gregale stamps the request's verified customer (platform tenant) ID; clients cannot author it.
GREGALE_PLATFORM_TENANT_HEADER = "X-Faas-Platform-Tenant-Id"
# Names the customer an AI gateway call serves (ADR-20261212122309).
AI_CUSTOMER_HEADER = "X-Gregale-AI-Customer"
_TENANT_UUID = re.compile(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")


def _clean_tenant(values: list[str]) -> str | None:
    if len(values) != 1:
        return None
    tenant = values[0].strip()
    return tenant.lower() if _TENANT_UUID.fullmatch(tenant) else None


def current_gregale_customer() -> str | None:
    """Return the verified customer (platform tenant UUID) of the current request, if any."""
    return _customer_context.get()


# Gregale stamps the plan features of the request's verified customer:
# comma-separated keys, "*" for every feature or "-" for none. Clients cannot
# author it (ADR-20261221215854).
GREGALE_PLATFORM_TENANT_FEATURES_HEADER = "X-Faas-Platform-Tenant-Features"
_TENANT_FEATURE = re.compile(r"[a-z0-9][a-z0-9_-]{0,39}")


def tenant_has_feature(request: Any, feature: str) -> bool:
    """Whether the verified customer making this request has a plan feature.

    Pass the request (anything with ``headers``, such as Starlette, Flask or
    Django) or its headers. ``False`` when Gregale sent no feature list: no
    verified customer, API monetization off, or the features could not be read.
    """
    if not _TENANT_FEATURE.fullmatch(feature):
        return False
    headers = getattr(request, "headers", request)
    inbound = httpx.Headers(list(headers.items()) if hasattr(headers, "items") else headers)
    values = inbound.get_list(GREGALE_PLATFORM_TENANT_FEATURES_HEADER)
    if len(values) != 1:
        return False
    features = [key.strip() for key in values[0].split(",")]
    return features == ["*"] or feature in features


def is_ai_gateway_url(url: httpx.URL | str, env: Mapping[str, str] | None = None) -> bool:
    """Whether a URL is an integration (/i/), route (/r/) or prompt (/p/) call under GREGALE_OUTBOUND_URL."""
    raw = (os.environ if env is None else env).get("GREGALE_OUTBOUND_URL")
    if not raw:
        return False
    try:
        base, target = httpx.URL(raw), httpx.URL(str(url))
    except (httpx.InvalidURL, TypeError, ValueError):
        return False
    if (base.scheme, base.host, base.port) != (target.scheme, target.host, target.port):
        return False
    prefix = base.path.rstrip("/")
    return any(target.path.startswith(prefix + kind) for kind in ("/i/", "/r/", "/p/"))


def _clean_async_hop(values: list[str]) -> str | None:
    """A positive integer hop, or None; Gregale treats anything else as absent."""
    hop = values[0].strip() if len(values) == 1 else ""
    return hop if re.fullmatch(r"[1-9]\d{0,8}", hop) else None


def current_gregale_async_hop() -> str | None:
    """The async hop of the delivery being handled, if Gregale sent one."""
    return _async_hop_context.get()


def _parse_deadline_ms(value: str | None) -> int | None:
    if value is None or not re.fullmatch(r"\s*\d{1,9}\s*", value):
        return None
    ms = int(value)
    return ms if 0 < ms <= _DEADLINE_MS_MAX else None


def _deadline_at_from(values: list[str]) -> float | None:
    ms = _parse_deadline_ms(values[0]) if len(values) == 1 else None
    return None if ms is None else time.monotonic() + ms / 1000


def gregale_request_time_remaining_ms() -> int | None:
    """Milliseconds the current request may still run; 0 once it has run out.

    ``None`` unless the handler runs in :func:`with_gregale_request_context` or
    :class:`GregaleReleaseMiddleware` and Gregale sent ``X-Faas-Deadline-Ms``.
    """
    deadline_at = _deadline_at_context.get()
    if deadline_at is None:
        return None
    return max(math.floor((deadline_at - time.monotonic()) * 1000), 0)


def _clean_deadline(value: str | None) -> str | None:
    return value if value and len(value) <= 2048 and re.fullmatch(r"[A-Za-z0-9._-]+", value) else None


def current_gregale_request_deadline() -> str | None:
    """Return this request's opaque platform deadline; never edit its bytes."""
    return _deadline_context.get()


@contextmanager
def with_gregale_request_context(headers):
    """Capture Gregale release, deadline, async hop and verified customer headers for a synchronous handler."""
    inbound = httpx.Headers(headers)
    customer_token = _customer_context.set(_clean_tenant(inbound.get_list(GREGALE_PLATFORM_TENANT_HEADER)))
    values = inbound.get_list(GREGALE_REQUEST_DEADLINE_HEADER)
    token = _deadline_context.set(_clean_deadline(values[0]) if len(values) == 1 else None)
    at_token = _deadline_at_context.set(_deadline_at_from(inbound.get_list(GREGALE_DEADLINE_MS_HEADER)))
    hop_token = _async_hop_context.set(_clean_async_hop(inbound.get_list(GREGALE_ASYNC_HOP_HEADER)))
    try:
        with with_gregale_release(inbound.get(GREGALE_RELEASE_HEADER)):
            yield
    finally:
        _async_hop_context.reset(hop_token)
        _deadline_at_context.reset(at_token)
        _deadline_context.reset(token)
        _customer_context.reset(customer_token)


def shared_request_context(contexts: list[Context]) -> Context:
    """The context for work done for several requests at once.

    It is the context of the request that may run longest, so the work is not
    cut short by another's deadline. A release or a customer the requests do
    not share is left out, so that work for several customers is never counted
    as one customer's. The async hop is the highest, so a loop between
    functions still ends. ``contexts`` holds one copy per request; one of them
    is changed and returned.
    """

    def ends(context: Context) -> float:
        at = context.get(_deadline_at_context)
        return math.inf if at is None else at

    longest = max(contexts, key=ends)
    hop = max(int(context.get(_async_hop_context) or 0) for context in contexts)
    shared = {}
    for var in (_release_context, _customer_context):
        values = {context.get(var) for context in contexts}
        shared[var] = values.pop() if len(values) == 1 else None
    longest.run(_async_hop_context.set, str(hop) if hop else None)
    for var, value in shared.items():
        longest.run(var.set, value)
    return longest


def _clean_release(release: str | None) -> str | None:
    if release is None:
        return None
    release = release.strip()
    if not release or any(char.isspace() or char == "," for char in release):
        return None
    return release


def current_gregale_release() -> str | None:
    """Return the release selected for the current request, if any."""
    return _release_context.get()


@contextmanager
def with_gregale_release(release: str | None):
    """Scope a release ID to the current synchronous or async task.

    In an ASGI app, prefer :class:`GregaleReleaseMiddleware`, which captures
    the header from each HTTP/WebSocket request automatically.
    """
    token = _release_context.set(_clean_release(release))
    try:
        yield current_gregale_release()
    finally:
        _release_context.reset(token)


def _values_from_asgi_headers(headers: Iterable[tuple[bytes, bytes]], header: str) -> list[str]:
    target = header.lower().encode()
    return [value.decode("latin-1") for name, value in headers if name.lower() == target]


def _value_from_asgi_headers(headers: Iterable[tuple[bytes, bytes]], header: str) -> str | None:
    values = _values_from_asgi_headers(headers, header)
    if len(values) != 1:
        return None
    return values[0]


class GregaleReleaseMiddleware:
    """Capture Gregale release context and ordinary HTTP deadline context."""

    def __init__(self, app: Any) -> None:
        self.app = app

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope.get("type") not in {"http", "websocket"}:
            await self.app(scope, receive, send)
            return

        headers = scope.get("headers", ())
        token = _release_context.set(_clean_release(_value_from_asgi_headers(headers, GREGALE_RELEASE_HEADER)))
        deadline_token = _deadline_context.set(
            _clean_deadline(_value_from_asgi_headers(headers, GREGALE_REQUEST_DEADLINE_HEADER))
            if scope.get("type") == "http"
            else None
        )
        at_token = _deadline_at_context.set(
            _deadline_at_from(_values_from_asgi_headers(headers, GREGALE_DEADLINE_MS_HEADER))
            if scope.get("type") == "http"
            else None
        )
        hop_token = _async_hop_context.set(
            _clean_async_hop(_values_from_asgi_headers(headers, GREGALE_ASYNC_HOP_HEADER))
            if scope.get("type") == "http"
            else None
        )
        customer_token = _customer_context.set(
            _clean_tenant(_values_from_asgi_headers(headers, GREGALE_PLATFORM_TENANT_HEADER))
        )
        try:
            await self.app(scope, receive, send)
        finally:
            _customer_context.reset(customer_token)
            _release_context.reset(token)
            _deadline_context.reset(deadline_token)
            _deadline_at_context.reset(at_token)
            _async_hop_context.reset(hop_token)


def _is_managed_service(request: httpx.Request) -> bool:
    return request.url.host.lower().rstrip(".").endswith((".svc.gregale", ".internal"))


def _apply_release_context(request: httpx.Request) -> None:
    # An AI gateway call made while handling a verified customer's request is
    # that customer's spend (ADR-20261212122309). An explicit header wins.
    customer = current_gregale_customer()
    if customer is not None and AI_CUSTOMER_HEADER not in request.headers and is_ai_gateway_url(request.url):
        request.headers[AI_CUSTOMER_HEADER] = customer
    if not _is_managed_service(request):
        request.headers.pop(GREGALE_REQUEST_DEADLINE_HEADER, None)
        return

    # A revision ID belongs to the caller app; only project graph context is
    # meaningful on an app-to-app hop.
    request.headers.pop(GREGALE_REVISION_HEADER, None)
    release = _clean_release(request.headers.get(GREGALE_RELEASE_HEADER)) or current_gregale_release()
    if release is None:
        request.headers.pop(GREGALE_RELEASE_HEADER, None)
    else:
        request.headers[GREGALE_RELEASE_HEADER] = release

    # A send() to another function is enqueued by the gateway, which counts it
    # one hop past the delivery being handled. An explicit header wins.
    hop = current_gregale_async_hop()
    if hop is not None and GREGALE_ASYNC_HOP_HEADER not in request.headers:
        request.headers[GREGALE_ASYNC_HOP_HEADER] = hop

    deadline = current_gregale_request_deadline() or _clean_deadline(
        request.headers.get(GREGALE_REQUEST_DEADLINE_HEADER)
    )
    if deadline is None:
        request.headers.pop(GREGALE_REQUEST_DEADLINE_HEADER, None)
    else:
        request.headers[GREGALE_REQUEST_DEADLINE_HEADER] = deadline

    # The time left bounds the call at the service proxy and only shortens it.
    # A request with no time left still sends 1 ms, so the proxy refuses the
    # call instead of waking the target for an answer nobody will read.
    deadline_at = _deadline_at_context.get()
    if deadline_at is not None:
        remaining = max(math.floor((deadline_at - time.monotonic()) * 1000), 1)
        own = request.headers.get_list(GREGALE_DEADLINE_MS_HEADER)
        own_ms = _parse_deadline_ms(own[0]) if len(own) == 1 else None
        request.headers[GREGALE_DEADLINE_MS_HEADER] = str(
            own_ms if own_ms is not None and own_ms < remaining else remaining
        )


class GregaleReleaseTransport(httpx.BaseTransport):
    """Sync HTTPX transport that forwards release context to managed services."""

    def __init__(self, transport: httpx.BaseTransport | None = None) -> None:
        self._transport = transport or httpx.HTTPTransport()

    def handle_request(self, request: httpx.Request) -> httpx.Response:
        _apply_release_context(request)
        return self._transport.handle_request(request)

    def close(self) -> None:
        self._transport.close()


class AsyncGregaleReleaseTransport(httpx.AsyncBaseTransport):
    """Async HTTPX transport with sync transport parity."""

    def __init__(self, transport: httpx.AsyncBaseTransport | None = None) -> None:
        self._transport = transport or httpx.AsyncHTTPTransport()

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        _apply_release_context(request)
        return await self._transport.handle_async_request(request)

    async def aclose(self) -> None:
        await self._transport.aclose()


__all__ = [
    "AI_CUSTOMER_HEADER",
    "GREGALE_DEADLINE_MS_HEADER",
    "GREGALE_PLATFORM_TENANT_HEADER",
    "GREGALE_RELEASE_HEADER",
    "GREGALE_REVISION_HEADER",
    "GREGALE_REQUEST_DEADLINE_HEADER",
    "AsyncGregaleReleaseTransport",
    "GregaleReleaseMiddleware",
    "GregaleReleaseTransport",
    "current_gregale_customer",
    "current_gregale_release",
    "current_gregale_request_deadline",
    "gregale_request_time_remaining_ms",
    "is_ai_gateway_url",
    "with_gregale_request_context",
    "with_gregale_release",
]
