"""A function's map(): one durable async invocation per input (ADR-20261225120000).

MapRun is the map's bookkeeping, shared by the sync and async drivers. It
sends inputs in batches, keeps at most ``_WINDOW`` of them unfinished so one
read covers them all, and waits when the callee's plan says it is full.
"""

from __future__ import annotations

import asyncio
import json
import math
import time
from collections import deque
from collections.abc import AsyncIterator, Callable, Iterable, Iterator, Mapping
from dataclasses import dataclass
from typing import Any, Generic, TypeVar
from urllib.parse import quote

import httpx

T = TypeVar("T")

_BATCH_INPUTS = 100
_BATCH_BYTES = 7 << 20
# A slow iterable's batch is sent once it has been filling this long.
_BATCH_FILL_SECONDS = 0.05
_WINDOW = 1000
_WAIT_SECONDS = 20
_BACKOFF_SECONDS = 5.0
_MAX_UNAVAILABLE = 5


class FunctionCallError(Exception):
    """The callee answered with a non-2xx status."""

    def __init__(self, function: str, status: int, problem: dict[str, Any] | None, body: str) -> None:
        self.function = function
        self.status = status
        self.problem = problem
        self.code = str((problem or {}).get("code") or "")
        detail = (problem or {}).get("detail") or body[:200]
        message = f"function {function} answered {status}"
        if self.code:
            message += f" ({self.code})"
        if detail:
            message += f": {detail}"
        super().__init__(message)


class FunctionMapSendError(Exception):
    """send_map could not queue every input.

    ``invocation_ids`` holds the ids of the ones it did queue, which keep
    running: collect them with ``attach_map``. ``__cause__`` is what went wrong.
    Inputs past the end of ``invocation_ids`` were not sent, except that a
    request cut off by a network error may still have queued its batch.
    """

    def __init__(self, function: str, invocation_ids: list[str | None], cause: Exception) -> None:
        self.invocation_ids = invocation_ids
        super().__init__(f"function {function}: the map stopped after {len(invocation_ids)} inputs: {cause}")


@dataclass(frozen=True)
class MapResult(Generic[T]):
    """One input's outcome: ``value`` when it succeeded, ``error`` when it finally failed."""

    index: int
    invocation_id: str | None
    value: T | None = None
    error: FunctionCallError | None = None

    @property
    def ok(self) -> bool:
        return self.error is None


class MapRun:
    def __init__(self, function: str, platform_url: str, *, inputs: Iterable[Any] | None, path: str,
                 headers: Mapping[str, str], invocation_ids: Iterable[str | None] | None = None) -> None:
        self._function = self.function = function
        self._platform = platform_url.rstrip("/")
        self._path = path if path.startswith("/") else "/" + path
        self._headers = {**headers, "content-type": "application/json", "accept": "application/json"}
        self._inputs = enumerate(inputs if inputs is not None else ())
        self._attached = enumerate(invocation_ids if invocation_ids is not None else ())
        self._unsent: deque[tuple[int, str]] = deque()
        self._drained = False
        self._running: dict[str, int] = {}
        self._ready: list[MapResult[Any]] = []
        self._retry_at = 0.0
        self._unavailable = 0
        self.ids: dict[int, str | None] = {}

    # Sending.

    def next_batch(self, window: int | None = _WINDOW) -> list[tuple[int, str]]:
        """The inputs to send now; empty when done, full or backing off."""
        room = _BATCH_INPUTS if window is None else min(_BATCH_INPUTS, window - len(self._running))
        if room <= 0 or time.monotonic() < self._retry_at:
            return []
        batch: list[tuple[int, str]] = []
        size = 0
        started = time.monotonic()
        while len(batch) < room:
            if not self._unsent:
                if batch and time.monotonic() - started > _BATCH_FILL_SECONDS:
                    break
                try:
                    index, value = next(self._inputs)
                except StopIteration:
                    self._drained = True
                    break
                self._unsent.append((index, json.dumps(value)))
            if batch and size + len(self._unsent[0][1]) > _BATCH_BYTES:
                break
            item = self._unsent.popleft()
            size += len(item[1]) + 1
            batch.append(item)
        return batch

    def send_request(self, batch: list[tuple[int, str]]) -> dict[str, Any]:
        return {"url": f"{self._platform}/v1/function-maps/{quote(self._function, safe='')}", "params": {"path": self._path},
                "headers": self._headers, "content": '{"inputs":[' + ",".join(item[1] for item in batch) + "]}"}

    def sent(self, batch: list[tuple[int, str]], response: httpx.Response) -> None:
        problem: dict[str, Any] | None = None
        accepted: list[str] = []
        status = response.status_code
        if response.is_success:
            body = _object(response) or {}
            accepted = [str(i) for i in body.get("invocation_ids") or []]
            problem = body.get("refused")
            if problem is None and len(accepted) == len(batch):
                self._unavailable = 0
            elif problem is None:
                raise FunctionCallError(self._function, status, body, "map invocation ids missing")
            else:
                status = int(problem.get("status") or 500)
        else:
            problem = _object(response)
        for (index, _), invocation_id in zip(batch, accepted):
            self.ids[index] = invocation_id
            self._running[invocation_id] = index
        rest = batch[len(accepted):]
        if not rest:
            return
        error = FunctionCallError(self._function, status, problem, response.text)
        if status in (429, 503):
            self._back_off(error, response.headers.get("retry-after"), progress=bool(accepted))
        elif status == 413 and (response.is_success or len(rest) == 1):
            # Only this input is too large; the ones after it were not tried.
            index, _ = rest.pop(0)
            self.ids[index] = None
            self._ready.append(MapResult(index, None, error=error))
        else:
            raise error
        self._unsent.extendleft(reversed(rest))

    def _back_off(self, error: FunctionCallError, retry_after: str | None = None, progress: bool = False) -> None:
        # 429 is the plan's rate or backlog, which drains; 503 may not.
        if error.status == 503:
            self._unavailable = 1 if progress else self._unavailable + 1
            if self._unavailable >= _MAX_UNAVAILABLE:
                raise error
        try:
            wait = float(retry_after or _BACKOFF_SECONDS)
        except ValueError:
            wait = _BACKOFF_SECONDS
        self._retry_at = time.monotonic() + min(max(wait, 0.1), _BACKOFF_SECONDS)

    # Collecting.

    def attach(self) -> None:
        """Start watching saved ids, up to the window."""
        while len(self._running) < _WINDOW:
            try:
                index, invocation_id = next(self._attached)
            except StopIteration:
                return
            self.ids[index] = invocation_id
            if invocation_id:
                self._running[invocation_id] = index
            else:
                self._ready.append(MapResult(index, None, error=FunctionCallError(
                    self._function, 413, {"code": "function_map_input_refused", "detail": "this input was refused when the map was sent"}, "")))

    def results_request(self) -> dict[str, Any]:
        wait = _WAIT_SECONDS
        if self.sending and len(self._running) < _WINDOW:
            # More inputs to send: only wait while the platform asked us to.
            wait = math.ceil(self.pause())
        return {"url": f"{self._platform}/v1/invocations/results", "params": {"wait": str(wait)} if wait else {},
                "headers": self._headers, "content": json.dumps({"invocation_ids": list(self._running)}),
                "timeout": _WAIT_SECONDS + 15}

    def collected(self, response: httpx.Response | None) -> bool:
        """Take a results answer; None is a read that never got one.

        False asks the caller to pause, then read again.
        """
        if response is None or response.status_code in (429, 503):
            self._back_off(FunctionCallError(self._function, 503, _object(response) if response is not None else None,
                                             "map results are unavailable"))
            return False
        body = _object(response)
        if not response.is_success or body is None:
            raise FunctionCallError(self._function, response.status_code, body, response.text)
        self._unavailable = 0
        if body.get("results"):
            self._retry_at = 0.0
        for status in body.get("results") or []:
            index = self._running.pop(status.get("id"), None)
            if index is None:
                continue
            if status.get("state") == "completed":
                self._ready.append(MapResult(index, status["id"], value=status.get("result")))
                continue
            detail = str(status.get("error") or status.get("state") or "")
            self._ready.append(MapResult(index, status["id"], error=FunctionCallError(
                self._function, 500, {"code": "function_invocation_failed", "detail": detail, "invocation": status}, detail)))
        for invocation_id in body.get("missing") or []:
            index = self._running.pop(invocation_id, None)
            if index is not None:
                self._ready.append(MapResult(index, invocation_id, error=FunctionCallError(
                    self._function, 404, {"code": "function_invocation_missing",
                                          "detail": "this function did not send the invocation, or its result has expired"}, "")))
        return True

    def take_ready(self) -> list[MapResult[Any]]:
        ready, self._ready = self._ready, []
        return ready

    @property
    def waiting(self) -> bool:
        return bool(self._running)

    @property
    def sending(self) -> bool:
        return not self._drained or bool(self._unsent)

    def pause(self) -> float:
        return max(0.0, self._retry_at - time.monotonic())


def _object(response: httpx.Response) -> dict[str, Any] | None:
    try:
        body = json.loads(response.text)
    except ValueError:
        return None
    return body if isinstance(body, dict) else None


class _Order:
    """Holds results back until every earlier input's has been yielded."""

    def __init__(self, ordered: bool) -> None:
        self._ordered = ordered
        self._next = 0
        self._held: dict[int, MapResult[Any]] = {}

    def release(self, results: list[MapResult[Any]]) -> list[MapResult[Any]]:
        if not self._ordered:
            return results
        for result in results:
            self._held[result.index] = result
        out = []
        while self._next in self._held:
            out.append(self._held.pop(self._next))
            self._next += 1
        return out


async def map_results(run: MapRun, client: httpx.AsyncClient, ordered: bool) -> AsyncIterator[MapResult[Any]]:
    order = _Order(ordered)
    while True:
        failure: Exception | None = None
        try:
            run.attach()
            batch = run.next_batch()
            if batch:
                run.sent(batch, await client.post(**run.send_request(batch)))
            if run.waiting:
                try:
                    response = await client.post(**run.results_request())
                except httpx.TransportError:
                    response = None
                if not run.collected(response):
                    await asyncio.sleep(run.pause())
            elif run.sending and run.pause():
                await asyncio.sleep(run.pause())
        except Exception as err:  # noqa: BLE001 - results that already came in go out first
            failure = err
        for result in order.release(run.take_ready()):
            yield result
        if failure is not None:
            raise failure
        if not run.waiting and not run.sending:
            run.attach()
            if not run.waiting:
                for result in order.release(run.take_ready()):
                    yield result
                return


def map_results_sync(run: MapRun, client: httpx.Client, ordered: bool) -> Iterator[MapResult[Any]]:
    order = _Order(ordered)
    while True:
        failure: Exception | None = None
        try:
            run.attach()
            batch = run.next_batch()
            if batch:
                run.sent(batch, client.post(**run.send_request(batch)))
            if run.waiting:
                try:
                    response = client.post(**run.results_request())
                except httpx.TransportError:
                    response = None
                if not run.collected(response):
                    time.sleep(run.pause())
            elif run.sending and run.pause():
                time.sleep(run.pause())
        except Exception as err:  # noqa: BLE001 - results that already came in go out first
            failure = err
        yield from order.release(run.take_ready())
        if failure is not None:
            raise failure
        if not run.waiting and not run.sending:
            run.attach()
            if not run.waiting:
                yield from order.release(run.take_ready())
                return


def _stopped(run: MapRun, cause: Exception) -> Exception:
    ids = [run.ids[i] for i in range(len(run.ids))]
    if not any(ids):
        return cause
    error = FunctionMapSendError(run.function, ids, cause)
    error.__cause__ = cause
    return error


def _queued(run: MapRun) -> tuple[list[str | None], dict[int, MapResult[Any]]]:
    return [run.ids[i] for i in range(len(run.ids))], {r.index: r for r in run.take_ready()}


async def map_send(run: MapRun, client: httpx.AsyncClient) -> tuple[list[str | None], dict[int, MapResult[Any]]]:
    try:
        while run.sending:
            batch = run.next_batch(None)
            if batch:
                run.sent(batch, await client.post(**run.send_request(batch)))
            if run.sending and run.pause():
                await asyncio.sleep(run.pause())
    except Exception as err:
        raise _stopped(run, err)
    return _queued(run)


def map_send_sync(run: MapRun, client: httpx.Client) -> tuple[list[str | None], dict[int, MapResult[Any]]]:
    try:
        while run.sending:
            batch = run.next_batch(None)
            if batch:
                run.sent(batch, client.post(**run.send_request(batch)))
            if run.sending and run.pause():
                time.sleep(run.pause())
    except Exception as err:
        raise _stopped(run, err)
    return _queued(run)


class FunctionMap:
    """A map whose inputs are all queued.

    ``invocation_ids`` has one id per input, in order (None for an input that
    was refused). Save it to collect the results from a later request with
    ``functions.<name>.attach_map(ids)``; only the function that started the
    map can read them.
    """

    def __init__(self, new_run: Callable[..., MapRun], invocation_ids: list[str | None], sync_client: httpx.Client,
                 async_client: httpx.AsyncClient, refused: dict[int, MapResult[Any]]) -> None:
        sent = [i for i in invocation_ids if i]
        if len(set(sent)) != len(sent):
            raise ValueError("a map's invocation_ids cannot repeat")
        self.invocation_ids = invocation_ids
        self._new_run = new_run
        self._sync = sync_client
        self._async = async_client
        self._refused = refused

    def __len__(self) -> int:
        return len(self.invocation_ids)

    def _run(self) -> MapRun:
        return self._new_run(None, invocation_ids=self.invocation_ids)

    async def results(self, *, ordered: bool = True) -> AsyncIterator[MapResult[Any]]:
        """Yield each input's result, waiting for the ones still running."""
        async for result in map_results(self._run(), self._async, ordered):
            yield self._refused.get(result.index, result)

    def results_sync(self, *, ordered: bool = True) -> Iterator[MapResult[Any]]:
        """results for synchronous handlers."""
        for result in map_results_sync(self._run(), self._sync, ordered):
            yield self._refused.get(result.index, result)
