import asyncio
import json
import time

import httpx
import pytest

from gregale import _function_map
from gregale.functions_runtime import FunctionCallError, Functions, FunctionMapSendError


class Platform:
    """The map routes of api.svc.gregale, with a small callee behind them."""

    def __init__(self, *, backlog=None, fail=(), too_big=None, newest_first=False, refuse_sends=(), drop_sends=0, too_big_status=413):
        self.backlog, self.fail, self.too_big, self.newest_first = backlog, fail, too_big, newest_first
        self.refuse_sends = list(refuse_sends)
        self.drop_sends, self.too_big_status, self.answered = drop_sends, too_big_status, {}
        self.values, self.running, self.requests, self.next_id = {}, [], [], 0

    def __call__(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(request)
        body = json.loads(request.content)
        if request.url.path == "/v1/invocations/results":
            return self._results(body["invocation_ids"])
        assert request.url.path == "/v1/function-maps/resize"
        assert request.headers["x-gregale-function-call"] == "1"
        if self.refuse_sends and (refusal := self.refuse_sends.pop(0)) is not None:
            return refusal
        # A repeated key gets the first answer, as the gateway gives it.
        answer = self.answered.setdefault(body["key"], None) or self._admit(body)
        self.answered[body["key"]] = answer
        if self.drop_sends > 0:
            self.drop_sends -= 1
            raise httpx.ReadError("reset")
        return answer

    def _admit(self, body):
        assert len(body["inputs"]) <= 100
        ids = []
        for value in body["inputs"]:
            if self.backlog is not None and len(self.running) >= self.backlog:
                return httpx.Response(202, json={"invocation_ids": ids, "refused": {"status": 429, "code": "plan_async_backlog"}})
            if value == self.too_big:
                return httpx.Response(202, json={"invocation_ids": ids, "refused": {"status": self.too_big_status, "code": "plan_source_bytes"}})
            self.next_id += 1
            invocation_id = f"inv-{self.next_id}"
            self.values[invocation_id] = value
            self.running.append(invocation_id)
            ids.append(invocation_id)
        return httpx.Response(202, json={"invocation_ids": ids})

    def _results(self, ids):
        assert len(ids) <= 1000
        done = list(reversed(ids)) if self.newest_first else ids
        results = []
        for invocation_id in done[:7]:
            if invocation_id not in self.values:
                return httpx.Response(200, json={"results": results, "missing": [invocation_id]})
            if invocation_id in self.running:
                self.running.remove(invocation_id)
            value = self.values[invocation_id]
            if value in self.fail:
                results.append({"id": invocation_id, "state": "failed", "done": True, "attempts": 3, "error": "boom"})
            else:
                results.append({"id": invocation_id, "state": "completed", "done": True, "attempts": 1, "result": value * 2})
        return httpx.Response(200, json={"results": results})


@pytest.fixture(autouse=True)
def fast_backoff(monkeypatch):
    monkeypatch.setattr(_function_map, "_BACKOFF_SECONDS", 0.01)
    # A busy machine must not split a batch the tests count.
    monkeypatch.setattr(_function_map, "_BATCH_FILL_SECONDS", 5)


def client(platform):
    transport = httpx.MockTransport(platform)
    return Functions({"resize": "shop-resize"}, env={}, sync_transport=transport, async_transport=transport).resize


def test_map_yields_every_result_in_input_order():
    platform = Platform(newest_first=True)
    results = list(client(platform).map_sync(range(250)))
    assert [r.value for r in results] == [i * 2 for i in range(250)]
    assert [r.index for r in results] == list(range(250))
    assert all(r.ok and r.invocation_id for r in results)


def test_async_map_matches_sync():
    async def run():
        return [r.value async for r in client(Platform()).map(range(120))]

    assert asyncio.run(run()) == [i * 2 for i in range(120)]


def test_unordered_map_yields_as_results_finish():
    results = list(client(Platform(newest_first=True)).map_sync(range(100), ordered=False))
    assert results[0].index == 99
    assert sorted(r.value for r in results) == [i * 2 for i in range(100)]


def test_a_failed_input_is_an_error_beside_the_results():
    results = list(client(Platform(fail={3})).map_sync(range(6)))
    assert [r.ok for r in results] == [True, True, True, False, True, True]
    assert isinstance(results[3].error, FunctionCallError)
    assert results[3].error.code == "function_invocation_failed" and "boom" in str(results[3].error)


def test_a_full_backlog_waits_for_results_and_loses_no_input():
    platform = Platform(backlog=30)
    assert [r.value for r in client(platform).map_sync(range(200))] == [i * 2 for i in range(200)]
    assert platform.next_id == 200


def test_an_oversized_input_fails_alone():
    results = list(client(Platform(too_big=2)).map_sync(range(5)))
    assert [r.value for r in results] == [0, 2, None, 6, 8]
    assert results[2].invocation_id is None and results[2].error.status == 413


def test_a_rate_limited_send_is_retried_and_a_refused_one_raises():
    limited = httpx.Response(429, json={"code": "function_send_rate_limited"}, headers={"retry-after": "1"})
    assert len(list(client(Platform(refuse_sends=[limited])).map_sync(range(3)))) == 3
    gated = httpx.Response(402, json={"code": "plan_feature_gated"})
    with pytest.raises(FunctionCallError) as err:
        list(client(Platform(refuse_sends=[gated])).map_sync(range(3)))
    assert err.value.code == "plan_feature_gated"
    down = [httpx.Response(503, json={"code": "capacity"}) for _ in range(9)]
    with pytest.raises(FunctionCallError):
        list(client(Platform(refuse_sends=down)).map_sync(range(3)))


def test_a_sent_map_is_collected_later_from_its_ids():
    platform = Platform(too_big=1, fail={2})
    sent = client(platform).send_map_sync(range(1500))
    assert len(sent) == 1500 and sent.invocation_ids[1] is None
    saved = json.loads(json.dumps(sent.invocation_ids))
    for collected in (sent.results_sync(), client(platform).attach_map(saved).results_sync()):
        results = list(collected)
        assert [r.index for r in results] == list(range(1500))
        assert [r.index for r in results if not r.ok] == [1, 2]


def test_an_expired_result_is_an_error():
    platform = Platform()
    results = list(client(platform).attach_map(["gone"]).results_sync())
    assert results[0].error.code == "function_invocation_missing"


def test_an_empty_map_sends_nothing():
    platform = Platform()
    assert list(client(platform).map_sync([])) == []
    assert platform.requests == []


def test_results_reads_survive_a_dropped_connection():
    platform, dropped = Platform(), []

    def flaky(request):
        if request.url.path.endswith("/results") and not dropped:
            dropped.append(1)
            raise httpx.ReadError("reset")
        return platform(request)

    assert [r.value for r in client(flaky).map_sync([1, 2])] == [2, 4]


def plan_gate():
    return httpx.Response(402, json={"code": "plan_feature_gated"})


def test_send_map_that_stops_partway_reports_what_it_queued():
    platform = Platform(refuse_sends=[None, plan_gate()])
    with pytest.raises(FunctionMapSendError) as err:
        client(platform).send_map_sync(range(150))
    assert len(err.value.invocation_ids) == 100 and all(err.value.invocation_ids)
    assert err.value.__cause__.code == "plan_feature_gated"
    kept = list(client(platform).attach_map(err.value.invocation_ids).results_sync())
    assert [r.value for r in kept] == [i * 2 for i in range(100)]

    async def nothing_queued():
        await client(Platform(refuse_sends=[plan_gate()])).send_map(range(3))

    with pytest.raises(FunctionCallError):
        asyncio.run(nothing_queued())


def test_a_stopped_map_first_yields_what_it_has():
    platform = Platform(too_big=1)

    def gated(request):
        return plan_gate() if request.url.path.endswith("/results") else platform(request)

    seen = []
    with pytest.raises(FunctionMapSendError) as err:
        for result in client(gated).map_sync(range(2), ordered=False):
            seen.append(result)
    assert [r.index for r in seen] == [1] and err.value.__cause__.code == "plan_feature_gated"
    assert len(err.value.invocation_ids) == 2


def test_a_slow_iterable_does_not_hold_back_results(monkeypatch):
    monkeypatch.setattr(_function_map, "_BATCH_FILL_SECONDS", 0.02)
    pulled = []

    def slow():
        for i in range(30):
            time.sleep(0.01)
            pulled.append(i)
            yield i

    results = client(Platform()).map_sync(slow())
    assert next(results).value == 0
    assert len(pulled) < 30
    assert len(list(results)) == 29


def test_a_send_whose_answer_is_lost_is_repeated_without_queueing_it_twice():
    platform = Platform(drop_sends=2)
    assert [r.value for r in client(platform).map_sync(range(250))] == [i * 2 for i in range(250)]
    assert len(platform.values) == 250

    async def collect(platform):
        return [r.value async for r in client(platform).map(range(3))]

    platform = Platform(drop_sends=1, refuse_sends=[None, httpx.Response(502)])
    assert asyncio.run(collect(platform)) == [0, 2, 4]
    assert len(platform.values) == 3


def test_a_map_that_gives_up_names_the_inputs_it_queued():
    platform = Platform(refuse_sends=[None, *[httpx.Response(503) for _ in range(9)]])
    with pytest.raises(FunctionMapSendError) as err:
        list(client(platform).map_sync(range(1500)))
    assert err.value.__cause__.status == 503 and len(err.value.invocation_ids) == 100


def test_an_input_that_cannot_be_stored_fails_alone():
    assert [r.value for r in client(Platform(too_big=1, too_big_status=422)).map_sync(range(3))] == [0, None, 4]


def test_results_do_not_cut_a_rate_limit_short(monkeypatch):
    monkeypatch.setattr(_function_map, "_BACKOFF_SECONDS", 0.15)
    limited = httpx.Response(429, json={"code": "function_send_rate_limited"}, headers={"retry-after": "1"})
    platform, sends = Platform(refuse_sends=[None, limited]), []

    def timed(request):
        if "/function-maps/" in request.url.path:
            sends.append(time.monotonic())
        return platform(request)

    assert len(list(client(timed).map_sync(range(150)))) == 150
    assert len(sends) == 3 and sends[2] - sends[1] >= 0.14
