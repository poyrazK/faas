# ADR-20261211080000 · Durable agent loop in the workflows SDK

- **Status:** proposed (owner decisions 2026-12-11).
- **Date:** 2026-12-11
- **Extends:** ADR-20261021204307 (code-first workflows), ADR-20261023115741
  (default and preview SDK entries). Related: ADR-20261030125501 (stateless
  agents on functions, internal).

## Context

An AI agent is a loop: call a model, run the tools it asks for, call it again.
Customers build that loop in an ordinary web app today (`docs/deploy-ai-agent.md`).
The loop then lives in one request: it dies with a crash, a deploy or the
request timeout (30 s to 15 min by plan), it cannot wait for a person, and a
retry after a failure re-runs tools that already had side effects.

Code-first workflows already make code durable: each `step` runs once and its
JSON result is recorded in the run's journal, `waitForEvent` parks the run
until an event arrives, and the app may scale to zero in between. What is
missing is the agent loop itself, written once, with each model call and each
tool call as its own step.

The journal bounds what one run can hold: `WorkflowCodeJournalMaxBytes`
(1.5 MiB) and `WorkflowCodeMaxOps` (1,000 operations).

## Decision

Add `runAgent` (Node, `@gregale/sdk-node/workflows`) and `run_agent` (Python,
`gregale.workflows`), with `defineAgent`/`Agent` and `defineTool`/`Tool`.
The loop runs inside a code-first workflow:

```ts
const support = defineAgent({
  name: 'support',
  model: anthropic({ model: 'claude-sonnet-5-5', maxTokens: 2048 }),
  system: 'You answer questions about orders.',
  tools: [lookupOrder, refundOrder],
});

export const supportFlow = defineWorkflow('support', async (input, wf) => {
  const result = await runAgent(wf, support, input.question);
  return { answer: result.text };
});
```

### 1. Model calls (owner decision 1: built-in adapters and an escape hatch)

- `anthropic(...)` calls the Messages API and `openai(...)` the Chat
  Completions API, over plain HTTP (no provider SDK dependency). They read
  `ANTHROPIC_BASE_URL`/`ANTHROPIC_API_KEY` and `OPENAI_BASE_URL`/`OPENAI_API_KEY`,
  the variables `gregale add ai` sets, so an app bound to the AI gateway needs
  no key of its own.
- `customModel(call)` takes the user's own function for any other provider.
  It sees and returns a neutral message format.
- Each model call is the step `agent.<name>.turn.<n>`. Its recorded result is
  the assistant message, its text, its tool calls, the stop reason and token
  usage. Errors 400, 401, 403, 404 and 422 are not retried; others use the
  step's retry policy.

### 2. Tool calls (owner decision 2: in parallel)

The tool calls of one turn start together, each as the step
`agent.<name>.tool.<n>.<i>`, and their results go back to the model in the
model's order. A tool that throws is retried by the step's policy (default
3 attempts, `retry` per tool). When it still fails, the model gets the error
as the tool's result and the run goes on. An unknown tool name or invalid
arguments also become an error result.

### 3. Journal limits (owner decision 3: SDK-only, spill later)

- Each tool result is cut to `maxResultBytes` (default 16 KiB) before it is
  recorded, with a note saying how much was dropped.
- `maxTurns` defaults to 20.
- Before each turn the loop estimates what the agent has recorded (the JSON
  size of its messages and its operation count). When the next turn could pass
  `journalBudgetBytes` (default 1 MiB) or the operation budget (900), it stops
  with `stopReason: "journal_limit"` instead of failing the run.
- Storing large step outputs outside the journal is a later platform change
  (it needs a release); this ADR does not change the protocol.

### 4. Approvals (owner decision 4: per-tool flag)

A tool with `requiresApproval` does not run until a person approves it:

1. If the agent has `approval.notify`, the step `agent.<name>.notify.<n>.<i>`
   calls it with the run ID, the event name, the tool and its input (to send
   an email or Slack message).
2. The run waits for the event `agent.<name>.approval.<n>.<i>`, for
   `approval.timeout` (default 1 day). Send it with
   `gregale workflow events RUN_ID <event> --payload '{"approved":true}'` or
   `POST /v1/workflows/runs/{id}/events`.
3. `{"approved": true}` runs the tool. A denial, any other payload or a
   timeout gives the model the error result "not approved" (with `reason` if
   given), so it can tell the user.

### 5. Result

`runAgent` returns `{ text, stopReason, turns, usage: { inputTokens,
outputTokens }, messages }` (`AgentResult` in Python). `stopReason` is the
model's own reason, `max_turns` or `journal_limit`. Nothing about the result is
recorded unless the workflow returns it.

### 6. Determinism

Code outside steps must be deterministic. The loop rebuilds the conversation
from recorded step results on every call. Tool calls of one turn claim their
operations in the model's order, so replays claim the same sequence.

## Consequences

- Agents get crash-safe, resumable loops with human approval and scale to zero
  while they wait, with no platform change and no release.
- The journal caps how long one run can go: roughly 50–100 turns with small
  tool results. Long-running agents need the later out-of-journal step storage.
- Provider message formats live in the adapters; a new provider is a new
  adapter or `customModel`.

## Not decided here

- Out-of-journal storage of large step outputs (follow-up ADR).
- Streaming partial model output to callers.
- An agent starter template and the rewrite of `docs/deploy-ai-agent.md`
  (item B of the agent plan).
