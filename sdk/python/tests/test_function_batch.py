import asyncio
import inspect
import threading
import time

import pytest

from gregale import batched, function
from gregale.release_context import (
    current_gregale_async_hop,
    current_gregale_customer,
    current_gregale_release,
    gregale_request_time_remaining_ms,
    with_gregale_request_context,
)


def run(coro):
    return asyncio.run(asyncio.wait_for(coro, 10))


def test_groups_concurrent_requests_up_to_max_size():
    sizes = []

    @function(concurrency=4)
    @batched(max_size=4, wait_ms=30)
    async def handler(events, contexts):
        sizes.append(len(events))
        assert contexts == [f"ctx-{e}" for e in events]
        return [e * 10 for e in events]

    async def main():
        return await asyncio.gather(*(handler(i, f"ctx-{i}") for i in range(6)))

    # The adapter runs an async handler as a task only when it sees one.
    assert inspect.iscoroutinefunction(handler)
    assert handler.__gregale_config__ == {"concurrency": 4}
    assert run(main()) == [0, 10, 20, 30, 40, 50]
    assert sizes == [4, 2]


def test_one_failed_item_fails_only_its_request():
    @batched(max_size=3)
    async def handler(events, contexts):
        return [ValueError("bad item") if e == 1 else e for e in events]

    async def main():
        return await asyncio.gather(*(handler(i, None) for i in range(3)), return_exceptions=True)

    first, second, third = run(main())
    assert (first, third) == (0, 2)
    assert isinstance(second, ValueError)


@pytest.mark.parametrize("answer", [None, [1], "ab"])
def test_a_wrong_answer_fails_the_batch(answer):
    @batched(max_size=2)
    async def handler(events, contexts):
        return answer

    async def main():
        return await asyncio.gather(handler(1, None), handler(2, None), return_exceptions=True)

    assert all(isinstance(r, TypeError) and "one result per event" in str(r) for r in run(main()))


def test_cancelled_requests():
    seen, stopped = [], []

    @batched(max_size=2, wait_ms=50)
    async def handler(events, contexts):
        seen.append(events)
        try:
            await asyncio.sleep(0.05 if "b" in events else 5)
        finally:
            stopped.append(events)
        return events

    async def main():
        # Cancelled while waiting: it is not in the batch.
        waiting = asyncio.create_task(handler("a", None))
        await asyncio.sleep(0)
        waiting.cancel()
        assert await handler("b", None) == "b"
        assert seen == [["b"]]
        # One of two cancelled: the other still gets its answer.
        gone, kept = asyncio.create_task(handler("a", None)), asyncio.create_task(handler("b", None))
        await asyncio.sleep(0.01)
        gone.cancel()
        assert await kept == "b"
        # All cancelled: the handler is stopped before the last one ends.
        both = [asyncio.create_task(handler(x, None)) for x in "xy"]
        await asyncio.sleep(0.01)
        for task in both:
            task.cancel()
        await asyncio.wait(both)
        assert stopped[-1] == ["x", "y"]
        assert all(task.cancelled() for task in both)

    run(main())


def test_sync_handler_groups_threads():
    calls = []

    @batched(max_size=3, wait_ms=2000)
    def handler(events, contexts):
        calls.append(sorted(events))
        return [KeyError(e) if e == 2 else e + 100 for e in events]

    out = {}

    def request(i):
        try:
            out[i] = handler(i, None)
        except KeyError:
            out[i] = "failed"

    assert not inspect.iscoroutinefunction(handler)
    started = time.monotonic()
    threads = [threading.Thread(target=request, args=(i,)) for i in range(3)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(10)
    assert out == {0: 100, 1: 101, 2: "failed"}
    assert calls == [[0, 1, 2]]
    assert time.monotonic() - started < 2, "a full batch does not wait"


def test_sync_handler_that_raises_releases_every_thread():
    @batched(max_size=2, wait_ms=5)
    def handler(events, contexts):
        raise ValueError("down")

    for _ in range(2):
        with pytest.raises(ValueError, match="down"):
            handler(1, None)


def test_a_worker_of_one_request_does_not_wait(monkeypatch, capsys):
    monkeypatch.setenv("FAAS_PERSISTENT_WORKER", "1")
    monkeypatch.delenv("FAAS_FUNCTION_CONCURRENCY", raising=False)

    @batched(max_size=8, wait_ms=30_000)
    async def handler(events, contexts):
        return events

    assert run(handler("only", None)) == "only"
    assert "set its concurrency to 8 or more" in capsys.readouterr().err


def test_refuses_bad_options():
    for bad in ({"max_size": 0}, {"max_size": True}, {"max_size": 2.5}, {"max_size": 2, "wait_ms": -1}, {"max_size": 2, "wait_ms": 60_001}):
        with pytest.raises(ValueError):
            batched(**bad)


ACME, OTHER = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"


def request_context(ms, customer, hop):
    return with_gregale_request_context(
        {
            "X-Faas-Deadline-Ms": str(ms),
            "X-Faas-Platform-Tenant-Id": customer,
            "X-Gregale-Release": "r1",
            "X-Gregale-Async-Hop": str(hop),
        }
    )


def read_context():
    left = gregale_request_time_remaining_ms()
    assert 50_000 < left <= 60_000, left
    return current_gregale_customer(), current_gregale_release(), current_gregale_async_hop()


def test_an_async_batch_runs_in_the_live_request_with_the_most_time():
    seen = []

    @batched(max_size=3, wait_ms=20)
    async def handler(events, contexts):
        seen.append(read_context())
        return events

    async def call(ms, customer, hop):
        with request_context(ms, customer, hop):
            return await handler(customer, None)

    async def main():
        cancelled = asyncio.create_task(call(90_000, OTHER, 9))
        await asyncio.sleep(0)
        cancelled.cancel()
        await asyncio.gather(cancelled, call(1_000, ACME, 3), call(60_000, ACME, 1), return_exceptions=True)
        await asyncio.gather(call(1_000, ACME, 3), call(60_000, OTHER, 1))

    run(main())
    assert seen == [(ACME, "r1", "3"), (None, "r1", "3")]


def test_a_threaded_batch_runs_in_the_request_with_the_most_time():
    seen = []

    @batched(max_size=2, wait_ms=2_000)
    def handler(events, contexts):
        seen.append(read_context())
        return events

    def call(ms, customer):
        with request_context(ms, customer, 1):
            handler(customer, None)

    threads = [threading.Thread(target=call, args=args) for args in ((1_000, ACME), (60_000, OTHER))]
    for thread in threads:
        thread.start()
        time.sleep(0.05)
    for thread in threads:
        thread.join(10)
    assert seen == [(None, "r1", "1")]
