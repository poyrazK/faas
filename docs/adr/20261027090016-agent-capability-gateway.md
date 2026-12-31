# ADR-20261027090016 · The agent capability gateway: one policy, budget and audit for models, tools, web and data

- **Status:** proposed (owner decision D19, 2026-10-19). §6 amended the same day: where audit records and counters are stored. Amendment 1 (2026-11-19): what is already built, and the first slice. Amendment 2 (2026-11-19): run approvals without a freeze state. Amendment 4 (2026-12-16, proposed): one tool catalog behind the gateway, the RAP toolset and the hosted MCP server. Amendment 5 (2026-12-22): taint.
- **Date:** 2026-10-19
- **Amends (when accepted):**
  - ADR-20261027090010 §7: model calls join one per-run capability policy and budget;
  - ADR-20261027090014 §4: tier 1 web tools become MCP tools behind this gateway.
- **Builds on:**
  - ADR-989 (guest relay), ADR-249 and ADR-253 (platform-held and customer-sealed credentials), ADR-250 (workload identity);
  - ADR-988, ADR-990 and ADR-1120 (AI gateway and budgets);
  - ADR-1237–1242 (management MCP), ADR-1244–1246 (MCP catalog);
  - ADR-226 (platform tenants), ADR-20261027090012 (pausing while waiting);
  - ADR-143 and `pkg/logarchive` (the log pipeline and archive to object storage);
  - ADR-1520 (rate-limit token leasing) and ADR-1521 (batched journal writes).
- **Related:**
  - ADR-20261027090017 (tenant connections) and ADR-20261027090018 (web capabilities), which plug into this gateway;
  - ADR-20261027090013 (sessions).
- **Decision:**
  1. **outboundd serves an agent capability mode** behind the existing relay. It is not a new daemon. Inside every agent run and sandbox session VM, one loopback origin (`GREGALE_OUTBOUND_URL`, `127.0.0.1:2774`) reaches:
     - model providers, through the AI gateway, unchanged;
     - an **MCP endpoint** (`/mcp`, Streamable HTTP) that lists every tool the run may use.
  2. **One capability policy per agent version, narrowed per tenant,** says which tools, web destinations, data sources and models a run may use, which need approval, and the budgets.
  3. **One per-run budget and one audit trail** cover model spend, tool calls, web fetches, data reads and bytes out.
  4. **Taint.** Once a run has read untrusted content, tools marked sensitive need approval or are refused, as the policy says.
  5. **Approval is a tool.** A call that needs approval freezes the run, unbilled, until the seller decides.
  6. **Credentials never enter the VM,** for any capability.
- **Why:**
  - **Capabilities are spread across five places today:** the relay, outboundd integrations, the AI gateway, the MCP gateway and the egress tiers. Each has its own rules. Sellers need one place to say what an agent may do, and one bill and one log of what it did.
  - **MCP is the tool protocol harnesses already speak.** Claude Code, Codex, OpenCode and the agent SDKs all consume MCP. One endpoint gives every harness every capability without per-harness glue.
  - **Prompt injection is the main agent risk.** A boundary outside the VM that knows what the run has read, and what each tool can do, is the only place to enforce limits that a compromised agent cannot switch off.
  - **outboundd already holds what this needs:** credential custody, workload identity, fixed-origin dialing, admission, budgets, retries and circuit breakers. ADR-988 rejected a separate daemon for the same reasons.
- **Consequences:**
  - outboundd gains an MCP server, a tool registry and a policy evaluator. It also gains in-memory counters with leases, and an audit spool that the log archive ships to object storage (§6).
  - vmmd's relay assertion gains run, agent version and tenant claims, minted from placement data and never from the guest.
  - apid gains capability-policy intents, and agentd gains approval handling.
  - Every tool call pays one extra hop inside the region (target: under 20 ms at p50).
- **Rejected alternatives:**
  - **A separate capability daemon:** it duplicates credential custody and identity (ADR-988).
  - **Tools running inside the VM with credentials:** the agent could read the credentials, and injected content could use them freely.
  - **Per-harness tool adapters:** they don't scale past the presets, and seller harnesses would get nothing.
  - **Precise information-flow tracking:** not practical across opaque harnesses. Run-level taint is coarse but enforceable, and is described here as a guardrail, not a guarantee.

## Context

On 2026-10-19 the owner adopted a capability roadmap (D19). It starts with this gateway, then tenant connections (ADR-20261027090017) and web capabilities (ADR-20261027090018). Contexts, approvals with sub-agents, version operations, and memory with event triggers follow. Each later item plugs into this gateway, so it comes first.

## Decision

### 1. One endpoint inside the VM

- **Endpoint.** guest-init's relay already exposes `127.0.0.1:2774` to app instances (ADR-989). Agent runs and sessions get it too: ADR-20261027090010 rollout step 7 closes the gap that job VMs have no relay.
- **Configuration.** Harness presets are configured with the model base URL (unchanged) and an MCP server entry pointing at `${GREGALE_OUTBOUND_URL}/mcp`. Seller harnesses read the same variables.
- **The MCP endpoint lists only the tools the run's policy allows.** It serves them from four sources:

| Source | Examples | Executed by |
|---|---|---|
| Built-in tools | `web.fetch`, `web.search` (ADR-20261027090018); `artifacts.put`/`get`; `approval.request`; later `agents.spawn` and `memory.*` | outboundd, or the owning daemon behind it |
| Gregale platform tools | Read deploys, logs and errors; clone an environment (ADR-590); open a PR | outboundd calls the management MCP (ADR-1237–1242) with a run-scoped, read-only-by-default identity |
| Customer MCP servers | A seller's own tools, from the MCP catalog (ADR-1244–1246) | outboundd calls them with customer-sealed credentials (ADR-253) |
| Tenant connections | GitHub, Slack, Google Drive and others, with the tenant's own token | outboundd, through ADR-20261027090017 |

- **Execution happens outside the VM.** Every tool call goes from outboundd through the agent egress gateway (ADR-20261027090014 §4.4) when it leaves Gregale.

### 2. Identity

- vmmd's relay preamble assertion (ADR-989, audience `gregale:outbound:relay`) gains `run_id` or `session_id`, `agent_version_id` and `platform_tenant_id` claims.
- vmmd takes them from its placement record, written by schedd and agentd. Nothing the guest sends can set or change them.
- outboundd verifies the assertion as today, and evaluates the policy for that run.

### 3. The capability policy

- **Owner.** apid owns `agent_capability_policies` (customer intent): one per agent version, with optional per-tenant narrowing. A tenant policy can only remove permissions.
- **Contents:**

| Field | Meaning |
|---|---|
| `models` | Allowed AI-gateway integrations and models (ADR-20261027090010 §7) |
| `tools` | Allowed tools by name or pattern, each with a mode: `allow`, `approve` or `deny` |
| `sensitive` | Tools that write, deploy, send, pay or spawn. They follow `taint_mode` once the run is tainted |
| `web` | Web tier and destination rules (ADR-20261027090014 §4, ADR-20261027090018) |
| `data` | Allowed connections (ADR-20261027090017), platform sources, customer MCP servers |
| `budgets` | Per run: model spend, tool calls, web fetches, data bytes read, bytes out. Per tenant per day: the same. These join the AI gateway's reservations (ADR-990) |
| `taint_mode` | `approve` (default) or `deny`: what happens to sensitive tools after taint |

- **Defaults.** A policy that names nothing allows nothing but the model. Presets ship with a reviewed default: read-only web, no data, no sensitive tools.

### 4. Taint

- A run becomes **tainted** once a tool returns content from an untrusted origin:
  - any web result;
  - a connection marked untrusted (for example email or issue trackers);
  - a customer MCP server not marked trusted;
  - an inbound webhook payload.
- The run's input can be marked untrusted at create. A PR body from a public repository always is.
- **After taint,** every sensitive tool follows `taint_mode`. Non-sensitive tools keep working, so a tainted agent can still read and think, but cannot act without approval.
- **This is a guardrail, not information-flow security.** It is documented as such. It bounds the damage of an injected agent; it does not prove absence.

### 5. Approval

- **Request.** `approval.request`, or any tool in `approve` mode, returns a pending result, and outboundd records an approval request.
- **Notification.** agentd notifies the seller by webhook (and later Slack). The request carries the tool, an argument summary, the reason (policy or taint) and the run.
- **Freezing.** While it waits, the run is frozen (ADR-1151 frozen state, through agentd and schedd) and the time is not billed (D7, D15).
- **Decision.** `POST /v1/agent-runs/{id}/approvals/{approval_id} {decision}` thaws the run, and the tool proceeds or fails. With no decision within `AgentApprovalTimeoutSec`, the tool fails.

### 6. Budgets, counters and audit

**Volume.** At about 20 capability calls per run, one 4-node agent cell (about 12 million runs a month) makes roughly 8 million call records a day. That is too many for control-plane Postgres rows. Postgres keeps what must be transactional; per-call detail goes to object storage through the log pipeline; counters live in memory.

**Budgets and counters**
- **Reserve before executing.** Every capability call reserves against the run's and the tenant's budgets before it executes. An exhausted budget returns a structured error to the harness. The run itself continues unless the policy says `fail_on_budget`.
- **Per-run counters live in memory** on the outboundd replica the run is pinned to: tool calls, fetches, bytes read and out. vmmd pins a run's relay connections to one replica by hashing the run ID. After a failover, the new replica rebuilds the counters from the per-run summary (below) and continues.
- **Shared counters use leases.** Per-tenant daily budgets, per-account limits, and the egress gateway's per-domain politeness caps are shared across replicas. They use ADR-1520's token leasing:
  - a replica takes a lease of tokens from the shared Postgres counter and spends it locally;
  - it renews before the lease runs out;
  - Postgres stays the authority, and sees one write per lease instead of one per call.
- **Model spend** keeps the AI gateway's reservations (ADR-990).
- **Fail closed.** Tokens a crashed replica held count as spent and are never refunded, so a crash cannot let a run exceed a budget.

**Audit**
- **Per-call records** (fields below) are appended by outboundd to a local JSONL spool, partitioned by account and day and fsynced per batch. The log archive (ADR-143, `pkg/logarchive`) ships the spool to object storage on its cadence (5 minutes by default), under `audit/{account}/{yyyy}/{mm}/{dd}/`. Retention is per plan (`AgentAuditRetentionDays`), then the records are purged. Each record holds:
  - run, tenant, version;
  - capability and tool;
  - an argument digest;
  - the decision, with its reason (allowed, approved, denied, budget, taint);
  - bytes in and out, latency, cost.
- **Debug capture.** Full arguments and results are captured only with the seller's debug capture switched on. They go to a separate prefix, kept at most 7 days.
- **Postgres keeps two kinds of rows,** written in batches as ADR-1521 does (one statement per batch of up to 128 records or 100 ms):
  - **per-run summaries** (`agent_run_capability_summaries`): counts by source and decision, bytes, cost, first and last call. These feed tenant statements and the counter rebuild after a failover;
  - **decision rows** for the low-volume events a seller or operator must see at once: approval requests and decisions, denials by policy or taint, budget exhaustion.
- **Reads.**
  - The run timeline (ADR-20261027090010) shows summaries and decision rows from Postgres at once.
  - A live tail of the last calls comes from outboundd's per-run ring buffer (`AgentAuditLiveTailCalls`) through apid while the run is active.
  - Full per-call history comes from the archive once shipped.
  - The seller API reads the same three.
- **Loss bounds.** A lost control-plane disk can lose at most the unshipped spool window of per-call detail. It never loses summaries or decision rows, which are in Postgres.

### 7. Performance and scale

- **Hop overhead:** under 20 ms at p50 inside the region. The tool list is cached per policy revision, and responses stream with no buffering, as ADR-988 does for models.
- **Concurrency:** the per-instance relay limit of 64 concurrent streams (ADR-989) stays; agent presets need far fewer.
- **Scale:** outboundd replicas scale out behind the relay targets.
  - Policy evaluation is in memory, with revisions published on `pg_notify`.
  - Counters are in memory too, with leases for shared ones (§6).
  - The hot path of a call writes nothing to Postgres.

### 8. Security

- **No credential of any kind enters a VM.** Tokens, provider keys and MCP server credentials stay in outboundd (ADR-249, ADR-253, ADR-20261027090017).
- **Server-side identity.** The gateway derives the run's identity from vmmd's assertion. A guest cannot claim another run, tenant or version.
- **Fixed origins.** Every outbound tool call dials a fixed origin through the agent egress gateway. `CONNECT` and redirects are refused, as in ADR-249.
- **Guest root (ADR-20261027090013 §10) changes nothing here,** because enforcement is outside the guest.

### 9. Pricing

The gateway is a software feature and is free (the compute-only principle). Third-party costs reach the seller through their own keys: models, web-data providers, MCP servers. Stateful features built on it get plan limits in their own ADRs.

## Limits (`pkg/api/limits.go`, proposed)

| Name | Value |
|---|---|
| `AgentToolCallsPerRunMax` | 1,000 / 5,000 / 20,000 (Hobby / Pro / Scale) |
| `AgentApprovalTimeoutSec` | 86,400 |
| `AgentAuditDebugRetentionDays` | 7 |
| `AgentAuditRetentionDays` | 30 / 90 / 365 (Hobby / Pro / Scale) |
| `AgentAuditLiveTailCalls` | 1,000 per run |
| `AgentCapabilityHopTargetMs` | 20 (an SLO, not a limit) |

## Metrics (§12 additions)

- `outbound_capability_calls_total{source,decision}`
- `outbound_capability_call_seconds{source}`
- `agent_run_tainted_total`
- `agent_approvals_total{outcome}`
- `agent_budget_exhausted_total{kind}`
- `outbound_audit_spool_bytes`
- `outbound_audit_ship_lag_seconds`
- `outbound_counter_leases_total{scope,outcome}`

## Rollout

All steps stay on local branches until the owner asks for PRs, behind the internal `agents` capability.

1. This ADR.
2. Relay claims for runs and sessions (vmmd), with a property test: guest bytes can never change the claims.
3. apid capability-policy intents, and the default preset policies.
4. The outboundd MCP endpoint, with built-in `web.fetch` and `web.search` (ADR-20261027090018) and artifacts.
5. Budgets and audit:
   - in-memory per-run counters, with run pinning in vmmd;
   - ADR-1520 leases for tenant, account and politeness counters;
   - the audit spool shipped by the log archive;
   - batched per-run summaries and decision rows (ADR-1521);
   - the live tail.

   A property test: no interleaving of replica crashes lets a run or tenant exceed a budget.
6. Taint and approval, through agentd freeze and thaw. Acceptance: an injected instruction in a fetched page cannot open a PR without approval.
7. Management MCP tools and customer MCP servers.
8. Connections (ADR-20261027090017).

## Open questions

1. Whether customer MCP servers may be marked trusted, and by whom (proposed: the seller, per server, recorded in the audit).
2. Slack as an approval channel at launch, or webhooks only.
3. Whether `agents.spawn` (sub-agents) lives here or in ADR-20261027090010's workflow step.

## Amendment 1 (2026-11-19) · What is built, and the first slice

The owner chose a foundation slice (2026-11-19): policies, the MCP endpoint
for agent runs, a per-run tool-call budget with decision rows, and `web_fetch`
as the first tool behind a switch. Taint, approval, the audit spool, sessions,
tenant narrowing and the other tool sources come later, in the rollout order
above.

### What already exists

- **Step 2 is built for agent runs** (ADR-20261027090010 §7). vmmd mints the
  relay assertion from agentd's placement data (`AgentRunClaims`:
  `account_id`, `run_id`, `lease_token`, `platform_tenant_id`, `agent_id`,
  `agent_version`), and outboundd verifies it and checks the run's live lease
  on every request (`PostgresAgentRuns.AuthorizeAgentRun`).
  - A version is keyed by `(agent_id, version)`, so the claim this ADR calls
    `agent_version_id` is that pair.
  - Sandbox sessions start the guest relay but have no relay identity yet.
    They get one in a later step.
- **Model spend** already has a per-run cap and ledger in outboundd
  (`agent_run_ai_spend`, `agent_run_ai_reservations`), which §6 keeps.
- **Stateless agents' platform tools** (`gregale_sleep`, `gregale_run`,
  `gregale_github_subscribe`, `gregale_browse`, `gregale_browser`) are a RAP
  toolset in apid (ADR-20261030125501 §4 amendment). They serve function
  agents, whose runtimes speak RAP. This gateway serves VM agents over MCP.
  Neither replaces the other in this slice.

### The slice

1. **The policy lives on the version.** `agent_versions.capability_policy`
   (jsonb, written by apid at version create, immutable like the rest of the
   version). A version without one allows nothing but its models, as today.
   For this slice it holds:
   - `tools`: a list of `{name, mode}`, where `mode` is `allow` or `deny`.
     `approve` is refused until approval ships (step 6).
   - `budgets.tool_calls`: calls per run, at most `AgentToolCallsPerRunMax`
     for the plan. It defaults to that maximum.

   `sensitive`, `taint_mode`, `web`, `data` and per-tenant narrowing are
   refused at create until their steps ship. Refusing them, rather than
   ignoring them, keeps a seller from believing a rule is enforced when it is
   not.
2. **The endpoint.** outboundd serves `/mcp` (MCP Streamable HTTP, stateless)
   on the relay, only to agent-run principals; any other caller gets 404.
   - Every request re-runs the agent-run authorization (live lease, not
     cancelled), so a finished run loses its tools at once.
   - `tools/list` returns the registry's tools that the version's policy
     allows and the operator switched on. The policy is read in the same
     query as the lease check, so it costs no extra round trip.
   - agentd gives the harness `GREGALE_CAPABILITY_MCP_URL`
     (`${GREGALE_OUTBOUND_URL}/mcp`) when the version's policy allows a tool.
     Preset configuration files that point each harness at it come with the
     preset work.
3. **Budget and decisions.**
   - **The tool-call count is in Postgres for now,** one conditional update
     per call on `agent_run_capability_summaries` (counts by tool and
     decision). This deviates from §6, which keeps per-run counters in
     memory on a pinned replica. vmmd does not pin runs to an outboundd
     replica yet, and a count that two replicas can each under-read would not
     fail closed. One write per tool call is small next to the model calls a
     run makes. In-memory counters with pinning replace it in step 5, before
     any volume test.
   - **Decision rows** (`agent_run_capability_decisions`): a call refused by
     policy, by an exhausted budget, or because the tool is off. These are
     the low-volume rows §6 keeps in Postgres. An allowed call writes only
     the summary.
   - outboundd is the only writer of both tables. apid reads them for the
     run timeline in a later PR.
4. **`web_fetch`, the first tool** (ADR-20261027090018 tier 1): GET one URL
   and return its text.
   - It dials only public IPv4 on ports 80 and 443, checking every address
     at connect time, so DNS cannot rebind it to a private one. It follows at
     most `AgentWebFetchRedirectsMax` redirects, re-checking each.
   - It reads at most `AgentWebFetchMaxBytes`, and returns text types only.
   - It is behind `FAAS_OUTBOUND_AGENT_WEB_FETCH` (off). §1 sends tool
     traffic through the agent egress gateway, and the control plane has no
     path into it yet. The switch stays off in production until outboundd's
     fetches leave from an agent address. That routing is its own change,
     after the gateway host exists (docs/runbooks/agent-egress-production-rollout.md).
     With the switch off, the tool is not listed.

### Limits added in this slice

| Name | Value |
|---|---|
| `AgentToolCallsPerRunMax` | 0 / 1,000 / 5,000 / 20,000 (Free / Hobby / Pro / Scale) |
| `AgentCapabilityPolicyToolsMax` | 64 |
| `AgentWebFetchMaxBytes` | 1 MiB |
| `AgentWebFetchTimeoutSec` | 20 |
| `AgentWebFetchRedirectsMax` | 5 |

### Metrics added in this slice

- `outbound_capability_calls_total{source,decision}`
- `outbound_capability_call_seconds{source}`
- `agent_budget_exhausted_total{kind}`

These are the §12 names above, so later steps add labels, not new names.

## Amendment 2 (2026-11-19) · Run approvals, waiting in the model-wait pause

The owner chose approvals as the next gap to close (2026-11-19). This amends
§5: a tool in `approve` mode waits for the seller's decision inside the
call, and the run waits in ADR-20261027090012's model-wait pause instead of
ADR-1151's frozen state. Taint (§4) stays a later step; `approve` is set per
tool for now.

### Why not the frozen state

§5 froze the run through agentd and schedd. ADR-20261027090012 rejected that
state for waits inside a call:
- it costs a database write and a schedd round trip per wait;
- thawing re-admits the reservation, and destroys the VM if it no longer fits;
- its TTL and parking have no meaning for a run.

An approval is a wait inside a call, so the same reasoning applies.

The model-wait pause already gives what §5 asked for. While outboundd holds
the call, the relay connection is open and silent and the guest CPU is idle,
so vmmd quiet-pauses the VM:
- **Unbilled:** the paused seconds are excluded from billing.
- **Timers stop:** the guest's in-process timers stop while it is paused, so
  a harness's MCP request timeout does not run down while a person decides.

Where the pause is off (the version opts out, or vmmd's switch is off), the
wait is billed like any other call, and the harness's own tool timeout bounds
it.

### The flow

1. **Request.** The run calls a tool whose policy mode is `approve`. outboundd
   writes an `agent_run_approvals` row in one transaction:
   - the tool;
   - a SHA-256 of the arguments;
   - a bounded summary of the arguments, untrusted agent text, at most
     `AgentRunApprovalSummaryMaxBytes`;
   - an expiry.

   In the same transaction it queues an `agent_run.approval_requested`
   webhook to the account's receivers that subscribe to it.
2. **Wait.** outboundd holds the MCP call open and reads the decision every
   `AgentRunApprovalPollMillis`. It lifts the relay connection's write
   deadline for that request only, up to the approval's expiry plus the
   tool's timeout.
3. **Decision.** The seller calls
   `POST /v1/agent-runs/{id}/approvals/{approval_id}` with
   `{"decision": "approve"|"deny", "note"}`. apid writes an
   `agent_run_approval_decisions` row. Each approval has one decision, which
   cannot be changed, and an expired approval refuses one with 409.
   `GET /v1/agent-runs/{id}/approvals` lists a run's approvals.
4. **Outcome:**
   - **Approved:** the call counts against the tool-call budget and runs as
     any allowed call.
   - **Denied or expired:** the call returns an error result naming the
     outcome and the seller's note. The tool never runs, and the budget is
     not charged.
   - **The harness goes away first:** the approval stays as it is until it
     expires, and a late decision changes nothing.

### Bounds

- **Expiry.** `min(now + AgentRunApprovalTimeoutSec, the run's deadline −
  AgentRunApprovalDeadlineMarginSec)`. A run's deadline keeps running while
  it waits, as in ADR-20261027090012 §3. Pausing the deadline while a person
  decides is a later change to vmmd's run timer.
- **Pending approvals.** At most `AgentRunApprovalsPendingMax` per run. Past
  that, the call is refused at once, as `denied` in the decision rows.
- **Matching.** The arguments digest is shown to the seller and kept with the
  decision. A decision approves exactly the call that asked for it, never a
  later call with other arguments.

### Ownership

- outboundd is the only writer of `agent_run_approvals` and of the webhook
  delivery it queues with it.
- apid is the only writer of `agent_run_approval_decisions`. The decision is
  customer intent.
- outboundd only reads decisions.

### Limits (`pkg/api/limits.go`)

| Name | Value |
|---|---|
| `AgentRunApprovalTimeoutSec` | 3,600 (bounded by the run's deadline) |
| `AgentRunApprovalDeadlineMarginSec` | 30 |
| `AgentRunApprovalsPendingMax` | 8 |
| `AgentRunApprovalSummaryMaxBytes` | 2,048 |
| `AgentRunApprovalPollMillis` | 1,000 |
| `AgentRunApprovalNoteMaxBytes` | 1,024 |

`AgentApprovalTimeoutSec` (86,400) in §5 is replaced by
`AgentRunApprovalTimeoutSec`. No run lasts a day yet. The value grows when
run deadlines pause during a wait.

### Metrics

`agent_approvals_total{outcome}`, the §12 name, where outcome is `approved`,
`denied`, `expired` or `abandoned`.

### Rollout

1. This amendment.
2. Data and API:
   - `approve` mode in policies;
   - the two tables;
   - apid's list and decide routes, with an audit event;
   - the webhook event.
3. outboundd: the request, the held call, the outcome, the metric and the
   ops docs.
4. **Not in this step:**
   - taint (§4);
   - pausing the run deadline while waiting;
   - Slack as an approval channel (open question 2);
   - showing approvals in the dashboard.


## Amendment 3 (2026-11-20) · The run deadline pauses while a person decides

Amendment 2 left the run's deadline running during an approval wait, so a
seller who takes ten minutes to answer can cost a run with a 600 s timeout
its whole budget. The owner chose to close that gap (2026-11-20). This
amendment also corrects amendment 2.

### Correction to amendment 2

Amendment 2 said the guest's timers stop while the model-wait pause holds the
VM. They do not: ADR-20261027090012 §3 records that the guest clock is not
stepped on resume and keeps host time (ADR-906), so a guest timer that would
have expired during the pause expires at resume. Two timers matter:
- **The harness's tool timeout.** agentd's preset wiring (PR #7683) sets it
  to `AgentRunApprovalTimeoutSec + 120` s for codex and claude-code. A seller
  image sets its own.
- **The run's timeout** in the guest and in vmmd. This amendment extends it.

### The rule

A run's deadline is `running_at + timeout_sec + credit`, where **credit** is
the wall time during which at least one of the run's approvals was waiting,
capped at `AgentRunApprovalCreditMaxSec`. Overlapping approvals count once.
An approval waits from `created_at` until the first of:
- its decision;
- its expiry;
- `released_at`, when outboundd stopped holding the call (the harness went
  away, or the call ended for any other reason).

Credit is wall time, paused or not. Where the model-wait pause is off the
wait is billed, as amendment 2 says; the credit only moves the deadline.

### Who enforces it

- **vmmd holds the deadline.** `AgentRunStart.deadline_sec` carries the
  seller's `timeout_sec` beside the request, whose own `timeout_sec` is now
  the guest ceiling. vmmd's host timer and the exchange's context start at
  `deadline_sec` and move to `deadline_sec + credit` when agentd says so,
  never past the ceiling. At the deadline vmmd resumes the guest and sends
  the cancel frame, and it reports the run as `timed_out`, not `cancelled`.
  An older vmmd reads only the request and so gives the run the whole
  ceiling; the release order below keeps that from happening.
- **agentd computes credit.** While a run's version has an `approve` tool,
  agentd reads the run's credit every `AgentRunApprovalCreditPollSec` and,
  when it grew, sends `AgentRunExtend{credit_ms}` on the RunAgent stream. The
  value is the run's total, so a repeated or reordered frame does no harm.
  schedd forwards it to vmmd unchanged. agentd only reads approval rows;
  outboundd still writes them.
- **The guest timer is a ceiling.** The guest kills the harness at the
  request's `timeout_sec`, which it validates against
  `agentrunproto.MaxTimeoutSec`. For a version with an `approve` tool,
  agentd sends `min(timeout_sec + AgentRunApprovalCreditMaxSec,
  MaxTimeoutSec)`, and vmmd enforces the real deadline. `MaxTimeoutSec`
  rises from 3,600 to 7,200 so a Scale run at its 3,600 s plan limit can
  still earn credit.
- **outboundd's expiry** becomes the first of `now +
  AgentRunApprovalTimeoutSec` and `running_at + least(timeout_sec +
  deadline_credit_max_sec, MaxTimeoutSec) − AgentRunApprovalDeadlineMarginSec`.
  While a call waits it earns credit one second per second until the cap, so
  the deadline stays the same distance ahead until the cap is reached; the
  cap's deadline is therefore the last moment a wait can end. With no credit
  (`deadline_credit_max_sec = 0`) this is amendment 2's expiry. An expiry
  that leaves 1 s or less still refuses the call.

The margin (30 s) is more than five times the poll (5 s), so agentd extends
the deadline before vmmd reaches it.

### Data

- `agent_run_approvals.released_at timestamptz NULL`, written by outboundd
  when the held call ends. An older outboundd leaves it null, and the wait
  then ends at the decision or the expiry.
- `agent_runs.deadline_credit_max_sec integer NOT NULL DEFAULT 0`, written by
  agentd when the run starts running: the credit this run may earn, 0 when
  the switch is off or the version has no `approve` tool. outboundd reads it
  for the expiry, so outboundd needs no switch of its own.

Both are expand-only.

### Bounds

- A run outlives its `timeout_sec` by at most `AgentRunApprovalCreditMaxSec`.
- A paused VM keeps its memory on the node for the whole wait. Measured
  admission (ADR-909) already counts it; the cap bounds it.
- Approval waits are the only source of credit. A model call is not.

### Limits (`pkg/api/limits.go`)

| Name | Value |
|---|---|
| `AgentRunApprovalCreditMaxSec` | 3,600 |
| `AgentRunApprovalCreditPollSec` | 5 |
| `agentrunproto.MaxTimeoutSec` | 7,200 (was 3,600) |

### Release order

Units release independently (docs/release-compatibility.md), so each step
works beside the previous release:
1. This amendment.
2. Guest: `MaxTimeoutSec` 7,200. An older agentd never sends more than 3,600.
3. Data and outboundd: both columns, `released_at` writes and the new
   expiry, which is unchanged while every run's credit cap is 0.
4. schedd and vmmd: the `AgentRunExtend` frame and the movable deadline. An
   older schedd or vmmd ignores the frame, as both ignore unknown frames
   today, and the run keeps its plain deadline.
5. agentd: the credit poll and the guest ceiling, behind the switch
   `FAAS_AGENTD_APPROVAL_DEADLINE_CREDIT` (off). It goes on after steps 2–4
   are live on every node, because an older guest refuses a `timeout_sec`
   above 3,600.

### Metrics

`agent_run_deadline_credit_seconds_total`: credit agentd sent to vmmd.

## Amendment 4 (2026-12-16, proposed) · One tool catalog behind three doors

Status: proposed. The owner settled its four open points on 2026-12-16
(see "Owner decisions" below). Rollout steps 1 to 5 land together in one
PR, one commit per step (owner decision, 2026-12-17).
Steps 4 and 5 need `make test-metal` and `make leakcheck` on a native KVM
host before their switches go on in production.

Amendment 1 left two tool surfaces side by side: this gateway for VM agents
(MCP) and the RAP toolset in apid for stateless agents, and said neither
replaces the other "in this slice". Since then the surfaces have drifted
apart:

| Door | Who calls it | Tools on main today |
|---|---|---|
| Gateway (`/mcp` on the relay, outboundd) | A harness in an agent run VM | `web_fetch` |
| RAP toolset (`/v1/agent-tools`, apid) | A stateless agent | `gregale_sleep`, `gregale_run`, `gregale_github_subscribe`, `gregale_browse`, `gregale_browser`, and behind switches `gregale_desktop`, `gregale_sandbox`, `gregale_pipeline`, `gregale_task` |
| Hosted MCP server (`pkg/mcpmanagement`, toolset `sandbox`) | An agent outside Gregale, with an agent key | Sandbox sessions and one tool per browser action (`gregale_sandbox_browser_click`, …) |

A Claude Code or Codex run, the harnesses most sellers will use, gets the
one tool. The browser, desktop and sandbox tools exist but only a stateless
agent can reach them. Open PR #8828 adds more tool families to the RAP
toolset alone, which widens the gap.

This amendment does not change §1's decision. It carries out the part of §1
that says built-in tools are "executed by outboundd, or the owning daemon
behind it", for the tools apid already owns.

### The rule

1. **One catalog.** A new package, `pkg/agenttools`, declares every agent
   tool once: name, description, input schema, its actions, its class
   (below), whether it is sensitive (§3), and the limit names that bound it.
   It holds declarations only: no handler, no I/O.
2. **Three doors render the same catalog.** apid's RAP manifest, the
   gateway's `tools/list` and the hosted MCP server's `sandbox` toolset are
   generated from it. No door declares a schema of its own.
3. **Existing names stay.** The RAP toolset and the gateway render a tool
   with an `action` argument (`gregale_browser`). The hosted MCP server
   keeps one tool per action (`gregale_sandbox_browser_click`). The catalog
   holds the action list; each door's renderer maps it. Nothing a client
   uses today is renamed.
4. **A parity test keeps them together.** For every catalog action, each
   door either offers it or names it in an explicit exclusion list with a
   reason. It is the same kind of guard as `TestEveryToolHasAToolset`.

### Tool classes

A tool's class says which doors may list it.

| Class | Meaning | Gateway | RAP |
|---|---|---|---|
| `call` | Answers within the call's timeout (`web_fetch`, `gregale_browse`, one `gregale_browser`, `gregale_desktop` or `gregale_sandbox` action) | Yes | Yes |
| `wait` | Answers when something later happens (`gregale_sleep`, `gregale_github_subscribe`) | No | Yes |
| `spawn` | Starts work that can outlive the call (`gregale_run`, `gregale_task`, `gregale_pipeline`) | No | Yes |

`wait` and `spawn` stay off the gateway in this amendment. A VM run cannot
hold an MCP call open for days, and sub-agents from a VM run are open
question 3 of this ADR. Both belong to a later amendment on waiting and
waking.

### How the gateway runs a tool that apid owns

A browser or sandbox session is customer intent, so apid admits it
(CLAUDE.md, component ownership). outboundd must not write session rows.

1. **Admit.** outboundd calls a new apid route,
   `POST /v1/agent-tools/run-calls`, with the tool, its arguments, the MCP
   call ID and the run's verified claims (`AgentRunIdentity`), lease token
   included. apid checks that the run is running under that lease, which is
   the check outboundd makes on every relay request, and that the version's
   policy lists the tool. It refuses any other caller like an unknown route.
   (Owner decision 2 below.)
2. **Link.** apid admits the action exactly as the RAP path does (the same
   `AdmitBrowse`, `BrowserOpen`, `ExecOpen`), and links it to
   `(run_id, call_id)` in the admitting transaction, as
   `agent_sandbox_task_calls` links a task to a thread today. A retried call
   finds its action. A task is linked in `agent_run_sandbox_task_calls`
   (step 3). A session the run drives is linked in
   `agent_run_sandbox_sessions` (step 5), with the tool that opened it; each
   action on it is a `sandbox_actions` row whose idempotency key is made
   from the call's ID, as an HTTP API action's is.
3. **Wait.** The admit route returns at once. outboundd waits for the
   action's end and reads the ended action's result. It does not hold a
   request open in apid: apid's request budget
   (`api.RequestBudgetApidDefault`, 5 s) would cut a blocking call.
   `gregale_browse` is a task session, which has no end notification today,
   so outboundd reads the task's row every `AgentCapabilityResultPollMillis`
   (rollout step 4; the run-approval wait polls the same way). The
   action-backed tools of step 5 read the action's row the same way. The
   action-end notification (ADR-20261124075005 amendment 20) is sent only
   for an action that answers a thread, and a run's action answers none, as
   an HTTP API action does not; the HTTP API's own wait polls too. So that
   a quick action answers quickly, the first read comes after an eighth of
   `AgentCapabilityResultPollMillis` and the wait doubles up to it.
4. **Answer.** outboundd returns the result as the MCP tool result, at most
   `AgentCapabilityResultMaxBytes`. The RAP path keeps its
   `AgentCallbackPayloadMaxBytes` cap and `result_url`. A gateway result
   carries no `result_url`, `screenshot_url` or `pdf_url`: each is read with
   an account credential, and a run in a VM holds none. For the same
   reason the gateway's `gregale_browser` takes no `screenshot`,
   `full_page`, `pdf` or `record`, and has no `pdf` action. The catalog
   derives that declaration from its own (`agenttools.BrowserGateway`), and
   apid refuses those arguments from a run. A result that is too large is
   shortened in the same order behind both doors.

   The gateway's `gregale_sandbox` takes no `credentials`
   (`agenttools.SandboxGateway`). They attach the account's secret group
   values to a session. An app that holds the account's credential may ask
   for that; a run in a VM reads untrusted content and holds no credential,
   so until taint ships (rollout step 6) it may not. Its exec is bounded by
   the call: `timeout_s` is at most `AgentRunToolExecTimeoutSec`, which is
   also the default, so an exec ends before the gateway's call does. A
   longer command belongs in the run's own VM. It also has no
   `checkpoint`, `list_checkpoints`, `restore` or `fork`
   (`agenttools.SandboxGatewayOmitsActions`): a checkpoint belongs to the
   RAP thread that saved it, and a run has no thread.

   The gateway's `gregale_desktop` returns the screen as a picture in the
   tool's result (owner decision, 2026-12-17): MCP image content beside the
   text, a JPEG of at most `AgentCapabilityImageMaxBytes`. A gateway tool
   that has a picture implements `ImageCapabilityTool`; the gateway leaves
   out a picture over the cap. outboundd holds no object-storage credential,
   so it reads the action's kept screenshot from apid:
   `POST /v1/agent-tools/run-screenshots`, host-to-host and authenticated by
   the run's lease like the admit route. apid serves it only for a session
   the run opened with `gregale_desktop`, scaled or cropped as the
   screenshot endpoint's `?fit` and `?crop` do, and answers anyone else
   like an unknown route. `zoom` records no action: the admit route answers
   at once with the kept screenshot's action and the region, and outboundd
   reads that region. A screenshot that cannot be read does not fail the
   action; the result says so in `screenshot_error`.

   The gateway declares `gregale_desktop` with none of its switched actions
   (`agenttools.DesktopGateway`): no `steps`, `find_text`, `choose_file`,
   `request_help` or `type_secret`, and so no `credentials`. A run is handed
   no account secret to type, and nobody is watching a run to help it. apid
   refuses them from a run.

Policy, the tool-call budget, approval and decision rows are unchanged: the
gateway's handler applies them before step 1, as it does for `web_fetch`.

### Sessions a run opens

- A session opened through the gateway belongs to the run's account and is
  linked to the run. Only that run may act on it. A property test: no
  argument a run sends can name another run's session. Another run's
  session, another tool's and one that does not exist get the same refusal.
  The HTTP API does not act on a session a run opened, as it does not on an
  agent thread's.
- A run holds at most `AgentRunToolSessionsMax` such sessions open. A
  `gregale_browse` task is not one of them: it ends with its fetch.
- When the run ends or is asked to cancel, agentd closes its sessions: its
  session sweep closes a queued one and asks a claimed one's holder to
  close it, with the outcome code `run_ended`. `make leakcheck` covers
  this: a cancelled run leaves no session, netns or cgroup.
- These sessions count against `AgentRunConcurrentPerAccount` with runs, as
  sessions do today (owner decision 1 below).
- They egress as browser sessions do today, under the session's `web`
  network mode, and not from the control-plane host. So `gregale_browse`
  does not share `web_fetch`'s reason to stay off in production
  (amendment 1, item 4 of the slice).

### Security

- **No credential enters the VM,** as before. The run names a session by an
  ID that is only valid for that run.
- **Default deny is unchanged.** A version whose policy does not name a tool
  does not see it.
- **Sensitivity.** The catalog marks `gregale_browser`, `gregale_desktop`
  and `gregale_sandbox` sensitive: each can send or submit. `web_fetch` and
  `gregale_browse` only read. Amendment 5 says what taint
  does to them; a seller who wants a person to decide every call sets the
  tool's mode to `approve`.
- **Page text is untrusted content.** It is what taint will key on.

### Limits (`pkg/api/limits.go`, proposed)

| Name | Value | Meaning |
|---|---|---|
| `AgentCapabilityResultMaxBytes` | 256 KiB | One gateway tool result; equals `SandboxTaskOutputMaxBytes`; in `limits.go` since rollout step 4 |
| `AgentCapabilityImageMaxBytes` | 1 MiB | The picture one gateway tool result may carry beside its text; equals `SandboxScreenshotMaxBytes`; in `limits.go` since rollout step 5 |
| `AgentCapabilityResultPollMillis` | 500 | How often the gateway reads an action it waits for; in `limits.go` since rollout step 4 |
| `AgentRunToolSessionsMax` | 0 / 1 / 2 / 4 | Sessions one run may hold open through tools (Free / Hobby / Pro / Scale); in `limits.go` since rollout step 5 |
| `AgentRunToolCallIDMaxBytes` | 512 | The gateway's ID of one call that apid admits; in `limits.go` since rollout step 3 |
| `AgentCapabilitySessionStartSec` | 30 s | How much longer than `SandboxTaskTimeoutSec` one call of a session-backed tool may take, for its admission, queue wait and boot; equals `SandboxStartChargeGraceSec`; in `limits.go` since the review of rollout step 5 |
| `AgentRunToolExecTimeoutSec` | 0 / 45 / 100 / 100 | The longest, and the default, `gregale_sandbox` exec of a run through the gateway; at least 15 s under `SandboxTaskTimeoutSec`; in `limits.go` since rollout step 5 |

The gateway's single one-minute `ToolTimeout` becomes a per-tool value from
the catalog. A session-backed tool takes the plan's `SandboxTaskTimeoutSec`
plus `AgentCapabilitySessionStartSec`: the task's own timer starts once its
session runs, so the call also covers apid's admission, the session's wait
in the queue and its boot. The relay's write deadline is moved for a run
whose listed tools can take longer than a minute.

### Metrics

No new metric names. `outbound_capability_calls_total{source,decision}` and
`outbound_capability_call_seconds{source}` gain the `source` value
`agent_tools`, beside `builtin`.

### Rollout

Each step is one commit behind the internal `agents` capability. Steps 1
to 5 land together in one PR (owner decision, 2026-12-17).

1. This amendment.
2. `pkg/agenttools`, with apid's RAP manifest generated from it. A golden
   test: the manifest is byte-for-byte what main serves today.
3. apid: the run-call route and the run link (one append-only migration),
   for `gregale_browse` only.
4. outboundd: `gregale_browse` as a `CapabilityTool`, behind
   `FAAS_OUTBOUND_AGENT_TOOL_BROWSE` (off). It touches VM lifecycle, so it
   needs `make test-metal` and `make leakcheck` on a native KVM host.
5. `gregale_browser`, then `gregale_sandbox`, then `gregale_desktop`, each
   with its own switch. `gregale_browser` is behind
   `FAAS_OUTBOUND_AGENT_TOOL_BROWSER` (off), with one append-only migration
   for the session link, which the other two tools share. Like step 4 it
   needs `make test-metal` and `make leakcheck` on a native KVM host.
   `gregale_sandbox` is behind `FAAS_OUTBOUND_AGENT_TOOL_SANDBOX` (off) and
   apid's existing `FAAS_AGENT_SANDBOX_TOOL`; it adds no migration.
   `gregale_desktop` is behind `FAAS_OUTBOUND_AGENT_TOOL_DESKTOP` (off) and
   apid's desktops (`FAAS_SANDBOX_DESKTOP_BASE`); it adds no migration and
   one host-to-host route for screenshots. Its screenshots reach the VM
   inline in the tool result (owner decision, 2026-12-17).
6. The hosted MCP server's `sandbox` toolset rendered from the catalog, with
   the parity test. Built as the correction below describes.
7. The preset default policy and the customer page.

**Correction found in rollout step 6, awaiting the owner's word.** The
hosted door cannot take its schemas from the catalog without changing what
its clients send. Its browser tools take Playwright MCP's refs (`e12`) and
`sandbox_id`, where `gregale_browser` takes a numbered `ref` and
`session_id`. Its desktop is two tools, a screenshot tool and an act tool,
and the screenshot tool's arguments cover the catalog's `windows`, `tree`,
`zoom` and `find_text`. Rule 3 keeps every name a client uses, and the
arguments are part of what it uses. So in this step the hosted door keeps
its own arguments, and the catalog holds what rule 3 gives it, the action
list, in `pkg/agenttools/doors.go`:

- for each door and each action of each tool, with every switch on, either
  the door's tool that runs it or the reason the door leaves it out. The
  gateway's reasons sit beside the actions its `*Gateway` declarations drop;
- `TestEveryDoorOffersOrExcludesEveryAction` (pkg/agenttools) fails an
  action that a door neither offers nor excludes, and
  `TestDoorTablesNameOnlyCatalogActions` fails a table entry for an action
  the catalog does not have;
- `TestSandboxToolsetRunsTheCatalogsActions` (pkg/mcpmanagement) fails a
  hosted tool that the table names but the sandbox toolset does not
  register.

The hosted door leaves out `gregale_browse` (a hosted client opens a browser
session and navigates it), and `gregale_browser`'s `scroll` (Playwright
MCP's snapshot covers the whole page), `back` (`browser_navigate_back` is
not offered yet) and `check` (a hosted client clicks). Its tools that have
no catalog action, such as volumes, jobs and stacks, are outside the
catalog. Giving the hosted door catalog schemas would mean new tool versions
alongside the current ones, and belongs to a later amendment.

**Rollout step 7 (owner decisions, 2026-12-21).**

- **The preset default allows `web_fetch` and `gregale_browse`.** This is
  §3's "read-only web, no data, no sensitive tools": both tools only read,
  and the catalog marks neither sensitive. Each is allowed, under a tool-call
  budget of `AgentPresetDefaultToolCalls` (100), because a seller who set no
  policy reviewed no limit.
- **Operators switch the default's tools on.** apid's
  `FAAS_AGENT_PRESET_DEFAULT_TOOLS` names the default tools that are on at
  outboundd (only those two are accepted). Empty, the starting value, means
  no default, so a run is not handed the gateway's MCP server before a tool
  is on. The setting and the budget were added in the review of this step.
- **It is stored at create, on an agent's first version only.** apid writes
  it into the first version of a preset agent created without a
  `capability_policy` (`agents.PresetDefaultPolicy`), so the seller sees it
  on the version and can replace it. An explicit `capability_policy: {}`
  stores no policy, and its runs reach only their models. An image agent
  gets no default. The default lives in apid and not in `presets.json`: the
  image contract check reads that file strictly, and release N-1 must still
  read it.
- **A later version keeps the latest version's policy** when it names none,
  so changing a prompt never adds or removes a run's tools. Agents that
  existed before this step keep their behaviour: their latest version has no
  policy, so a new version has none either. A preset version without a
  policy reads back as `capability_policy: {}`, so a copy of its body keeps
  models only, even when it is used to create a new agent.
- **The customer page is a docs page,** `docs/agent-run-tools.md`. It is
  registered in `docs/customer-pages.json` as unpublished until hosted agent
  runs reach beta.

Acceptance for step 4: a Codex preset run whose policy allows
`gregale_browse` reads a page that needs JavaScript; the call is counted
against the run's budget; cancelling the run closes the browser session.

### Owner decisions (2026-12-16)

1. **Concurrency: count tool sessions as today.** A session a run opens
   counts against `AgentRunConcurrentPerAccount` like any other, and the
   financial model does not change. On Hobby, with 2 concurrent runs and
   sessions, a run that opens a browser uses both. A per-run grant was the
   alternative; it would need the model's agreement and is not taken.
2. **Call path: HTTP, authenticated by the run's lease.** outboundd calls
   apid's listener, the path §1 already names for management tools. An
   intent row that apid picks up was the alternative; it adds a queue and a
   writer question and is not taken.

   **Correction found in rollout step 3, accepted by the owner
   (2026-12-16).** This decision first read "with outboundd's workload
   identity". outboundd has no identity of its own to present. ADR-250's
   assertions are minted by vmmd about a workload, live at most five
   minutes, and are bound to outboundd's audience, so outboundd can neither
   mint one nor forward the run's. The call is therefore authenticated by
   the run's lease token: it is host-to-host material that never reaches
   the guest, it names exactly one run, and it stops working when the run
   ends or is cancelled. A new outboundd-to-apid credential, which must be
   provisioned on every node, was the other alternative and is not taken.

   **Wait by polling, accepted by the owner (2026-12-17).** This amendment
   first had outboundd wait for the action's end on a `pg_notify` channel.
   A task session has no end notification, so `gregale_browse` reads the
   task's row every `AgentCapabilityResultPollMillis`, as the run-approval
   wait does. A trigger on `sandbox_sessions` with one more migration was
   the alternative and is not taken.

   Step 5's tools poll as well (see "Wait" above). The owner's acceptance
   was given for `gregale_browse`; for the action-backed tools it is built
   this way and awaits the owner's word.
3. **Sandbox sessions as callers are a separate step.** A harness the
   customer runs inside a sandbox session has no relay identity
   (amendment 1), so it gets no gateway. Until sessions get one, it uses the
   hosted MCP server with an agent key.
   *Built 2026-12-31 for the account's own MCP servers: ADR-20261231093237.*
4. **PR #8828 lands by family.** Each of its tool families declares its
   class in the catalog and lands as its own PR, after rollout step 2.

## Amendment 5 (2026-12-22) · Taint

This builds §4, main rollout step 6. Until now a run that read an injected
page could use any sensitive tool its policy allowed.

### What taints a run

- A result of `web_fetch`, `web_search` or `gregale_browse`.
- Any `gregale_browser` result but close's, and any `gregale_desktop` result
  but open's and close's.
- Opening a `gregale_sandbox` with `network: web`: its later output may hold
  anything it fetched. The `registries` and `none` networks do not taint.
- A run with a GitHub issue or pull request as its target. §4 names public
  repositories only; Gregale does not know a repository's visibility here,
  so every target counts.
- A run created with `input_untrusted: true`.

Taint never clears. The first source is kept in
`agent_run_capability_summaries.taint_source`.

### What taint changes

A sensitive tool's calls are told apart by action, because §4 lets a tainted
run read and think but not act:

| Tool | Still runs on its own | Follows `taint_mode` |
|---|---|---|
| `gregale_browser` | open, scroll, wait, snapshot, tab_switch, tab_close, network, console, network_body, close | every other action, any call that answers a dialog, and an open with `dialogs: accept` |
| `gregale_desktop` | open, screenshot, scroll, windows, tree, find_text, zoom, close | every other action |
| `gregale_sandbox` | open, read_file, list_files, close | every other action |

- An action missing from the middle column is treated as acting, so a new
  action is held until someone classifies it.
- open starts a fresh session with no sign-in. It can do no more than
  `gregale_browse`, which stays available. The exception, added 2026-12-25,
  is `dialogs: accept`: that session confirms whatever its pages ask. One
  opened before the run was tainted keeps its setting.
- `taint_mode: approve`, the default, holds the call as amendment 2 does,
  with `reason: taint` on the approval and its webhook. `deny` refuses it,
  also when the tool's own mode is `approve`.
- `sensitive` names more tools. A tool named there follows `taint_mode` for
  every call but a session's close, `web_fetch` included.
- The default applies to versions written before this amendment.

### Enforcement

The rule is `agenttools.CallMode`, read by two components:

1. outboundd applies it to each call. After a tainting tool has run and
   before its result is returned, outboundd commits the mark. If the write
   fails, the result is withheld, so the run never sees outside content that
   was not recorded.
2. apid applies it again before it admits a call.

A run whose sensitive calls taint can hold earns amendment 3's deadline
credit. `agent_run_tainted_total` counts runs tainted by a tool result.

### Limits of the guardrail

- A tainted run can still put data in a URL it fetches or opens. A seller
  who must prevent that names those tools in `sensitive`.
- The run's own microVM is outside the gateway. What a harness downloads
  there does not taint the run.
- Workflow and `gregale_run` runs are tainted by their GitHub target or
  their tools, not by the input their caller passed.
- Connections and customer MCP servers (§4) are not tools of the gateway
  yet. They must taint when they become ones.

### Release order

The migration goes first. apid and outboundd may follow in either order:
`gregale_browser`, `gregale_sandbox` and `gregale_desktop` stay switched off
at outboundd until both run this release.

## Amendment 6 (2026-12-24, proposed) · Large results

### Problem

A result may be 256 KiB (`AgentCapabilityResultMaxBytes`), or 1 MiB from a
page or a connection. A harness sends its whole conversation with every
model call, so the run pays for that result again on each later call, and it
can fill the model's context.

### Decision

1. **Shorten.** A result over `AgentToolResultInlineMaxBytes` (16 KiB) is
   kept. The run gets its first 4 KiB, its last 1 KiB, its size and an ID.
2. **Read.** `gregale_read_result` returns a part of the result from an
   offset, or the places that contain a query. The run is offered it with any
   tool whose results are kept. No policy names it: it returns only what an
   allowed call already returned.
3. **Whole results.** `gregale_browser` and `gregale_desktop` are not
   shortened. Their result is the state the next action works on.
4. **Memory only.** outboundd holds kept results in its own memory, at most
   64 MiB in all and 16 MiB for one account, for at most two hours. The oldest
   are dropped first, the account's own before anyone else's. Nothing is
   written to Postgres, so a version that does not record content still
   leaves none at rest. After a restart or an eviction the run is told that
   the result is gone, and not to repeat a call that changes something.
5. **Access.** A result is read only by the run that got it, and every request
   rechecks the run's lease, so a finished run reads nothing.
6. **Accounting.** A read is not counted against the tool-call budget. One
   result can be read 128 times (`AgentToolResultReadsMax`).

Taint is unchanged: the mark is committed before a result is kept, so
reading it back shows the run nothing it was not already marked for. The
timeline records the whole result for a version with `record_content`.

### Alternatives

- **A Postgres table.** It survives a restart, but it writes customer data that
  nobody opted into recording, and that data would reach the backups. If a
  second outboundd ever serves the relay, a run must stay on one of them or
  this choice is revisited.
- **A file in the run's microVM.** The gateway has no way to write there.

### Rollout

`FAAS_OUTBOUND_AGENT_LARGE_RESULTS=1` on outboundd, from the Ansible variable
`faas_agent_large_results`, off by default. Turn it on after a run with a
real model has read a kept result. Turning it off returns whole results again;
runs in progress lose the read tool.

`outbound_capability_large_results_total{event}` counts results kept,
evicted, read and missing. `outbound_capability_large_result_bytes_total`
counts the bytes left out of answers.
