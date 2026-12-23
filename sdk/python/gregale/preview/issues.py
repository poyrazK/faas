"""Bounded, best-effort exception reporting independent of trace sampling."""

from __future__ import annotations

import inspect
import json
import os
import re
import sys
import threading
import time
import traceback
import uuid
from http.client import HTTPException
from collections import deque
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from functools import wraps
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qsl, quote, urlencode, urlsplit, urlunsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener

#: Workload-identity audience for exception reports (ADR-20261206183000).
ISSUES_AUDIENCE = "gregale:issues"


class _WorkloadTokens:
    """Caches the instance's gregale:issues token from the loopback endpoint."""

    def __init__(self, endpoint: str | None, timeout: float):
        endpoint = endpoint or os.environ.get("FAAS_WORKLOAD_IDENTITY_ENDPOINT", "")
        if not endpoint:
            raise ValueError(
                "A Gregale issue ingest token is required outside a Gregale VM (pass token or set GREGALE_ISSUE_TOKEN)"
            )
        identity = urlsplit(endpoint)
        if (
            identity.scheme != "http"
            or identity.hostname not in {"127.0.0.1", "::1", "localhost"}
            or identity.username
            or identity.password
            or not identity.path
        ):
            raise ValueError("Workload identity endpoint must be loopback HTTP")
        query = [(k, v) for k, v in parse_qsl(identity.query) if k != "audience"]
        query.append(("audience", ISSUES_AUDIENCE))
        self._url = urlunsplit((identity.scheme, identity.netloc, identity.path, urlencode(query), ""))
        self._opener = build_opener(ProxyHandler({}))
        self._timeout = timeout
        self._lock = threading.Lock()
        self._value = ""
        self._refresh_at = 0.0

    def get(self) -> str:
        with self._lock:
            if self._value and time.monotonic() < self._refresh_at:
                return self._value
            with self._opener.open(self._url, timeout=self._timeout) as response:
                body = json.loads(response.read(16 << 10))
            token = body.get("access_token") if isinstance(body, dict) else None
            if not isinstance(token, str) or not token or len(token) > 8192:
                raise ValueError("Invalid workload identity response")
            expires = body.get("expires_in")
            lifetime = float(expires) if isinstance(expires, (int, float)) and not isinstance(expires, bool) and expires > 0 else 300.0
            self._value, self._refresh_at = token, time.monotonic() + max(lifetime - 60, lifetime / 2)
            return token

    def invalidate(self) -> None:
        with self._lock:
            self._value = ""


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _retry_after(value: str | None) -> float:
    delay = 60.0
    if value:
        if value.isascii() and value.isdecimal():
            delay = float(min(int(value[:10]), 86400)) if len(value) <= 10 else 86400.0
        else:
            try:
                delay = (parsedate_to_datetime(value) - datetime.now(UTC)).total_seconds()
            except (ValueError, TypeError, OverflowError):
                pass
    return min(86400.0, max(1.0, delay))


def _bounded(value: str, size: int) -> str:
    return value.encode("utf-8", errors="replace")[:size].decode("utf-8", errors="ignore")


def _breadcrumb_time(value: str, occurred_at: str | None) -> bool:
    if not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})", value):
        return False
    try:
        stamp = datetime.fromisoformat(value.replace("Z", "+00:00"))
        occurred = datetime.fromisoformat(occurred_at.replace("Z", "+00:00")) if occurred_at else datetime.now(UTC)
        return stamp.tzinfo is not None and stamp != datetime.min.replace(tzinfo=UTC) and occurred.tzinfo is not None and (stamp - occurred).total_seconds() <= 300
    except (ValueError, OverflowError, TypeError):
        return False


_ISSUE_TAG_KEYS = (
    "component", "operation", "feature_flag", "feature_variant", "dependency", "region",
    "job_type", "workflow", "state", "error_class", "release_channel", "runtime",
)


def _copy_operational_context(event: dict[str, Any], context: dict[str, Any]) -> None:
    """Copy only bounded timeline fields and allowlisted operational tags."""
    raw_dropped = context.get("breadcrumbs_dropped", 0)
    dropped = min(2147483647, max(0, raw_dropped)) if type(raw_dropped) is int else 0
    entries = context.get("breadcrumbs")
    if isinstance(entries, (list, tuple)):
        dropped = min(2147483647, dropped + max(0, len(entries) - 16))
        copied = []
        for entry in entries[-16:]:
            if not isinstance(entry, dict):
                dropped = min(2147483647, dropped + 1)
                continue
            stamp = entry.get("occurred_at")
            if isinstance(stamp, datetime) and stamp.tzinfo is not None:
                stamp = stamp.isoformat()
            category, level, message = entry.get("category", "custom"), entry.get("level", "info"), entry.get("message")
            if (
                not isinstance(stamp, str) or not stamp or len(stamp) > 64 or "\0" in stamp
                or category not in ("http", "db", "cache", "workflow", "log", "custom")
                or level not in ("debug", "info", "warning", "error")
                or not isinstance(message, str) or "\0" in message
            ):
                dropped = min(2147483647, dropped + 1)
                continue
            try:
                stamp.encode("utf-8")
            except UnicodeEncodeError:
                dropped = min(2147483647, dropped + 1)
                continue
            if not _breadcrumb_time(stamp, event.get("occurred_at")):
                dropped = min(2147483647, dropped + 1)
                continue
            copied.append({"occurred_at": stamp, "category": category, "level": level, "message": _bounded(message, 256)})
        if copied:
            event["breadcrumbs"] = copied
    if dropped:
        event["breadcrumbs_dropped"] = dropped
    tags = context.get("tags")
    if isinstance(tags, dict):
        copied_tags = {key: _bounded(tags[key], 128) for key in _ISSUE_TAG_KEYS
                       if isinstance(tags.get(key), str) and "\0" not in tags[key]}
        if copied_tags:
            event["tags"] = copied_tags


def _trim_event(event: dict[str, Any]) -> bool:
    """Bound grouping evidence independently of optional context."""
    optional_keys = ("breadcrumbs", "breadcrumbs_dropped", "tags", "request_id", "trace_id", "span_id", "invocation_id", "route", "http_status")
    optional = {key: event.pop(key) for key in optional_keys if key in event}

    def size() -> int:
        return len(json.dumps(event, ensure_ascii=False).encode())

    while event.get("causes") and size() > 61440:
        event["causes"].pop()
        event["causes_incomplete"] = True
    if size() > 61440:
        event.pop("stack_trace", None)
    while len(event["frames"]) > 1 and size() > 61440:
        event["frames"].pop(0)  # Python tracebacks are oldest first.
    if size() > 61440:
        return False
    event.update(optional)
    while event.get("breadcrumbs") and size() > 65536:
        event["breadcrumbs"].pop(0)
        event["breadcrumbs_dropped"] = min(2147483647, event.get("breadcrumbs_dropped", 0) + 1)
    if size() > 65536:
        event.pop("tags", None)
    return size() <= 65536


class IssueReporter:
    """Report exceptions with a deployment-bound issue token, never an owner key.

    Reporting does not swallow exceptions. Local queues are not durable across
    process crashes. Inspect stats() and close() to detect incomplete delivery.
    """

    def __init__(
        self,
        base_url: str,
        app: str,
        token: str | None = None,
        *,
        identity_endpoint: str | None = None,
        max_queue: int = 100,
        timeout: float = 2.0,
        grouping_strategy: str = "cause-chain-v1",
        symbolication_strategy: str | None = None,
    ):
        parsed = urlsplit(base_url)
        if (
            parsed.scheme not in ("http", "https")
            or not parsed.netloc
            or parsed.username
            or parsed.password
            or parsed.query
            or parsed.fragment
        ):
            raise ValueError("Issue base URL must be an HTTP(S) origin without credentials")
        # Without a g_issue_ token (argument or GREGALE_ISSUE_TOKEN), a reporter
        # inside a Gregale VM uses the instance's gregale:issues workload token,
        # which names the running deployment and needs no rotation.
        token = token or os.environ.get("GREGALE_ISSUE_TOKEN") or None
        if token is not None and not token.startswith("g_issue_"):
            raise ValueError("A Gregale issue ingest token is required")
        self._workload_tokens = _WorkloadTokens(identity_endpoint, max(0.1, min(10.0, timeout))) if token is None else None
        self._refreshed_event: str | None = None
        if grouping_strategy not in ("legacy", "failure-site-v1", "cause-chain-v1"):
            raise ValueError("Invalid issue grouping strategy")
        if symbolication_strategy is not None and (
            symbolication_strategy != "deployment-source-maps-v1"
            or grouping_strategy not in ("failure-site-v1", "cause-chain-v1")
        ):
            raise ValueError("Server symbolication requires failure-site-v1 or cause-chain-v1")
        self._symbolication_strategy = symbolication_strategy
        self._grouping_strategy = grouping_strategy
        self._url = f"{parsed.scheme}://{parsed.netloc}/v1/apps/{quote(app, safe='')}/issue-events"
        self._token = token
        from .. import __version__  # resolved once the package has finished importing

        # Cloudflare's browser integrity check answers urllib's default
        # "Python-urllib/3.x" User-Agent on api.gregale.dev with 403 (error
        # 1010), which _send treats as permanent, so every event was dropped.
        self._user_agent = f"gregale-python-sdk/{__version__} (issues)"
        self._max_queue = max(1, min(1000, max_queue))
        self._timeout = max(0.1, min(10.0, timeout))
        self._opener = build_opener(_NoRedirect())
        self._queue: deque[dict[str, Any]] = deque()
        self._cv = threading.Condition()
        self._stopped = False
        self._closing = False
        self._accepted = 0
        self._dropped = 0
        self._retry_delay = 1.0
        self._thread = threading.Thread(target=self._run, name="gregale-issues", daemon=True)
        self._thread.start()

    def capture_exception(self, error: BaseException, **context: Any) -> str | None:
        try:
            return self._capture(error, context)
        except Exception:
            with self._cv:
                self._dropped += 1
            return None

    def _capture_fatal(self, error: BaseException) -> None:
        # Gregale's automatic hook (ADR-20261223211542) may store the crash
        # where a dying process cannot lose it. That event can still be
        # refused, and delivery from here is only best effort, so both report
        # it under one event ID and the server keeps the first.
        try:
            store = getattr(sys, "_gregale_issue_store", None)
            event_id = store(error, error.__traceback__) if callable(store) else None
            self._capture(error, {}, event_id)
        except Exception:
            with self._cv:
                self._dropped += 1

    def _capture(self, error: BaseException, context: dict[str, Any], event_id: str | None = None) -> str | None:
        frames = traceback.extract_tb(error.__traceback__)[-32:]
        event: dict[str, Any] = {
            "event_id": event_id or str(uuid.uuid4()),
            "occurred_at": datetime.now(UTC).isoformat(timespec="microseconds"),
            "exception_type": _bounded(f"{type(error).__module__}.{type(error).__name__}", 256),
            "message": _bounded(str(error), 2048),
            "stack_trace": _bounded(
                "".join(traceback.format_exception(type(error), error, error.__traceback__,
                                                   chain=self._grouping_strategy != "cause-chain-v1")), 16384
            ),
            "frames": [
                {
                    "file": _bounded(f.filename, 512),
                    "function": _bounded(f.name, 512),
                    "line": f.lineno,
                    "in_app": "site-packages" not in f.filename,
                }
                for f in frames
            ],
        }
        if self._symbolication_strategy is not None:
            event["symbolication_strategy"] = self._symbolication_strategy
        _copy_operational_context(event, context)
        if self._grouping_strategy in ("failure-site-v1", "cause-chain-v1"):
            event["grouping_strategy"] = self._grouping_strategy
            event["frame_order"] = "oldest-first"
        if self._grouping_strategy == "cause-chain-v1":
            causes = []
            seen = {id(error)}
            current = error
            try:
                while True:
                    if isinstance(current, BaseExceptionGroup):
                        event["causes_incomplete"] = True
                        break
                    cause = current.__cause__
                    if cause is None and not current.__suppress_context__:
                        cause = current.__context__
                    if cause is None:
                        break
                    if id(cause) in seen or len(causes) == 8:
                        event["causes_incomplete"] = True
                        break
                    seen.add(id(cause))
                    frames = traceback.extract_tb(cause.__traceback__)[-32:]
                    causes.append(
                        {
                            "exception_type": _bounded(f"{type(cause).__module__}.{type(cause).__name__}", 256),
                            "message": _bounded(str(cause), 2048),
                            "frames": [
                                {
                                    "file": _bounded(f.filename, 512),
                                    "function": _bounded(f.name, 512),
                                    "line": f.lineno,
                                    "in_app": "site-packages" not in f.filename,
                                }
                                for f in frames
                            ],
                            "frame_order": "oldest-first",
                        }
                    )
                    current = cause
            except Exception:
                event["causes_incomplete"] = True
            event["causes"] = causes
        for key in (
            "trace_id",
            "span_id",
            "request_id",
            "invocation_id",
            "route",
            "source_kind",
            "error_code",
            "fingerprint_override",
        ):
            if key in context and isinstance(context[key], str):
                event[key] = _bounded(context[key], 256)
        status = context.get("http_status")
        if type(status) is int and 400 <= status <= 599:
            event["http_status"] = status
        for key, length in (("trace_id", 32), ("span_id", 16)):
            if key in event:
                value = event[key].lower()
                if len(value) == length and re.fullmatch(r"[0-9a-f]+", value) and int(value, 16):
                    event[key] = value
                else:
                    event.pop(key)
        if "invocation_id" in event:
            try:
                invocation = uuid.UUID(event["invocation_id"])
                if invocation.int == 0:
                    raise ValueError("nil UUID")
                event["invocation_id"] = str(invocation)
            except (ValueError, AttributeError):
                event.pop("invocation_id")
        if event.get("source_kind") not in (None, "", "exception", "worker"):
            event.pop("source_kind")
        if not _trim_event(event):
            with self._cv:
                self._dropped += 1
            return None
        with self._cv:
            if self._closing or self._stopped or len(self._queue) >= self._max_queue:
                self._dropped += 1
                return None
            self._queue.append(event)
            self._cv.notify_all()
        try:
            # Gregale's automatic capture hook (ADR-20261223211542) leaves an
            # exception marked like this to the application's own report.
            error.__gregale_issue_reported__ = True  # type: ignore[attr-defined]
        except (AttributeError, TypeError):
            pass
        return event["event_id"]

    def _send(self, event: dict[str, Any]) -> bool | None:
        try:
            token = self._workload_tokens.get() if self._workload_tokens else self._token
        except (URLError, HTTPException, TimeoutError, OSError, ValueError):
            return None
        try:
            request = Request(
                self._url,
                data=json.dumps(event, ensure_ascii=False).encode(),
                method="POST",
                headers={"Content-Type": "application/json", "Authorization": f"Bearer {token}", "User-Agent": self._user_agent},
            )
            with self._opener.open(request, timeout=self._timeout) as response:
                return response.status == 202
        except HTTPError as error:
            status = error.code
            if status == 401 and self._workload_tokens and self._refreshed_event != event.get("event_id"):
                # A workload token can lapse between fetch and use: retry the
                # event once with a fresh token before dropping it.
                self._workload_tokens.invalidate()
                self._refreshed_event = event.get("event_id")
                error.close()
                return None
            if status == 429 or (status == 503 and error.headers and error.headers.get("Retry-After")):
                self._retry_delay = _retry_after(error.headers.get("Retry-After") if error.headers else None)
            error.close()
            return None if status == 429 or status >= 500 else False
        except (URLError, HTTPException, TimeoutError, OSError):
            return None
        except (UnicodeError, ValueError, TypeError):
            # A malformed event or request cannot succeed on retry. Do not
            # let it terminate the worker and strand unrelated events.
            return False

    def _run(self) -> None:
        while True:
            with self._cv:
                self._cv.wait_for(lambda: bool(self._queue) or self._stopped)
                if self._stopped:
                    return
                event = self._queue[0]
            self._retry_delay = 1.0
            outcome = self._send(event)
            with self._cv:
                if outcome is not None:
                    self._queue.popleft()
                    if outcome:
                        self._accepted += 1
                    else:
                        self._dropped += 1
                    self._cv.notify_all()
                else:
                    deadline = time.monotonic() + self._retry_delay
                    while not self._stopped:
                        remaining = deadline - time.monotonic()
                        if remaining <= 0:
                            break
                        self._cv.wait(timeout=remaining)

    def flush(self, timeout: float = 5.0) -> bool:
        deadline = time.monotonic() + max(0.0, timeout)
        with self._cv:
            self._cv.notify_all()
            while self._queue and not self._stopped:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    return False
                self._cv.wait(timeout=remaining)
            return not self._queue and self._dropped == 0

    def close(self, timeout: float = 5.0) -> bool:
        with self._cv:
            self._closing = True
        delivered = self.flush(timeout)
        with self._cv:
            self._stopped = True
            self._cv.notify_all()
        return delivered

    def stats(self) -> dict[str, int]:
        with self._cv:
            return {"queued": len(self._queue), "accepted": self._accepted, "dropped": self._dropped}

    def wrap(self, function):
        if inspect.iscoroutinefunction(function):

            @wraps(function)
            async def async_wrapped(*args, **kwargs):
                try:
                    return await function(*args, **kwargs)
                except Exception as error:
                    self.capture_exception(error)
                    raise

            return async_wrapped

        @wraps(function)
        def wrapped(*args, **kwargs):
            try:
                return function(*args, **kwargs)
            except Exception as error:
                try:
                    self.capture_exception(error)
                except Exception:
                    pass
                raise

        return wrapped

    def install(self):
        """Preserve original process/thread hooks; return an uninstall function."""
        previous = sys.excepthook
        previous_thread = threading.excepthook

        def hook(typ, value, tb):
            try:
                self._capture_fatal(value)
                self.flush(0.5)
            finally:
                previous(typ, value, tb)

        def thread_hook(args):
            try:
                self._capture_fatal(args.exc_value)
            finally:
                previous_thread(args)

        sys.excepthook = hook
        threading.excepthook = thread_hook

        def uninstall():
            if sys.excepthook is hook:
                sys.excepthook = previous
            if threading.excepthook is thread_hook:
                threading.excepthook = previous_thread

        return uninstall
