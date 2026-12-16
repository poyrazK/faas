"""The workflow agent desktop tool (ADR-20261215080439, slice 2)."""

import json

import httpx
import pytest

from gregale.workflows import NonRetryableError, StepContext, desktop_tool

CTX = StepContext(attempt=1, idempotency_key="workflow/run-1/tool-use_desktop-1")
BASE = {"integration_id": "int_1", "model": "claude-sonnet-5-5", "api_key": "gk_test", "api_url": "https://api.test"}


def fake_api(*responses):
    seen = []
    queue = list(responses)

    def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        status, body = queue.pop(0)
        return httpx.Response(status, json=body)

    return httpx.AsyncClient(transport=httpx.MockTransport(handler)), seen


async def test_starts_a_run_keyed_to_the_step_and_waits_for_its_answer():
    client, seen = fake_api(
        (202, {"id": "run_1", "state": "queued"}),
        (200, {"id": "run_1", "state": "running"}),
        (200, {"id": "run_1", "state": "succeeded", "answer": "The invoice total is $42."}),
    )
    tool = desktop_tool("sbx_1", max_steps=12, http_client=client, **BASE)
    assert tool.name == "use_desktop"
    assert await tool.run({"goal": "Read the invoice total"}, CTX) == "The invoice total is $42."
    assert seen[0].method == "POST"
    assert str(seen[0].url) == "https://api.test/v1/sandboxes/sbx_1/runs"
    assert seen[0].headers["Idempotency-Key"] == CTX.idempotency_key
    assert seen[0].headers["Authorization"] == "Bearer gk_test"
    assert json.loads(seen[0].content) == {
        "goal": "Read the invoice total", "integration_id": "int_1", "model": "claude-sonnet-5-5", "max_steps": 12,
    }
    assert str(seen[1].url) == "https://api.test/v1/sandboxes/sbx_1/runs/run_1?wait=25&state=queued"
    assert str(seen[2].url) == "https://api.test/v1/sandboxes/sbx_1/runs/run_1?wait=25&state=running"


async def test_answers_json_text_when_a_schema_is_set():
    schema = {"type": "object", "properties": {"total": {"type": "number"}}}
    client, seen = fake_api((200, {"id": "run_2", "state": "succeeded", "data": {"total": 42}, "existing": True}))
    tool = desktop_tool("sbx_1", schema=schema, name="read_invoice", http_client=client, **BASE)
    assert tool.name == "read_invoice"
    assert await tool.run({"goal": "Read the total"}, CTX) == '{"total":42}'
    assert json.loads(seen[0].content)["schema"] == schema


@pytest.mark.parametrize(
    "response, non_retryable, match",
    [
        ((200, {"id": "r", "state": "failed", "error": {"code": "sandbox_desktop_run_help_expired", "detail": "Nobody came."}}), True, "help_expired"),
        ((200, {"id": "r", "state": "cancelled"}), True, "cancelled"),
        ((409, {"code": "sandbox_desktop_run_busy"}), True, "409"),
        ((503, {}), False, "503"),
    ],
)
async def test_failures(response, non_retryable, match):
    client, _ = fake_api(response)
    tool = desktop_tool("sbx_1", http_client=client, **BASE)
    with pytest.raises(Exception, match=match) as caught:
        await tool.run({"goal": "Sign in"}, CTX)
    assert isinstance(caught.value, NonRetryableError) is non_retryable


async def test_refuses_an_empty_goal_and_missing_options():
    client, _ = fake_api()
    with pytest.raises(NonRetryableError):
        await desktop_tool("sbx_1", http_client=client, **BASE).run({"goal": " "}, CTX)
    with pytest.raises(ValueError, match="model"):
        desktop_tool("sbx_1", **{**BASE, "model": ""})
