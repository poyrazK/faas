"""Typed calls between functions of one project (ADR-20261111150000).

    from gregale.functions_runtime import functions

    async def handler(event, ctx):
        user = await functions.users.call({"id": "42"})
        sent = await functions.mailer.send({"to": user["email"]})
        return {"body": {"user": user, "invocation": sent.invocation_id}}

A deploy binds each function to its siblings (and its ``calls:`` apps) and
sets ``GREGALE_FUNCTIONS``, a JSON map from each callable name to its app
slug. Calls go over the private binding (``http://<slug>.internal:10081``),
never the public internet; the platform authorizes them by the calling VM,
wakes a parked callee, and the request's deadline and release travel with
them. ``gregale function types`` writes ``gregale_functions.py`` with each
function's input and output ``TypedDict`` and a typed client.
"""

from __future__ import annotations

import json
import os
import re
import time
from collections.abc import AsyncIterator, Iterable, Iterator, Mapping
from typing import Any

import httpx

from ._function_map import (
    FunctionCallError,
    FunctionMap,
    FunctionMapSendError,
    MapResult,
    MapRun,
    map_results,
    map_results_sync,
    map_send,
    map_send_sync,
)
from .release_context import AsyncGregaleReleaseTransport, GregaleReleaseTransport

GREGALE_INVOKE_HEADER = "X-Gregale-Invoke"
# Marks a typed-client call; the callee checks only these against its input schema.
GREGALE_FUNCTION_CALL_HEADER = "X-Gregale-Function-Call"
GREGALE_FUNCTIONS_ENV = "GREGALE_FUNCTIONS"


GREGALE_ON_COMPLETE_HEADER = "X-Gregale-On-Complete"
# Where a function reads the invocations it sent.
GREGALE_PLATFORM_API_URL = "http://api.svc.gregale:10081"
_MAX_WAIT_SECONDS = 30


class FunctionInvocation:
    """An accepted async invocation; only the function that sent it can read it."""

    def __init__(self, function: str, invocation_id: str, platform_url: str = GREGALE_PLATFORM_API_URL,
                 sync_client: httpx.Client | None = None, async_client: httpx.AsyncClient | None = None) -> None:
        self.function = function
        self.invocation_id = invocation_id
        self._url = platform_url.rstrip("/") + "/v1/invocations/" + invocation_id
        self._sync = sync_client
        self._async = async_client

    def __repr__(self) -> str:
        return f"FunctionInvocation({self.function!r}, {self.invocation_id!r})"

    def __eq__(self, other: object) -> bool:
        return isinstance(other, FunctionInvocation) and other.invocation_id == self.invocation_id

    def __hash__(self) -> int:
        return hash(self.invocation_id)

    def _status_from(self, response: httpx.Response) -> dict[str, Any]:
        _raise_for(self.function, response)
        body = response.json()
        if not isinstance(body, dict):
            raise FunctionCallError(self.function, response.status_code, None, response.text)
        return body

    def _settle(self, status: dict[str, Any], deadline: float) -> tuple[bool, Any]:
        if status.get("done"):
            if status.get("state") == "completed":
                return True, status.get("result")
            raise FunctionCallError(self.function, 500, {"code": "function_invocation_failed",
                                                         "detail": status.get("error") or status.get("state"), "invocation": status},
                                    str(status.get("error") or ""))
        if time.monotonic() >= deadline:
            raise FunctionCallError(self.function, 408, {"code": "function_invocation_pending",
                                                         "detail": f"invocation {self.invocation_id} is still {status.get('state')}",
                                                         "invocation": status}, "")
        return False, None

    @staticmethod
    def _wait_param(deadline: float) -> dict[str, str]:
        left = max(0, min(_MAX_WAIT_SECONDS, int(deadline - time.monotonic() + 0.999)))
        return {"wait": str(left)} if left > 0 else {}

    async def status(self) -> dict[str, Any]:
        """The invocation's current state."""
        if self._async is None:
            raise RuntimeError("this invocation has no client; use Functions.send")
        return self._status_from(await self._async.get(self._url))

    def status_sync(self) -> dict[str, Any]:
        """status for synchronous handlers."""
        if self._sync is None:
            raise RuntimeError("this invocation has no client; use Functions.send_sync")
        return self._status_from(self._sync.get(self._url))

    async def wait(self, timeout: float = 60.0) -> Any:
        """Wait until the invocation finishes and return its result.

        A failed invocation raises FunctionCallError; so does timeout (seconds)
        passing first, with status 408.
        """
        if self._async is None:
            raise RuntimeError("this invocation has no client; use Functions.send")
        deadline = time.monotonic() + timeout
        while True:
            response = await self._async.get(self._url, params=self._wait_param(deadline), timeout=_MAX_WAIT_SECONDS + 5)
            done, result = self._settle(self._status_from(response), deadline)
            if done:
                return result

    def wait_sync(self, timeout: float = 60.0) -> Any:
        """wait for synchronous handlers."""
        if self._sync is None:
            raise RuntimeError("this invocation has no client; use Functions.send_sync")
        deadline = time.monotonic() + timeout
        while True:
            response = self._sync.get(self._url, params=self._wait_param(deadline), timeout=_MAX_WAIT_SECONDS + 5)
            done, result = self._settle(self._status_from(response), deadline)
            if done:
                return result


class WorkflowRun:
    """A workflow run this function started with start(); only it can read or signal the run."""

    def __init__(self, function: str, run_id: str, platform_url: str = GREGALE_PLATFORM_API_URL,
                 sync_client: httpx.Client | None = None, async_client: httpx.AsyncClient | None = None) -> None:
        self.function = function
        self.run_id = run_id
        self._url = platform_url.rstrip("/") + "/v1/workflow-runs/" + run_id
        self._sync = sync_client
        self._async = async_client

    def __repr__(self) -> str:
        return f"WorkflowRun({self.function!r}, {self.run_id!r})"

    def _status_from(self, response: httpx.Response) -> dict[str, Any]:
        _raise_for(self.function, response)
        body = response.json()
        if not isinstance(body, dict):
            raise FunctionCallError(self.function, response.status_code, None, response.text)
        return body

    def _settle(self, status: dict[str, Any], deadline: float) -> tuple[bool, Any]:
        if status.get("done"):
            if status.get("status") == "succeeded":
                return True, status.get("output")
            raise FunctionCallError(self.function, 500, {"code": "workflow_run_failed",
                                                         "detail": status.get("error") or status.get("status"), "run": status},
                                    str(status.get("error") or ""))
        if time.monotonic() >= deadline:
            raise FunctionCallError(self.function, 408, {"code": "workflow_run_pending",
                                                         "detail": f"workflow run {self.run_id} is still {status.get('status')}",
                                                         "run": status}, "")
        return False, None

    def _client(self, sync: bool) -> Any:
        client = self._sync if sync else self._async
        if client is None:
            raise RuntimeError("this run has no client; use Functions.<name>.start")
        return client

    async def status(self) -> dict[str, Any]:
        """The run's current state."""
        return self._status_from(await self._client(False).get(self._url))

    def status_sync(self) -> dict[str, Any]:
        """status for synchronous handlers."""
        return self._status_from(self._client(True).get(self._url))

    async def wait(self, timeout: float = 60.0) -> Any:
        """Wait until the run finishes and return its output.

        A failed run raises FunctionCallError; so does timeout (seconds)
        passing first, with status 408.
        """
        deadline = time.monotonic() + timeout
        while True:
            response = await self._client(False).get(self._url, params=FunctionInvocation._wait_param(deadline), timeout=_MAX_WAIT_SECONDS + 5)
            done, output = self._settle(self._status_from(response), deadline)
            if done:
                return output

    def wait_sync(self, timeout: float = 60.0) -> Any:
        """wait for synchronous handlers."""
        deadline = time.monotonic() + timeout
        while True:
            response = self._client(True).get(self._url, params=FunctionInvocation._wait_param(deadline), timeout=_MAX_WAIT_SECONDS + 5)
            done, output = self._settle(self._status_from(response), deadline)
            if done:
                return output

    async def signal(self, event: str, payload: Any = None) -> None:
        """Send the run an event its wf.wait_for_event may take."""
        response = await self._client(False).post(self._url + "/events", json={"event": event, "payload": payload if payload is not None else {}})
        _raise_for(self.function, response)

    def signal_sync(self, event: str, payload: Any = None) -> None:
        """signal for synchronous handlers."""
        response = self._client(True).post(self._url + "/events", json={"event": event, "payload": payload if payload is not None else {}})
        _raise_for(self.function, response)


def functions_from_env(env: Mapping[str, str] | None = None) -> dict[str, str]:
    """Parse GREGALE_FUNCTIONS; a missing or malformed value is an empty map."""
    raw = (env if env is not None else os.environ).get(GREGALE_FUNCTIONS_ENV, "")
    if not raw:
        return {}
    try:
        parsed = json.loads(raw)
    except ValueError:
        return {}
    if not isinstance(parsed, dict):
        return {}
    return {str(name): slug for name, slug in parsed.items() if isinstance(slug, str) and slug}


def function_base_url(slug: str, env: Mapping[str, str] | None = None) -> str:
    """The binding URL for slug: its injected GREGALE_SERVICE_<SLUG>_URL, else the alias."""
    key = "GREGALE_SERVICE_" + re.sub(r"[^A-Z0-9]", "_", slug.upper()) + "_URL"
    url = (env if env is not None else os.environ).get(key) or f"http://{slug}.internal:10081"
    return url.rstrip("/")


def _raise_for(function: str, response: httpx.Response) -> None:
    if response.is_success:
        return
    body = response.text
    problem: dict[str, Any] | None = None
    try:
        parsed = json.loads(body)
        if isinstance(parsed, dict):
            problem = parsed
    except ValueError:
        problem = None
    raise FunctionCallError(function, response.status_code, problem, body)


def _output(response: httpx.Response) -> Any:
    if not response.content:
        return None
    if "json" in response.headers.get("content-type", ""):
        return response.json()
    return response.text


def _invocation(function: str, response: httpx.Response, platform_url: str = GREGALE_PLATFORM_API_URL,
                sync_client: httpx.Client | None = None, async_client: httpx.AsyncClient | None = None) -> FunctionInvocation:
    try:
        body = response.json()
    except ValueError:
        body = {}
    invocation_id = body.get("invocation_id") or body.get("id") if isinstance(body, dict) else None
    if not isinstance(invocation_id, str) or not invocation_id:
        raise FunctionCallError(function, response.status_code, body if isinstance(body, dict) else None, "async invocation id missing")
    return FunctionInvocation(function, invocation_id, platform_url, sync_client, async_client)


class FunctionClient:
    """One callable function."""

    def __init__(self, name: str, url: str, sync_client: httpx.Client, async_client: httpx.AsyncClient,
                 platform_url: str = GREGALE_PLATFORM_API_URL) -> None:
        self._name = name
        self._url = url
        self._sync = sync_client
        self._async = async_client
        self._platform_url = platform_url

    def _request(self, input: Any, path: str, headers: Mapping[str, str] | None, send: bool,
                 on_complete: str | None = None) -> dict[str, Any]:
        all_headers = {"content-type": "application/json", "accept": "application/json", **(headers or {}),
                       GREGALE_FUNCTION_CALL_HEADER: "1"}
        if send:
            all_headers[GREGALE_INVOKE_HEADER] = "async"
            if on_complete:
                all_headers[GREGALE_ON_COMPLETE_HEADER] = on_complete
        return {
            "url": self._url + (path if path.startswith("/") else "/" + path),
            "content": json.dumps(input),
            "headers": all_headers,
        }

    async def call(self, input: Any = None, *, path: str = "/", headers: Mapping[str, str] | None = None) -> Any:
        """POST the input and return the parsed output."""
        response = await self._async.post(**self._request(input, path, headers, False))
        _raise_for(self._name, response)
        return _output(response)

    def call_sync(self, input: Any = None, *, path: str = "/", headers: Mapping[str, str] | None = None) -> Any:
        """call for synchronous handlers."""
        response = self._sync.post(**self._request(input, path, headers, False))
        _raise_for(self._name, response)
        return _output(response)

    async def send(self, input: Any = None, *, path: str = "/", headers: Mapping[str, str] | None = None,
                   on_complete: str | None = None) -> FunctionInvocation:
        """Enqueue a durable async invocation and return at once.

        on_complete names a function that receives the completion when it
        finishes: a name this function may call, or "self".
        """
        response = await self._async.post(**self._request(input, path, headers, True, on_complete))
        _raise_for(self._name, response)
        return _invocation(self._name, response, self._platform_url, self._sync, self._async)

    def send_sync(self, input: Any = None, *, path: str = "/", headers: Mapping[str, str] | None = None,
                  on_complete: str | None = None) -> FunctionInvocation:
        """send for synchronous handlers."""
        response = self._sync.post(**self._request(input, path, headers, True, on_complete))
        _raise_for(self._name, response)
        return _invocation(self._name, response, self._platform_url, self._sync, self._async)

    def _map_run(self, inputs: Iterable[Any] | None, path: str = "/", headers: Mapping[str, str] | None = None,
                 invocation_ids: Iterable[str | None] | None = None) -> MapRun:
        return MapRun(self._name, self._platform_url, inputs=inputs, path=path,
                      headers={**(headers or {}), GREGALE_FUNCTION_CALL_HEADER: "1"}, invocation_ids=invocation_ids)

    def map(self, inputs: Iterable[Any], *, ordered: bool = True, path: str = "/",
            headers: Mapping[str, str] | None = None) -> AsyncIterator[MapResult[Any]]:
        """Run the function once per input, in parallel, and yield each result.

        Every input is a durable async invocation with the function's retries.
        One that finally fails yields a MapResult with ``error`` set; the rest
        carry on. ``ordered=False`` yields results as they finish. Inputs are
        read from the iterable as the map sends them.
        """
        return map_results(self._map_run(inputs, path, headers), self._async, ordered)

    def map_sync(self, inputs: Iterable[Any], *, ordered: bool = True, path: str = "/",
                 headers: Mapping[str, str] | None = None) -> Iterator[MapResult[Any]]:
        """map for synchronous handlers."""
        return map_results_sync(self._map_run(inputs, path, headers), self._sync, ordered)

    async def send_map(self, inputs: Iterable[Any], *, path: str = "/",
                       headers: Mapping[str, str] | None = None) -> FunctionMap:
        """Start a map and return once every input is queued; collect it now or later.

        Raises FunctionMapSendError, with the ids queued so far, when it stops partway.
        """
        ids, refused = await map_send(self._map_run(inputs, path, headers), self._async)
        return FunctionMap(self._map_run, ids, self._sync, self._async, refused)

    def send_map_sync(self, inputs: Iterable[Any], *, path: str = "/",
                      headers: Mapping[str, str] | None = None) -> FunctionMap:
        """send_map for synchronous handlers."""
        ids, refused = map_send_sync(self._map_run(inputs, path, headers), self._sync)
        return FunctionMap(self._map_run, ids, self._sync, self._async, refused)

    def attach_map(self, invocation_ids: Iterable[str | None]) -> FunctionMap:
        """Collect a map this function started earlier, from its saved invocation_ids."""
        return FunctionMap(self._map_run, list(invocation_ids), self._sync, self._async, {})

    def _start_request(self, input: Any, idempotency_key: str | None) -> dict[str, Any]:
        headers = {"content-type": "application/json", "accept": "application/json"}
        if idempotency_key:
            headers["idempotency-key"] = idempotency_key
        return {"url": self._platform_url.rstrip("/") + "/v1/workflow-runs",
                "content": json.dumps({"function": self._name, "input": input}), "headers": headers}

    def _run(self, response: httpx.Response) -> WorkflowRun:
        _raise_for(self._name, response)
        try:
            body = response.json()
        except ValueError:
            body = {}
        run_id = body.get("id") if isinstance(body, dict) else None
        if not isinstance(run_id, str) or not run_id:
            raise FunctionCallError(self._name, response.status_code, body if isinstance(body, dict) else None, "workflow run id missing")
        return WorkflowRun(self._name, run_id, self._platform_url, self._sync, self._async)

    async def start(self, input: Any = None, *, idempotency_key: str | None = None) -> WorkflowRun:
        """Start a run of this workflow function and return its handle at once."""
        return self._run(await self._async.post(**self._start_request(input, idempotency_key)))

    def start_sync(self, input: Any = None, *, idempotency_key: str | None = None) -> WorkflowRun:
        """start for synchronous handlers."""
        return self._run(self._sync.post(**self._start_request(input, idempotency_key)))


class Functions:
    """The functions this function may call, by attribute or item name."""

    def __init__(
        self,
        functions: Mapping[str, str] | None = None,
        *,
        env: Mapping[str, str] | None = None,
        sync_transport: httpx.BaseTransport | None = None,
        async_transport: httpx.AsyncBaseTransport | None = None,
        timeout: float | None = 30.0,
    ) -> None:
        self._env = env
        self._names = dict(functions) if functions is not None else functions_from_env(env)
        self._sync = httpx.Client(transport=GregaleReleaseTransport(sync_transport), timeout=timeout)
        self._async = httpx.AsyncClient(transport=AsyncGregaleReleaseTransport(async_transport), timeout=timeout)
        self._clients: dict[str, FunctionClient] = {}

    def __getitem__(self, name: str) -> FunctionClient:
        client = self._clients.get(name)
        if client is not None:
            return client
        slug = self._names.get(name)
        if not slug:
            known = ", ".join(sorted(self._names))
            hint = f"callable: {known}" if known else "GREGALE_FUNCTIONS is not set"
            raise KeyError(f"function {name} is not callable from here; {hint} (deploy the functions project, or add the app to calls:)")
        platform_url = (self._env if self._env is not None else os.environ).get("GREGALE_PLATFORM_API_URL") or GREGALE_PLATFORM_API_URL
        client = FunctionClient(name, function_base_url(slug, self._env), self._sync, self._async, platform_url)
        self._clients[name] = client
        return client

    def __getattr__(self, name: str) -> FunctionClient:
        if name.startswith("_"):
            raise AttributeError(name)
        try:
            return self[name]
        except KeyError as err:
            raise AttributeError(str(err)) from None


functions = Functions()

__all__ = [
    "GREGALE_FUNCTIONS_ENV",
    "GREGALE_INVOKE_HEADER",
    "GREGALE_ON_COMPLETE_HEADER",
    "GREGALE_PLATFORM_API_URL",
    "FunctionCallError",
    "FunctionClient",
    "FunctionInvocation",
    "FunctionMap",
    "FunctionMapSendError",
    "Functions",
    "MapResult",
    "function_base_url",
    "functions",
    "functions_from_env",
    "WorkflowRun",
]
