"""Durable agent loop for code-first workflows (ADR-20261211080000).

``run_agent`` runs an AI agent inside a workflow: each model call and each
tool call is a durable step, so the loop survives crashes, deploys and
scale-to-zero, and a tool marked ``requires_approval`` waits for a person.

    from gregale.workflows import Agent, Tool, anthropic, run_agent, workflow

    async def lookup_order(input, ctx):
        return await orders.get(input["id"])

    support = Agent(
        name="support",
        model=anthropic("claude-sonnet-5-5", max_tokens=2048),
        system="You answer questions about orders.",
        tools=[Tool("lookup_order", "Looks up an order by ID.",
                    {"type": "object", "properties": {"id": {"type": "string"}}, "required": ["id"]},
                    lookup_order)],
    )

    @workflow("support")
    async def support_flow(input, wf):
        result = await run_agent(wf, support, input["question"])
        return {"answer": result.text}

Import these names from ``gregale.workflows``.
"""

from __future__ import annotations

import asyncio
import inspect
import json
import os
import re
import weakref
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any

import httpx

from .workflows import (
    Duration,
    NonRetryableError,
    RetryPolicy,
    StepContext,
    WorkflowContext,
    WorkflowStepError,
)

__all__ = [
    "Agent",
    "AgentResult",
    "AgentUsage",
    "ApprovalPolicy",
    "ApprovalRequest",
    "ModelAdapter",
    "ModelRequest",
    "Tool",
    "ToolCall",
    "ToolResult",
    "anthropic",
    "custom_model",
    "openai",
    "run_agent",
]

_AGENT_NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$")
_TOOL_NAME = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_NON_RETRYABLE_STATUS = frozenset({400, 401, 403, 404, 422})

DEFAULT_MAX_TURNS = 20
DEFAULT_MAX_RESULT_BYTES = 16 * 1024
DEFAULT_JOURNAL_BUDGET_BYTES = 1 << 20
DEFAULT_OPERATION_BUDGET = 900
DEFAULT_APPROVAL_TIMEOUT: Duration = "1d"
# A model call must answer inside one call of the entry handler (code.timeout, 30 s by default).
DEFAULT_MODEL_TIMEOUT = 25.0
_REFUSED_NEAR_LIMIT = "not run: this agent run is near its workflow journal limit; the tool did not run"

# The agent run names each workflow invocation has used (see run_agent).
_RUN_NAMES: weakref.WeakKeyDictionary[WorkflowContext, set[str]] = weakref.WeakKeyDictionary()


# ---------------------------------------------------------------- data shapes


@dataclass(frozen=True)
class ToolCall:
    id: str
    name: str
    input: Any


@dataclass(frozen=True)
class ToolResult:
    id: str
    name: str
    content: str
    is_error: bool = False


@dataclass(frozen=True)
class ModelRequest:
    system: str | None
    messages: list[Any]
    tools: list[dict[str, Any]]
    """``[{"name", "description", "input_schema"}]``."""


@dataclass
class AgentUsage:
    input_tokens: int = 0
    output_tokens: int = 0


@dataclass
class AgentResult:
    text: str
    stop_reason: str
    """The model's stop reason, ``max_turns`` or ``journal_limit``."""
    turns: int
    usage: AgentUsage
    messages: list[Any]


@dataclass(frozen=True)
class ApprovalRequest:
    run_id: str
    event: str
    """Send ``{"approved": true}`` as this event to approve the call."""
    tool: str
    input: Any
    turn: int


@dataclass(frozen=True)
class ApprovalPolicy:
    timeout: Duration = DEFAULT_APPROVAL_TIMEOUT
    """A call not approved within this time is denied."""
    notify: Callable[[ApprovalRequest, StepContext], Any] | None = None
    """Runs as a durable step before the wait, e.g. to post the request to Slack."""


ToolFn = Callable[[Any, StepContext], Any]


@dataclass(frozen=True)
class Tool:
    name: str
    description: str
    input_schema: Mapping[str, Any]
    run: ToolFn
    requires_approval: bool = False
    max_result_bytes: int = DEFAULT_MAX_RESULT_BYTES
    retry: RetryPolicy | None = None

    def __post_init__(self) -> None:
        if not _TOOL_NAME.match(self.name):
            raise ValueError(f'invalid tool name "{self.name}": use 1-64 of A-Z a-z 0-9 _ -')
        if self.max_result_bytes < 256:
            raise ValueError("max_result_bytes must be at least 256")

    def spec(self) -> dict[str, Any]:
        return {"name": self.name, "description": self.description, "input_schema": dict(self.input_schema)}


class ModelAdapter:
    """Calls a model and translates between its message format and the loop."""

    name = "custom"

    async def call(self, request: ModelRequest, ctx: StepContext) -> dict[str, Any]:
        """Returns ``{"message", "text", "tool_calls": [{"id","name","input"}], "stop_reason", "usage"}``."""
        raise NotImplementedError

    def user_message(self, content: Any) -> Any:
        return {"role": "user", "content": content}

    def tool_results_messages(self, results: Sequence[ToolResult]) -> list[Any]:
        return [
            {"role": "tool", "tool_call_id": r.id, "name": r.name, "content": r.content, "is_error": r.is_error}
            for r in results
        ]


@dataclass(frozen=True)
class Agent:
    name: str
    model: ModelAdapter
    system: str | None = None
    tools: Sequence[Tool] = ()
    max_turns: int = DEFAULT_MAX_TURNS
    approval: ApprovalPolicy = field(default_factory=ApprovalPolicy)
    journal_budget_bytes: int = DEFAULT_JOURNAL_BUDGET_BYTES
    operation_budget: int = DEFAULT_OPERATION_BUDGET
    model_retry: RetryPolicy | None = None

    def __post_init__(self) -> None:
        if not _AGENT_NAME.match(self.name):
            raise ValueError(
                f'invalid agent name "{self.name}": use 1-40 of A-Z a-z 0-9 _ - starting with a letter or digit'
            )
        if not 1 <= self.max_turns <= 200:
            raise ValueError("max_turns must be between 1 and 200")
        names = [t.name for t in self.tools]
        if len(names) != len(set(names)):
            raise ValueError("tool names must be unique")


# ---------------------------------------------------------------- the loop


async def run_agent(
    wf: WorkflowContext,
    agent: Agent,
    input: Any,  # noqa: A002 - the agent's input
    *,
    name: str | None = None,
) -> AgentResult:
    """Runs ``agent`` on ``input`` (a string or a list of the model's messages).

    ``name`` overrides the agent name in operation and event names. A
    workflow that runs the same agent more than once must give each run its
    own name, so an approval sent to one run can never approve a call of
    another.
    """
    prefix = f"agent.{name or agent.name}"
    if name is not None and not _AGENT_NAME.match(name):
        raise ValueError(f'invalid agent run name "{name}"')
    used = _RUN_NAMES.setdefault(wf, set())
    if prefix in used:
        raise ValueError(
            f'agent "{name or agent.name}" already ran in this workflow; pass a distinct name= to run_agent '
            "for each run, so approval events cannot cross between runs"
        )
    used.add(prefix)
    adapter = agent.model
    tools = {t.name: t for t in agent.tools}
    specs = [t.spec() for t in agent.tools]
    messages: list[Any] = list(input) if isinstance(input, list) else [adapter.user_message(input)]
    usage = AgentUsage()
    operations = 0
    turn = 0
    while turn < agent.max_turns:
        turn += 1
        if _over_budget(agent, messages, operations):
            return AgentResult(_last_text(messages, adapter), "journal_limit", turn - 1, usage, messages)
        request = ModelRequest(system=agent.system, messages=list(messages), tools=specs)
        outcome = await wf.step(f"{prefix}.turn.{turn}", _model_step(adapter, request), retry=agent.model_retry)
        operations += 1
        outcome = outcome or {}
        messages.append(outcome.get("message"))
        recorded = outcome.get("usage") or {}
        usage.input_tokens += int(recorded.get("input_tokens") or 0)
        usage.output_tokens += int(recorded.get("output_tokens") or 0)
        calls = [
            ToolCall(str(c.get("id")), str(c.get("name")), c.get("input")) for c in outcome.get("tool_calls") or []
        ]
        if not calls:
            return AgentResult(
                str(outcome.get("text") or ""), str(outcome.get("stop_reason") or "end_turn"), turn, usage, messages
            )
        ops_left = agent.operation_budget - operations
        bytes_left = agent.journal_budget_bytes - _size(messages)
        results, ops, full = await _run_tool_calls(wf, agent, prefix, tools, turn, calls, ops_left, bytes_left)
        operations += ops
        messages.extend(adapter.tool_results_messages(results))
        if full:
            return AgentResult(_last_text(messages, adapter), "journal_limit", turn, usage, messages)
    return AgentResult(_last_text(messages, adapter), "max_turns", turn, usage, messages)


def _model_step(adapter: ModelAdapter, request: ModelRequest) -> Callable[[StepContext], Awaitable[dict[str, Any]]]:
    async def call(ctx: StepContext) -> dict[str, Any]:
        outcome = await adapter.call(request, ctx)
        return {
            "message": outcome.get("message"),
            "text": outcome.get("text") or "",
            "tool_calls": [
                {"id": str(c["id"]), "name": str(c["name"]), "input": c.get("input")}
                for c in outcome.get("tool_calls") or []
            ],
            "stop_reason": outcome.get("stop_reason") or "end_turn",
            "usage": outcome.get("usage") or {},
        }

    return call


async def _run_tool_calls(
    wf: WorkflowContext,
    agent: Agent,
    prefix: str,
    tools: Mapping[str, Tool],
    turn: int,
    calls: Sequence[ToolCall],
    ops_left: int,
    bytes_left: int,
) -> tuple[list[ToolResult], int, bool]:
    """Runs one turn's tool calls in phases, each claiming one operation per call.

    A branch that chained operations (notify, then wait, then run) would claim
    its second operation at once on replay, when the first is recorded, but
    only on a later call the first time: the claim order, and so the journal,
    would differ between calls. Phases keep it fixed: (1) tools that need no
    approval and the notify steps of those that do, (2) the approval waits,
    (3) the approved tools.

    A turn may ask for any number of calls, so they are admitted in order
    while their operations and their largest results fit what is left of the
    agent's budgets; the rest get an error result and do not run, and the loop
    then stops with ``journal_limit``. Admission depends only on the journal,
    so every replay admits the same calls.
    """
    results: list[ToolResult | None] = [None] * len(calls)
    plain: list[int] = []
    gated: list[int] = []
    notify = agent.approval.notify
    full = False
    for index, call in enumerate(calls):
        tool = tools.get(call.name)
        if tool is None:
            results[index] = ToolResult(call.id, call.name, f'unknown tool "{call.name}"', True)
            continue
        if isinstance(call.input, Mapping) and "__invalid_arguments__" in call.input:
            reason = call.input["__invalid_arguments__"]
            results[index] = ToolResult(call.id, call.name, f"invalid tool arguments: {reason}", True)
            continue
        cost = (3 if notify is not None else 2) if tool.requires_approval else 1
        full = full or cost > ops_left or tool.max_result_bytes > bytes_left
        if full:
            results[index] = ToolResult(call.id, call.name, _REFUSED_NEAR_LIMIT, True)
            continue
        ops_left -= cost
        bytes_left -= tool.max_result_bytes
        (gated if tool.requires_approval else plain).append(index)

    def event(index: int) -> str:
        return f"{prefix}.approval.{turn}.{index}"

    phase1: list[Awaitable[Any]] = []
    for index in sorted(plain + (gated if notify is not None else [])):
        call = calls[index]
        if index in plain:
            phase1.append(_tool_step(wf, prefix, tools[call.name], turn, index, call))
        else:
            request = ApprovalRequest(run_id=wf.run_id, event=event(index), tool=call.name, input=call.input, turn=turn)
            phase1.append(_send_notify(wf, f"{prefix}.notify.{turn}.{index}", _notify_step(notify, request)))
    outcomes = await asyncio.gather(*phase1)
    unsent: set[int] = set()
    for index, outcome in zip(sorted(plain + (gated if notify is not None else [])), outcomes, strict=True):
        if index in plain:
            results[index] = outcome
        elif isinstance(outcome, str):
            unsent.add(index)
            call = calls[index]
            results[index] = ToolResult(call.id, call.name, f"not approved: {outcome}; the tool did not run", True)
    ops = len(phase1)

    waiting = [index for index in gated if index not in unsent]
    decisions = await asyncio.gather(
        *(wf.wait_for_event(event(index), timeout=agent.approval.timeout) for index in waiting)
    )
    ops += len(waiting)
    approved: list[int] = []
    for index, decision in zip(waiting, decisions, strict=True):
        call = calls[index]
        if isinstance(decision, Mapping) and decision.get("approved") is True:
            approved.append(index)
            continue
        reason = decision.get("reason") if isinstance(decision, Mapping) else None
        why = "timed out" if decision is None else (str(reason) if reason else "denied")
        results[index] = ToolResult(call.id, call.name, f"not approved by a person ({why}); the tool did not run", True)

    ran = await asyncio.gather(*(_tool_step(wf, prefix, tools[calls[i].name], turn, i, calls[i]) for i in approved))
    ops += len(approved)
    for index, result in zip(approved, ran, strict=True):
        results[index] = result
    return [r for r in results if r is not None], ops, full


async def _send_notify(wf: WorkflowContext, name: str, run: Callable[[StepContext], Awaitable[Any]]) -> str | None:
    """Runs a notify step; a notify that keeps failing denies its call, since nobody was asked."""
    try:
        await wf.step(name, run)
    except WorkflowStepError as error:
        return f"the approval request could not be sent (notify failed after {error.attempts} attempt(s): {error})"
    return None


def _notify_step(
    notify: Callable[[ApprovalRequest, StepContext], Any] | None, request: ApprovalRequest
) -> Callable[[StepContext], Awaitable[Any]]:
    async def run(ctx: StepContext) -> None:
        if notify is not None:
            await _maybe_await(notify(request, ctx))

    return run


async def _tool_step(wf: WorkflowContext, prefix: str, tool: Tool, turn: int, index: int, call: ToolCall) -> ToolResult:
    async def run(ctx: StepContext) -> dict[str, Any]:
        value = await _maybe_await(tool.run(call.input, ctx))
        return {"content": _truncate(_as_text(value), tool.max_result_bytes)}

    try:
        output = await wf.step(f"{prefix}.tool.{turn}.{index}", run, retry=tool.retry)
    except WorkflowStepError as error:
        return ToolResult(call.id, call.name, f"tool failed after {error.attempts} attempt(s): {error}", True)
    return ToolResult(call.id, call.name, str((output or {}).get("content") or ""))


def _over_budget(agent: Agent, messages: Sequence[Any], operations: int) -> bool:
    # A turn needs its model step and room for at least one tool call (at most
    # three operations); _run_tool_calls admits only the calls that still fit.
    if operations + 1 + 3 > agent.operation_budget:
        return True
    return _size(messages) > agent.journal_budget_bytes


def _size(messages: Sequence[Any]) -> int:
    return len(json.dumps(list(messages), default=str).encode())


def _last_text(messages: Sequence[Any], adapter: ModelAdapter) -> str:
    for message in reversed(messages):
        text = _message_text(message)
        if text:
            return text
    return ""


def _message_text(message: Any) -> str:
    if not isinstance(message, Mapping) or message.get("role") != "assistant":
        return ""
    content = message.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(str(b.get("text") or "") for b in content if isinstance(b, Mapping) and b.get("type") == "text")
    return ""


async def _maybe_await(value: Any) -> Any:
    return await value if inspect.isawaitable(value) else value


def _as_text(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, str):
        return value
    return json.dumps(value, default=str)


def _truncate(text: str, limit: int) -> str:
    raw = text.encode("utf-8")
    if len(raw) <= limit:
        return text
    note = f"\n[truncated: kept {{kept}} of {len(raw)} bytes]"
    keep = max(limit - len(note.format(kept=limit)), 0)
    head = raw[:keep].decode("utf-8", errors="ignore")
    return head + note.format(kept=len(head.encode("utf-8")))


# ---------------------------------------------------------------- model adapters


def _env(name: str, default: str | None = None) -> str | None:
    value = os.environ.get(name)
    return value if value else default


async def _post(
    client: httpx.AsyncClient | None, url: str, headers: Mapping[str, str], body: Any, timeout: float
) -> Any:
    owned = client is None
    http = client or httpx.AsyncClient()
    try:
        # Per request, so a caller's client keeps this timeout too.
        response = await http.post(url, headers=dict(headers), json=body, timeout=timeout)
    except httpx.TimeoutException as error:
        raise RuntimeError(
            f"model API did not answer within {timeout:g} s; raise the workflow's code.timeout "
            "and the adapter's timeout together"
        ) from error
    finally:
        if owned:
            await http.aclose()
    if response.status_code >= 400:
        message = f"model API returned {response.status_code}: {response.text[:500]}"
        if response.status_code in _NON_RETRYABLE_STATUS:
            raise NonRetryableError(message)
        raise RuntimeError(message)
    return response.json()


class _Anthropic(ModelAdapter):
    name = "anthropic"

    def __init__(
        self,
        model: str,
        max_tokens: int,
        base_url: str | None,
        api_key: str | None,
        extra: Mapping[str, Any] | None,
        client: httpx.AsyncClient | None,
        timeout: float,
    ) -> None:
        self.model = model
        self.max_tokens = max_tokens
        self.base_url = base_url
        self.api_key = api_key
        self.extra = dict(extra or {})
        self.client = client
        self.timeout = timeout

    async def call(self, request: ModelRequest, ctx: StepContext) -> dict[str, Any]:
        base = (self.base_url or _env("ANTHROPIC_BASE_URL", "https://api.anthropic.com") or "").rstrip("/")
        key = self.api_key or _env("ANTHROPIC_API_KEY")
        if not key:
            raise NonRetryableError(
                "ANTHROPIC_API_KEY is not set; run `gregale add ai --provider anthropic` or pass api_key"
            )
        body: dict[str, Any] = {
            "model": self.model,
            "max_tokens": self.max_tokens,
            "messages": request.messages,
            **self.extra,
        }
        if request.system:
            body["system"] = request.system
        if request.tools:
            body["tools"] = request.tools
        headers = {"x-api-key": key, "anthropic-version": "2023-06-01", "content-type": "application/json"}
        data = await _post(self.client, f"{base}/v1/messages", headers, body, self.timeout)
        content = data.get("content") or []
        usage = data.get("usage") or {}
        return {
            "message": {"role": "assistant", "content": content},
            "text": "".join(b.get("text") or "" for b in content if b.get("type") == "text"),
            "tool_calls": [
                {"id": b.get("id"), "name": b.get("name"), "input": b.get("input") or {}}
                for b in content
                if b.get("type") == "tool_use"
            ],
            "stop_reason": data.get("stop_reason") or "end_turn",
            "usage": {"input_tokens": usage.get("input_tokens") or 0, "output_tokens": usage.get("output_tokens") or 0},
        }

    def tool_results_messages(self, results: Sequence[ToolResult]) -> list[Any]:
        blocks = []
        for r in results:
            block: dict[str, Any] = {"type": "tool_result", "tool_use_id": r.id, "content": r.content}
            if r.is_error:
                block["is_error"] = True
            blocks.append(block)
        return [{"role": "user", "content": blocks}]


class _OpenAI(ModelAdapter):
    name = "openai"

    def __init__(
        self,
        model: str,
        max_tokens: int | None,
        base_url: str | None,
        api_key: str | None,
        extra: Mapping[str, Any] | None,
        client: httpx.AsyncClient | None,
        timeout: float,
    ) -> None:
        self.model = model
        self.max_tokens = max_tokens
        self.base_url = base_url
        self.api_key = api_key
        self.extra = dict(extra or {})
        self.client = client
        self.timeout = timeout

    async def call(self, request: ModelRequest, ctx: StepContext) -> dict[str, Any]:
        base = (self.base_url or _env("OPENAI_BASE_URL", "https://api.openai.com/v1") or "").rstrip("/")
        key = self.api_key or _env("OPENAI_API_KEY")
        if not key:
            raise NonRetryableError("OPENAI_API_KEY is not set; run `gregale add ai --provider openai` or pass api_key")
        messages = ([{"role": "system", "content": request.system}] if request.system else []) + list(request.messages)
        body: dict[str, Any] = {"model": self.model, "messages": messages, **self.extra}
        if self.max_tokens is not None:
            body["max_completion_tokens"] = self.max_tokens
        if request.tools:
            body["tools"] = [
                {
                    "type": "function",
                    "function": {"name": t["name"], "description": t["description"], "parameters": t["input_schema"]},
                }
                for t in request.tools
            ]
        headers = {"authorization": f"Bearer {key}", "content-type": "application/json"}
        data = await _post(self.client, f"{base}/chat/completions", headers, body, self.timeout)
        choice = (data.get("choices") or [{}])[0]
        message = choice.get("message") or {}
        calls = []
        for c in message.get("tool_calls") or []:
            fn = c.get("function") or {}
            try:
                args = json.loads(fn.get("arguments") or "{}")
            except ValueError as error:
                args = {"__invalid_arguments__": str(error)}
            calls.append({"id": c.get("id"), "name": fn.get("name"), "input": args})
        usage = data.get("usage") or {}
        recorded = {"role": "assistant", "content": message.get("content")}
        if message.get("tool_calls"):
            recorded["tool_calls"] = message["tool_calls"]
        return {
            "message": recorded,
            "text": message.get("content") or "",
            "tool_calls": calls,
            "stop_reason": choice.get("finish_reason") or "stop",
            "usage": {
                "input_tokens": usage.get("prompt_tokens") or 0,
                "output_tokens": usage.get("completion_tokens") or 0,
            },
        }

    def tool_results_messages(self, results: Sequence[ToolResult]) -> list[Any]:
        return [{"role": "tool", "tool_call_id": r.id, "content": r.content} for r in results]


class _Custom(ModelAdapter):
    name = "custom"

    def __init__(self, fn: Callable[[ModelRequest, StepContext], Any]) -> None:
        self.fn = fn

    async def call(self, request: ModelRequest, ctx: StepContext) -> dict[str, Any]:
        outcome = dict(await _maybe_await(self.fn(request, ctx)) or {})
        calls = outcome.get("tool_calls") or []
        if "message" not in outcome:
            message: dict[str, Any] = {"role": "assistant", "content": outcome.get("text") or ""}
            if calls:
                message["tool_calls"] = [{"id": c["id"], "name": c["name"], "input": c.get("input")} for c in calls]
            outcome["message"] = message
        return outcome


def anthropic(
    model: str,
    *,
    max_tokens: int = 4096,
    base_url: str | None = None,
    api_key: str | None = None,
    extra: Mapping[str, Any] | None = None,
    http_client: httpx.AsyncClient | None = None,
    timeout: float = DEFAULT_MODEL_TIMEOUT,
) -> ModelAdapter:
    """Anthropic Messages API; reads ``ANTHROPIC_BASE_URL``/``ANTHROPIC_API_KEY`` (set by ``gregale add ai``).

    ``timeout`` (seconds, default 25) bounds one model call, which must end
    inside one call of the workflow's entry handler (``code.timeout``, 30 s by
    default); raise both together for long answers.
    """
    return _Anthropic(model, max_tokens, base_url, api_key, extra, http_client, timeout)


def openai(
    model: str,
    *,
    max_tokens: int | None = None,
    base_url: str | None = None,
    api_key: str | None = None,
    extra: Mapping[str, Any] | None = None,
    http_client: httpx.AsyncClient | None = None,
    timeout: float = DEFAULT_MODEL_TIMEOUT,
) -> ModelAdapter:
    """OpenAI Chat Completions; reads ``OPENAI_BASE_URL``/``OPENAI_API_KEY`` (set by ``gregale add ai``)."""
    return _OpenAI(model, max_tokens, base_url, api_key, extra, http_client, timeout)


def custom_model(call: Callable[[ModelRequest, StepContext], Any]) -> ModelAdapter:
    """Any other provider: ``call(request, ctx)`` returns ``{"text", "tool_calls", "stop_reason", "usage"}``.

    Messages use a neutral format: ``{"role": "user"|"assistant"|"tool", ...}``;
    tool results are ``{"role": "tool", "tool_call_id", "name", "content", "is_error"}``.
    """
    return _Custom(call)
