"""Durable agent loop (ADR-20261211080000)."""

import json

import httpx
import pytest

from gregale.workflows import (
    Agent,
    ApprovalPolicy,
    NonRetryableError,
    RetryPolicy,
    Tool,
    anthropic,
    custom_model,
    openai,
    run_agent,
    run_workflow_locally,
    workflow,
)

SCHEMA = {"type": "object", "properties": {"id": {"type": "string"}}}


def scripted(*turns):
    """A model that answers turn n with turns[n-1] and records every request."""
    seen = []

    def call(request, ctx):
        seen.append(request)
        return turns[len(seen) - 1]

    return custom_model(call), seen


def tool_call(id_, name, input_=None):
    return {"id": id_, "name": name, "input": input_ or {}}


def flow(agent, **kwargs):
    @workflow("agent_flow")
    async def run(input_, wf):
        result = await run_agent(wf, agent, input_, **kwargs)
        return {
            "text": result.text,
            "stop": result.stop_reason,
            "turns": result.turns,
            "usage": [result.usage.input_tokens, result.usage.output_tokens],
            "messages": result.messages,
        }

    return run


def op_names(result):
    return [entry["name"] for entry in result.journal]


async def test_tools_run_in_parallel_and_results_return_in_model_order():
    calls = []

    def lookup(input_, ctx):
        calls.append(input_["id"])
        return {"order": input_["id"], "status": "shipped"}

    model, seen = scripted(
        {
            "text": "",
            "tool_calls": [tool_call("a", "lookup", {"id": "1"}), tool_call("b", "lookup", {"id": "2"})],
            "stop_reason": "tool_use",
            "usage": {"input_tokens": 10, "output_tokens": 3},
        },
        {"text": "Both shipped.", "stop_reason": "end_turn", "usage": {"input_tokens": 20, "output_tokens": 4}},
    )
    agent = Agent(
        name="support", model=model, system="be brief", tools=[Tool("lookup", "Looks up an order.", SCHEMA, lookup)]
    )
    result = await run_workflow_locally(flow(agent), "Where are orders 1 and 2?")

    assert result.status == "succeeded", result.error
    assert result.output["text"] == "Both shipped."
    assert result.output["stop"] == "end_turn"
    assert result.output["usage"] == [30, 7]
    assert op_names(result) == [
        "agent.support.turn.1",
        "agent.support.tool.1.0",
        "agent.support.tool.1.1",
        "agent.support.turn.2",
    ]
    assert sorted(calls) == ["1", "2"]
    # Turn 2 saw the tool results in the model's order, in the neutral format.
    tool_messages = [m for m in seen[1].messages if m.get("role") == "tool"]
    assert [m["tool_call_id"] for m in tool_messages] == ["a", "b"]
    assert json.loads(tool_messages[0]["content"]) == {"order": "1", "status": "shipped"}
    assert seen[0].system == "be brief"
    assert seen[0].tools == [{"name": "lookup", "description": "Looks up an order.", "input_schema": SCHEMA}]


async def test_both_tool_steps_start_in_the_same_invocation():
    model, _ = scripted(
        {"tool_calls": [tool_call("a", "t"), tool_call("b", "t")], "stop_reason": "tool_use"},
        {"text": "ok"},
    )
    agent = Agent(name="p", model=model, tools=[Tool("t", "", SCHEMA, lambda i, c: "x")])
    result = await run_workflow_locally(flow(agent), "go")
    # turn 1, both tools together, turn 2, then the replay that returns:
    # four invocations (one at a time would take five).
    assert result.status == "succeeded"
    assert result.invocations == 4


async def test_approved_tool_runs_after_notify_and_event():
    notified, ran = [], []
    model, _ = scripted(
        {
            "tool_calls": [tool_call("r", "refund", {"id": "9"}), tool_call("l", "lookup", {"id": "9"})],
            "stop_reason": "tool_use",
        },
        {"text": "Refunded."},
    )
    agent = Agent(
        name="support",
        model=model,
        tools=[
            Tool(
                "refund",
                "Refunds an order.",
                SCHEMA,
                lambda i, c: ran.append(i["id"]) or "refunded",
                requires_approval=True,
            ),
            Tool("lookup", "Looks up an order.", SCHEMA, lambda i, c: "found"),
        ],
        approval=ApprovalPolicy(
            timeout="2h", notify=lambda req, ctx: notified.append((req.event, req.tool, req.input, req.run_id))
        ),
    )
    result = await run_workflow_locally(
        flow(agent), "refund 9", events={"agent.support.approval.1.0": [{"approved": True}]}
    )

    assert result.status == "succeeded", result.error
    assert ran == ["9"]
    assert notified == [("agent.support.approval.1.0", "refund", {"id": "9"}, "local-run")]
    names = op_names(result)
    assert names == [
        "agent.support.turn.1",
        "agent.support.notify.1.0",
        "agent.support.tool.1.1",
        "agent.support.approval.1.0",
        "agent.support.tool.1.0",
        "agent.support.turn.2",
    ]
    wait = next(e for e in result.journal if e["name"] == "agent.support.approval.1.0")
    assert wait["kind"] == "event"


@pytest.mark.parametrize(
    ("events", "why"),
    [
        ({}, "timed out"),
        ({"agent.support.approval.1.0": [{"approved": False, "reason": "too large"}]}, "too large"),
        ({"agent.support.approval.1.0": [{"approved": "yes"}]}, "denied"),
    ],
)
async def test_unapproved_tool_does_not_run_and_the_model_is_told(events, why):
    ran = []
    model, seen = scripted({"tool_calls": [tool_call("r", "refund")], "stop_reason": "tool_use"}, {"text": "Sorry."})
    agent = Agent(
        name="support",
        model=model,
        tools=[Tool("refund", "", SCHEMA, lambda i, c: ran.append(1), requires_approval=True)],
    )
    result = await run_workflow_locally(flow(agent), "refund", events=events)

    assert result.status == "succeeded", result.error
    assert ran == []
    tool_message = [m for m in seen[1].messages if m.get("role") == "tool"][0]
    assert tool_message["is_error"] is True
    assert "not approved" in tool_message["content"] and why in tool_message["content"]


async def test_large_tool_results_are_truncated_before_they_are_recorded():
    model, seen = scripted({"tool_calls": [tool_call("a", "dump")], "stop_reason": "tool_use"}, {"text": "ok"})
    agent = Agent(
        name="p", model=model, tools=[Tool("dump", "", SCHEMA, lambda i, c: "é" * 100_000, max_result_bytes=1024)]
    )
    result = await run_workflow_locally(flow(agent), "go")

    recorded = next(e for e in result.journal if e["name"] == "agent.p.tool.1.0")["output"]["content"]
    assert len(recorded.encode("utf-8")) <= 1024
    assert "[truncated: kept" in recorded and "of 200000 bytes]" in recorded


async def test_failed_tool_becomes_an_error_result_and_the_run_goes_on():
    def boom(input_, ctx):
        raise NonRetryableError("warehouse offline")

    model, seen = scripted(
        {"tool_calls": [tool_call("a", "stock"), tool_call("b", "nope")], "stop_reason": "tool_use"},
        {"text": "Try later."},
    )
    agent = Agent(name="p", model=model, tools=[Tool("stock", "", SCHEMA, boom)])
    result = await run_workflow_locally(flow(agent), "go")

    assert result.status == "succeeded", result.error
    results = [m for m in seen[1].messages if m.get("role") == "tool"]
    assert results[0]["is_error"] and "warehouse offline" in results[0]["content"]
    assert results[1]["is_error"] and 'unknown tool "nope"' in results[1]["content"]


async def test_retryable_tool_failures_use_the_tool_retry_policy():
    attempts = []

    def flaky(input_, ctx):
        attempts.append(ctx.attempt)
        if ctx.attempt < 2:
            raise RuntimeError("blip")
        return "ok"

    model, _ = scripted({"tool_calls": [tool_call("a", "flaky")], "stop_reason": "tool_use"}, {"text": "done"})
    agent = Agent(name="p", model=model, tools=[Tool("flaky", "", SCHEMA, flaky, retry=RetryPolicy(max_attempts=2))])
    result = await run_workflow_locally(flow(agent), "go")
    assert result.status == "succeeded" and attempts == [1, 2]


async def test_max_turns_stops_the_loop():
    model, _ = scripted(
        *[{"tool_calls": [tool_call(str(n), "t")], "stop_reason": "tool_use", "text": f"step {n}"} for n in range(3)]
    )
    agent = Agent(name="p", model=model, tools=[Tool("t", "", SCHEMA, lambda i, c: "x")], max_turns=3)
    result = await run_workflow_locally(flow(agent), "go")
    assert result.output["stop"] == "max_turns"
    assert result.output["turns"] == 3
    assert result.output["text"] == "step 2"


async def test_journal_budget_stops_before_the_limit():
    model, _ = scripted(*[{"tool_calls": [tool_call(str(n), "t")], "stop_reason": "tool_use"} for n in range(10)])
    agent = Agent(
        name="p", model=model, tools=[Tool("t", "", SCHEMA, lambda i, c: "y" * 2000)], journal_budget_bytes=5000
    )
    result = await run_workflow_locally(flow(agent), "go")
    assert result.output["stop"] == "journal_limit"
    assert 1 <= result.output["turns"] < 10


async def test_run_name_override_and_message_list_input():
    model, seen = scripted({"text": "hi"})
    agent = Agent(name="p", model=model)
    result = await run_workflow_locally(flow(agent, name="second"), [{"role": "user", "content": "hello"}])
    assert op_names(result) == ["agent.second.turn.1"]
    assert seen[0].messages == [{"role": "user", "content": "hello"}]


def test_names_are_validated():
    model, _ = scripted()
    with pytest.raises(ValueError):
        Agent(name="bad name", model=model)
    with pytest.raises(ValueError):
        Tool("bad.name", "", SCHEMA, lambda i, c: None)
    with pytest.raises(ValueError):
        Agent(name="p", model=model, tools=[Tool("t", "", SCHEMA, print), Tool("t", "", SCHEMA, print)])


# ---------------------------------------------------------------- adapters


def mock_client(handler):
    return httpx.AsyncClient(transport=httpx.MockTransport(handler))


async def test_anthropic_adapter_uses_gateway_env_and_maps_tool_use(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_BASE_URL", "https://gw.example/i/int_1/anthropic/")
    monkeypatch.setenv("ANTHROPIC_API_KEY", "placeholder")
    captured = {}

    def handler(request):
        captured["url"] = str(request.url)
        captured["headers"] = request.headers
        captured["body"] = json.loads(request.content)
        if len(captured.setdefault("calls", [])) == 0:
            captured["calls"].append(1)
            return httpx.Response(
                200,
                json={
                    "content": [
                        {"type": "text", "text": "Checking."},
                        {"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {"id": "7"}},
                    ],
                    "stop_reason": "tool_use",
                    "usage": {"input_tokens": 12, "output_tokens": 5},
                },
            )
        return httpx.Response(
            200,
            json={
                "content": [{"type": "text", "text": "Shipped."}],
                "stop_reason": "end_turn",
                "usage": {"input_tokens": 30, "output_tokens": 2},
            },
        )

    agent = Agent(
        name="a",
        model=anthropic("claude-sonnet-5-5", max_tokens=512, http_client=mock_client(handler)),
        system="sys",
        tools=[Tool("lookup", "Looks up.", SCHEMA, lambda i, c: "shipped")],
    )
    result = await run_workflow_locally(flow(agent), "where is 7?")

    assert result.status == "succeeded", result.error
    assert result.output["text"] == "Shipped."
    assert captured["url"] == "https://gw.example/i/int_1/anthropic/v1/messages"
    assert captured["headers"]["x-api-key"] == "placeholder"
    assert captured["headers"]["anthropic-version"] == "2023-06-01"
    body = captured["body"]
    assert body["model"] == "claude-sonnet-5-5" and body["max_tokens"] == 512 and body["system"] == "sys"
    assert body["tools"][0]["input_schema"] == SCHEMA
    assert body["messages"][-1] == {
        "role": "user",
        "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "shipped"}],
    }
    assert body["messages"][1]["role"] == "assistant" and body["messages"][1]["content"][1]["type"] == "tool_use"


@pytest.mark.parametrize(("status", "kind"), [(401, NonRetryableError), (400, NonRetryableError), (529, RuntimeError)])
async def test_anthropic_errors_classify_retryable(monkeypatch, status, kind):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "k")
    adapter = anthropic("m", http_client=mock_client(lambda r: httpx.Response(status, text="nope")))
    from gregale.workflows import ModelRequest, StepContext

    with pytest.raises(kind):
        await adapter.call(ModelRequest(None, [{"role": "user", "content": "x"}], []), StepContext(1, "k"))


async def test_missing_key_is_not_retried(monkeypatch):
    monkeypatch.delenv("ANTHROPIC_API_KEY", raising=False)
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    from gregale.workflows import ModelRequest, StepContext

    for adapter in (anthropic("m"), openai("m")):
        with pytest.raises(NonRetryableError, match="gregale add ai"):
            await adapter.call(ModelRequest(None, [], []), StepContext(1, "k"))


async def test_openai_adapter_maps_tool_calls_and_bad_arguments(monkeypatch):
    monkeypatch.setenv("OPENAI_BASE_URL", "https://gw.example/v1")
    monkeypatch.setenv("OPENAI_API_KEY", "placeholder")
    bodies = []

    def handler(request):
        bodies.append(json.loads(request.content))
        assert str(request.url) == "https://gw.example/v1/chat/completions"
        assert request.headers["authorization"] == "Bearer placeholder"
        if len(bodies) == 1:
            return httpx.Response(
                200,
                json={
                    "choices": [
                        {
                            "finish_reason": "tool_calls",
                            "message": {
                                "role": "assistant",
                                "content": None,
                                "tool_calls": [
                                    {
                                        "id": "call_1",
                                        "type": "function",
                                        "function": {"name": "lookup", "arguments": '{"id": "3"}'},
                                    },
                                    {
                                        "id": "call_2",
                                        "type": "function",
                                        "function": {"name": "lookup", "arguments": "{not json"},
                                    },
                                ],
                            },
                        }
                    ],
                    "usage": {"prompt_tokens": 9, "completion_tokens": 4},
                },
            )
        return httpx.Response(
            200,
            json={
                "choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": "Done."}}],
                "usage": {"prompt_tokens": 20, "completion_tokens": 1},
            },
        )

    agent = Agent(
        name="o",
        model=openai("gpt-5", max_tokens=300, http_client=mock_client(handler)),
        system="sys",
        tools=[Tool("lookup", "Looks up.", SCHEMA, lambda i, c: f"order {i['id']}")],
    )
    result = await run_workflow_locally(flow(agent), "go")

    assert result.status == "succeeded", result.error
    assert result.output["text"] == "Done."
    assert result.output["usage"] == [29, 5]
    first, second = bodies
    assert first["messages"][0] == {"role": "system", "content": "sys"}
    assert first["max_completion_tokens"] == 300
    assert first["tools"][0] == {
        "type": "function",
        "function": {"name": "lookup", "description": "Looks up.", "parameters": SCHEMA},
    }
    tool_messages = [m for m in second["messages"] if m["role"] == "tool"]
    assert tool_messages[0] == {"role": "tool", "tool_call_id": "call_1", "content": "order 3"}
    assert tool_messages[1]["tool_call_id"] == "call_2" and "invalid tool arguments" in tool_messages[1]["content"]
    assert second["messages"][2]["tool_calls"][0]["id"] == "call_1"


def tool_messages(request):
    return [m for m in request.messages if m.get("role") == "tool"]


async def test_a_turn_runs_only_the_calls_that_fit_the_operation_budget_then_stops():
    ran = []
    model, seen = scripted(
        {"tool_calls": [tool_call(str(n), "t") for n in range(8)], "stop_reason": "tool_use"}, {"text": "never"}
    )
    agent = Agent(
        name="p", model=model, operation_budget=6, tools=[Tool("t", "", SCHEMA, lambda i, c: ran.append(1) or "ok")]
    )
    result = await run_workflow_locally(flow(agent), "go")

    assert result.status == "succeeded", result.error
    assert len(ran) == 5  # 6 operations: the model step and five calls
    assert result.output["stop"] == "journal_limit"
    assert len(seen) == 1
    assert len(result.journal) == 6


async def test_a_turn_runs_only_the_calls_whose_results_fit_the_journal_budget():
    model, _ = scripted({"tool_calls": [tool_call(str(n), "t") for n in range(4)], "stop_reason": "tool_use"})
    agent = Agent(
        name="p",
        model=model,
        journal_budget_bytes=2500,
        tools=[Tool("t", "", SCHEMA, lambda i, c: "ok", max_result_bytes=1000)],
    )
    result = await run_workflow_locally(flow(agent), "go")

    assert op_names(result) == ["agent.p.turn.1", "agent.p.tool.1.0", "agent.p.tool.1.1"]
    assert result.output["stop"] == "journal_limit"


async def test_a_notify_that_keeps_failing_denies_its_call_and_the_run_goes_on():
    ran = []

    def notify(request, ctx):
        raise NonRetryableError("slack is down")

    model, seen = scripted(
        {"tool_calls": [tool_call("r", "refund"), tool_call("l", "lookup")], "stop_reason": "tool_use"},
        {"text": "Could not ask."},
    )
    agent = Agent(
        name="support",
        model=model,
        tools=[
            Tool("refund", "", SCHEMA, lambda i, c: ran.append(1), requires_approval=True),
            Tool("lookup", "", SCHEMA, lambda i, c: "found"),
        ],
        approval=ApprovalPolicy(notify=notify),
    )
    result = await run_workflow_locally(flow(agent), "refund")

    assert result.status == "succeeded", result.error
    assert ran == []
    denied, found = tool_messages(seen[1])
    assert denied["is_error"] is True and "could not be sent" in denied["content"]
    assert "slack is down" in denied["content"]
    assert found["content"] == "found"
    assert "agent.support.approval.1.0" not in op_names(result)


@pytest.mark.parametrize("named, status", [(False, "failed"), (True, "succeeded")])
async def test_the_same_agent_cannot_run_twice_without_distinct_names(named, status):
    model, _ = scripted({"text": "a"}, {"text": "b"})
    agent = Agent(name="support", model=model)

    @workflow("twice")
    async def twice(input_, wf):
        await run_agent(wf, agent, "one", name="first" if named else None)
        return (await run_agent(wf, agent, "two", name="second" if named else None)).text

    result = await run_workflow_locally(twice, {})
    assert result.status == status
    if not named:
        assert "already ran in this workflow" in (result.error or "")


async def test_a_model_call_that_outlives_its_timeout_fails_with_a_clear_message():
    def handler(request):
        raise httpx.ReadTimeout("slow", request=request)

    client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    adapter = anthropic("m", api_key="k", timeout=20, http_client=client)
    from gregale.workflows import ModelRequest, StepContext

    with pytest.raises(RuntimeError, match=r"within 20 s.*code\.timeout") as caught:
        await adapter.call(
            ModelRequest(system=None, messages=[], tools=[]), StepContext(attempt=1, idempotency_key="k")
        )
    assert not isinstance(caught.value, NonRetryableError)


def test_the_agent_module_imports_first():
    import subprocess
    import sys

    code = "import gregale.workflow_agents; from gregale.workflows import run_agent; print(run_agent.__name__)"
    out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, check=False)
    assert out.stdout.strip() == "run_agent", out.stderr
