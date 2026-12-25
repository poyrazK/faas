"""A refused queue send must reach the caller as a Problem, not as None."""

import httpx
import pytest

from gregale import Client
from gregale.api.queues import queue_send, queue_send_batch, send_org_queue_message, send_org_queue_message_batch
from gregale.models.problem import Problem
from gregale.models.queue_send_batch_request import QueueSendBatchRequest
from gregale.models.queue_send_request import QueueSendRequest

SINGLE = QueueSendRequest.from_dict({"payload": {"n": 1}})
BATCH = QueueSendBatchRequest.from_dict({"messages": [{"payload": {"n": 1}}]})


@pytest.mark.parametrize("status", [400, 401, 402, 403, 404, 409, 413, 429])
@pytest.mark.parametrize(
    ("operation", "args", "body"),
    [
        (queue_send, ("worker",), SINGLE),
        (queue_send_batch, ("worker",), BATCH),
        (send_org_queue_message, ("acme", "worker"), SINGLE),
        (send_org_queue_message_batch, ("acme", "worker"), BATCH),
    ],
    ids=["send", "send-batch", "org-send", "org-send-batch"],
)
def test_refused_send_returns_the_problem(operation, args, body, status):
    def refuse(_: httpx.Request) -> httpx.Response:
        problem = {"type": "about:blank", "title": "Refused", "status": status, "code": "refused"}
        return httpx.Response(status, json=problem, headers={"Content-Type": "application/problem+json"})

    client = Client(base_url="https://api.example.test", httpx_args={"transport": httpx.MockTransport(refuse)})
    result = operation.sync(*args, client=client, body=body)
    assert isinstance(result, Problem)
    assert result.status == status
