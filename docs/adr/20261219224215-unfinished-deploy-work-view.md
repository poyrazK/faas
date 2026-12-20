# ADR-20261219224215: One view of unfinished deploy work

- Status: Proposed
- Date: 2026-12-19
- Related: ADR-20261218222848 (first Git deploy), #8960 (resume and promote),
  `gregale resume`, `gregale_context`

## Context

A person or agent that reconnects in the middle of a deploy has to know which
flow it was in before it can find its place. Each flow has its own list:

- first Git previews: `GET /v1/first-git-previews`, `gregale resume`,
  `gregale_list_first_git_previews`;
- local first deploys: a run file on the CLI's disk, `gregale start --resume`;
- releases still building or rolling out: `GET /v1/deployments` per app;
- deployment promotions: `GET /v1/apps/{slug}/deployment-promotions/{id}`,
  reachable only with the attempt ID.

An agent that lost its context (a new session, a compacted conversation) has
no single question to ask. It guesses a tool, often the wrong one, or starts
a new deploy beside the one already waiting for it.

## Decision

1. **Scope: deploy flows.** The view lists unfinished first Git previews
   (review not applied, deployment not verified, production staged but not
   activated, activation pending), releases still building or rolling out,
   and deployment promotions still in progress. Other resumable work (env and
   config plans, job runs, restores, sandbox syncs, workflows) can join later
   as new kinds without changing the contract.

2. **One apid endpoint: `GET /v1/unfinished`.** apid assembles the list from
   the same state each flow's own handler reads, so every rule about what is
   "unfinished" and what comes next lives in one place. Each item carries
   `kind`, its exact identifiers (`operation_id`, `deployment_id`,
   `attempt_id`, `app`), `status`, `updated_at`, a one-line `summary`, and
   `next`: a stable `action` enum (`review`, `apply`, `verify`,
   `stage_production`, `activate_production`, `promote`, `wait`, `inspect`) with the
   identifiers it needs. The API names actions, never CLI commands or MCP
   tool names: each client maps an action to its own command or tool.
   - Newest first, at most 50 items, `truncated` when there are more.
   - Read scope only. Items are filtered by the caller's access exactly as
     each flow's own read route is (agent keys see only their apps).
   - Reading never wakes an app or probes a deployment; verification stays
     an explicit action.
   - Items past their flow's own expiry (a review past its TTL, a release in
     a terminal state) are not listed.

3. **Surfaces.**
   - **CLI:** `gregale resume` with no arguments lists everything: server
     items plus the local first-deploy runs saved on this machine, which
     apid cannot see until a deployment is accepted. Interactive runs ask
     which one to continue and run its next step; `--json` prints the list.
     `gregale resume URL` keeps its current meaning.
   - **MCP:** `gregale_context compact=true` gains `unfinished`: up to ten
     items, each with its next step mapped to a listed tool and arguments in
     the `recovery` shape, plus `unfinished_truncated`. Agents call
     `gregale_context` first on reconnect, so no new core tool is needed
     (the core catalog is at its size budget).
   - The dashboard can read the same endpoint; that is out of scope here.

## Consequences

- One new read route, additive API types, regenerated SDKs. No new table:
  every kind is read from state the flows already keep.
- `gregale_context` compact makes one more API call. It is bounded (50 items
  server side, ten passed to the agent) and skipped when the connection
  lacks read scope.
- A new kind needs a server rule, an action mapping in the CLI and MCP, and
  a test that the listed next step resumes the exact operation.

## Delivery

1. API types, `GET /v1/unfinished` with first Git previews and in-flight
   releases, OpenAPI and SDK.
2. Deployment promotions and zero-traffic production stages. A promotion is
   accepted in one request (its receipt exists only once accepted), so what
   is unfinished is the release it leaves behind: a live deployment that was
   never promoted and still serves, staged at an explicit 0% or split below
   100% (`promote`, approval required), or in a safe-deploy rollout
   (`rollout_state = rolling_out`, `wait`). The `pending` rollout state is
   stamped on every deployment and means nothing here. In a split only the
   newest deployment of an app is listed, and a stage that a first Git
   preview item is already staging or activating is not listed twice.
3. `gregale resume` with no arguments (server items plus local runs).
4. `gregale_context` `unfinished`.
5. Docs and a journey: interrupt a first Git deploy, reconnect, resume from
   the list.
