"""A refused queue call must reach the caller as a Problem, not as None."""

import importlib
import inspect
import pkgutil

import httpx
import pytest

from gregale import Client
from gregale.api import queues
from gregale.api.queues import lease_queue_messages, queue_receive
from gregale.models.problem import Problem
from gregale.models.queue_lease_request import QueueLeaseRequest


class _Body:
    def to_dict(self):
        return {}


def _operations():
    for info in pkgutil.iter_modules(queues.__path__):
        module = importlib.import_module(f"{queues.__name__}.{info.name}")
        source = inspect.getsource(module._get_kwargs)
        if "/queues/" in source or "/queue-bindings" in source or "/queue-workload" in source:
            yield pytest.param(module, id=info.name)


def _client(status, payload):
    def answer(_: httpx.Request) -> httpx.Response:
        return httpx.Response(status, json=payload)

    return Client(base_url="https://api.example.test", httpx_args={"transport": httpx.MockTransport(answer)})


def _arguments(module):
    parameters = inspect.signature(module.sync).parameters.values()
    args = ["x" for p in parameters if p.kind is p.POSITIONAL_OR_KEYWORD]
    kwargs = {"body": _Body()} if any(p.name == "body" and p.default is p.empty for p in parameters) else {}
    return args, kwargs


@pytest.mark.parametrize("module", list(_operations()))
def test_refusals_return_the_problem(module):
    args, kwargs = _arguments(module)
    writes = '"method": "get"' not in inspect.getsource(module._get_kwargs)
    for status in [400, 401, 403, 404, 429, 503] + ([409] if writes else []):
        problem = {"type": "about:blank", "title": "Refused", "status": status, "code": "refused"}
        result = module.sync(*args, client=_client(status, problem), **kwargs)
        assert isinstance(result, Problem), f"{status} gave {result!r}"
        assert result.status == status


def test_every_queue_operation_is_checked():
    assert len(list(_operations())) >= 30


@pytest.mark.parametrize("payload", ["hello", 7, True, None, [1, "two"], {"n": 1}])
def test_any_json_payload_can_be_received(payload):
    message = {
        "id": "m",
        "receipt": "r",
        "payload": payload,
        "attempt": 1,
        "enqueued_at": "2026-12-25T00:00:00Z",
        "lease_expires_at": "2026-12-25T00:00:30Z",
    }
    leased = lease_queue_messages.sync(
        "worker", "jobs", client=_client(200, {"messages": [message]}), body=QueueLeaseRequest(max_messages=1)
    )
    assert leased.messages[0].payload == payload
    received = queue_receive.sync("worker", client=_client(200, {"id": "m", "payload": payload, "result": payload}))
    assert received.payload == payload
    assert received.result == payload
