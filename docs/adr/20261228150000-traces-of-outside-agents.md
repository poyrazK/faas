# ADR-20261228150000 · Traces of agents that run outside Gregale

- **Status:** proposed (owner decisions 2026-12-28 in §1, §4 and §5; the quota numbers in §4 are for the owner to confirm)
- **Date:** 2026-12-28
- **Extends:** ADR-20261222121500 (agent run timeline), ADR-127 (OTLP span intake)

## Context

Only runs that Gregale hosts have a timeline. A customer whose agent runs inside
their own app, or elsewhere, has to use another product to see its model and
tool calls. All common agent SDKs can export OpenTelemetry traces.

The span intake at `/v1/otel/v1/traces` (ADR-127) is not made for this. It merges
a summary of spans into a request that Gregale already served, by trace ID, and
keeps nothing for a trace without one.

## Decision

1. **`POST /v1/agent-traces/v1/traces` takes OTLP/HTTP**, in protobuf or JSON, with
   any key that may push telemetry (`metrics:write`). Hobby, Pro and Scale have it
   (owner decision). It is off until the platform flag `agent_external_traces` is
   on for the account.
2. **A fixed set of fields is kept.** `pkg/agenttrace/intake` reads the names of the
   GenAI conventions, OpenInference, OpenLLMetry and the Vercel AI SDK into one
   shape: what the step was (agent, model, tool, step), its names, model, tokens,
   times and error type. Every other attribute is dropped, because it may hold
   anything. Only model calls count tokens: agents and outer SDK calls repeat the
   sum of theirs.
3. **`agent_traces` holds the sums and `agent_trace_spans` the steps.** Spans arrive in
   any order and exporters send a batch again when they saw no answer, so a span
   is stored once and only new ones are added to the sums and the quota.
4. **A monthly quota, and no new billing** (owner decision): 50,000, 300,000 and
   1,000,000 steps. A step takes about 0.5 KB with its indexes, so a full Scale
   account holds about 1.5 GB at 90 days. Past the quota a new trace is refused
   and one already begun is completed, with at most a tenth of the quota more:
   otherwise begun traces could grow without a bound. A refusal is 403 and not 429, because
   exporters send a 429 again until it is taken. An export that is refused in part
   says so in OTLP's partial success.
5. **Text only when the account asks** (owner decision). Prompts, answers, arguments,
   results and error messages are not read at all unless `record_content` is on.
   Then they are redacted and kept 7 days, as a hosted run's. They have a monthly
   bound of their own; past it the step is kept without text.
6. **One account's exports are stored in turn**, under a lock on its counters, so the
   quota is exact. apid reads four exports at a time and answers 503 to more,
   which exporters retry.

Limits: `AgentTrace*` in `pkg/api/limits.go`. Traces are kept as long as run
outputs (`AgentOutputRetentionDays`) and pruned with run timelines.

## Consequences

- Outside traces share PostgreSQL with the platform. The quota bounds what one
  account can add; if many accounts use it, traces need a store of their own.
- Outside agents have no cost in money, only tokens: Gregale does not know what
  the customer pays. Loop alerts and scores are for hosted runs only.

## Rejected

- Storing whole spans: unknown attributes hold prompts, headers and user data.
- Feeding the ADR-127 intake: it needs a request row, and keeps summaries.
- Writing outside steps as `agent_run_events`: those belong to a run, with a lease,
  billing and gap-free order that an outside trace does not have.
- OTLP over gRPC: every SDK can send HTTP, and the public edge would need another
  listener path.
