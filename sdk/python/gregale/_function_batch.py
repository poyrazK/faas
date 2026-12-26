"""One handler call for several requests (ADR-20261225210000).

    from gregale import batched, function

    @function(concurrency=16)
    @batched(max_size=16, wait_ms=20)
    async def handler(events, contexts):
        vectors = await embed([event["body"]["text"] for event in events])
        return [{"body": {"vector": vector}} for vector in vectors]

The function's ``concurrency`` lets one worker take several requests at once;
``batched`` groups those that arrive together. Every request stays open until
its batch answers, so nothing runs while the instance is parked.
"""

from __future__ import annotations

import asyncio
import functools
import inspect
import os
import sys
import threading
from collections.abc import Callable
from contextvars import Context, copy_context
from typing import Any

from .release_context import shared_request_context

#: How long after its first request a batch waits by default, in ms.
BATCH_DEFAULT_WAIT_MS = 10
#: The longest a batch may wait for more requests, in ms.
BATCH_MAX_WAIT_MS = 60_000


def batched(*, max_size: int, wait_ms: float = BATCH_DEFAULT_WAIT_MS) -> Callable[[Callable[..., Any]], Callable[..., Any]]:
    """Turn a handler of many events into a function handler.

    The handler takes ``(events, contexts)``, two lists in the same order, and
    returns one result per event. A result that is an exception fails that
    request only; a raise, or an answer of another length, fails every request
    of the batch. ``max_size`` is the most requests in one call: a worker holds
    at most the function's ``concurrency`` requests, so set that to at least
    ``max_size``. ``wait_ms`` is how long after its first request a batch waits
    for more.

    An ``async def`` handler runs as one task; a plain ``def`` handler runs on
    one of the batch's request threads.
    """
    if not isinstance(max_size, int) or isinstance(max_size, bool) or max_size < 1:
        raise ValueError("batched max_size must be a whole number of at least 1")
    if not 0 <= wait_ms <= BATCH_MAX_WAIT_MS:
        raise ValueError(f"batched wait_ms must be from 0 to {BATCH_MAX_WAIT_MS}")
    limit = min(max_size, _worker_concurrency(max_size))
    if limit < max_size:
        plural = "" if limit == 1 else "s"
        print(
            f"gregale: batched max_size is {max_size}, but a worker of this function takes {limit} request{plural} at once; "
            f"set its concurrency to {max_size} or more",
            file=sys.stderr,
            flush=True,
        )

    def decorate(handle: Callable[..., Any]) -> Callable[..., Any]:
        if inspect.iscoroutinefunction(handle):
            batcher = _AsyncBatcher(handle, limit, wait_ms / 1000)

            @functools.wraps(handle)
            async def handler(event: Any, ctx: Any) -> Any:
                return await batcher.submit(event, ctx)

            return handler
        threads = _ThreadBatcher(handle, limit, wait_ms / 1000)

        @functools.wraps(handle)
        def sync_handler(event: Any, ctx: Any) -> Any:
            return threads.submit(event, ctx)

        return sync_handler

    return decorate


def _worker_concurrency(otherwise: int) -> int:
    """The requests this worker takes at once; outside a Gregale worker, no limit."""
    if os.environ.get("FAAS_PERSISTENT_WORKER") != "1":
        return otherwise
    try:
        return max(int(os.environ.get("FAAS_FUNCTION_CONCURRENCY", "1")), 1)
    except ValueError:
        return 1


def _check(results: Any, count: int) -> list[Any]:
    if not isinstance(results, (list, tuple)):
        raise TypeError(f"a batched handler returns one result per event: got {type(results).__name__} for {count} events")
    if len(results) != count:
        raise TypeError(f"a batched handler returns one result per event: got {len(results)} results for {count} events")
    return list(results)


class _AsyncBatch:
    def __init__(self) -> None:
        self.items: list[tuple[Any, Any, asyncio.Future[Any], Context]] = []
        self.live = 0
        self.timer: asyncio.TimerHandle | None = None
        self.task: asyncio.Task[None] | None = None

    def drop_cancelled(self) -> None:
        """Drops requests cancelled while they waited, even ones whose task
        has not run since."""
        self.items = [item for item in self.items if not item[2].done()]


class _AsyncBatcher:
    def __init__(self, handle: Callable[..., Any], limit: int, wait: float) -> None:
        self._handle, self._limit, self._wait = handle, limit, wait
        self._open: _AsyncBatch | None = None

    async def submit(self, event: Any, ctx: Any) -> Any:
        loop = asyncio.get_running_loop()
        batch = self._open
        if batch is None:
            batch = self._open = _AsyncBatch()
            batch.timer = loop.call_later(self._wait, self._start, batch)
        answer: asyncio.Future[Any] = loop.create_future()
        batch.drop_cancelled()
        batch.items.append((event, ctx, answer, copy_context()))
        batch.live += 1
        if len(batch.items) >= self._limit:
            self._start(batch)
        try:
            return await answer
        except asyncio.CancelledError:
            batch.live -= 1
            if batch.task is None:
                # Cancelled while it waited: it leaves the batch.
                batch.drop_cancelled()
                if not batch.items:
                    self._close(batch)
            elif batch.live == 0:
                # The last request to go keeps its slot until the handler stopped.
                batch.task.cancel()
                await asyncio.wait({batch.task})
            raise

    def _close(self, batch: _AsyncBatch) -> None:
        if batch.timer is not None:
            batch.timer.cancel()
        if self._open is batch:
            self._open = None

    def _start(self, batch: _AsyncBatch) -> None:
        self._close(batch)
        batch.drop_cancelled()
        if batch.items and batch.task is None:
            # The task copies the context it is made in.
            context = shared_request_context([item[3] for item in batch.items])
            batch.task = context.run(asyncio.get_running_loop().create_task, self._run(batch))

    async def _run(self, batch: _AsyncBatch) -> None:
        items = list(batch.items)
        try:
            results = _check(await self._handle([i[0] for i in items], [i[1] for i in items]), len(items))
        except asyncio.CancelledError:
            for _, _, answer, _ in items:
                answer.cancel()
            raise
        except Exception as err:  # noqa: BLE001 - every request of the batch reports it
            results = [err] * len(items)
        for (_, _, answer, _), result in zip(items, results):
            if answer.done():
                continue
            if isinstance(result, Exception):
                answer.set_exception(result)
            else:
                answer.set_result(result)


class _ThreadBatch:
    def __init__(self) -> None:
        self.items: list[tuple[Any, Any, Context]] = []
        self.results: list[Any] = []
        self.full = threading.Event()
        self.done = threading.Event()


class _ThreadBatcher:
    """Groups the requests of a threaded worker: the thread of a batch's first
    request waits for the others, then runs the handler for all of them."""

    def __init__(self, handle: Callable[..., Any], limit: int, wait: float) -> None:
        self._handle, self._limit, self._wait = handle, limit, wait
        self._lock = threading.Lock()
        self._open: _ThreadBatch | None = None

    def submit(self, event: Any, ctx: Any) -> Any:
        with self._lock:
            batch = self._open
            first = batch is None
            if batch is None:
                batch = self._open = _ThreadBatch()
            index = len(batch.items)
            batch.items.append((event, ctx, copy_context()))
            if len(batch.items) >= self._limit:
                self._open = None
                batch.full.set()
        if first:
            batch.full.wait(self._wait)
            with self._lock:
                if self._open is batch:
                    self._open = None
            self._run(batch)
        else:
            batch.done.wait()
        result = batch.results[index]
        if isinstance(result, Exception):
            raise result
        return result

    def _run(self, batch: _ThreadBatch) -> None:
        count = len(batch.items)
        try:
            context = shared_request_context([i[2] for i in batch.items])
            batch.results = _check(context.run(self._handle, [i[0] for i in batch.items], [i[1] for i in batch.items]), count)
        except Exception as err:  # noqa: BLE001 - every request of the batch reports it
            batch.results = [err] * count
        except BaseException as err:
            batch.results = [RuntimeError(f"the batch ended with {type(err).__name__}")] * count
            raise
        finally:
            batch.done.set()


__all__ = ("BATCH_DEFAULT_WAIT_MS", "BATCH_MAX_WAIT_MS", "batched")
