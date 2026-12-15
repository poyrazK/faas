# ADR-20261211105719 · Keyless CI agents: GitHub Actions OIDC for agent connections

- **Status:** proposed (owner decisions 2026-12-11).
- **Date:** 2026-12-11
- **Extends:** ADR-20261109121411 §8 (`mcp connect --ci`), ADR-101 (OIDC
  exchange), ADR-20261029085359 (hosted MCP agent keys).

## Context

`gregale mcp connect --ci` sets up an agent that runs in GitHub Actions. It
mints an agent key and stores it as the repository secret
`GREGALE_AGENT_KEY`. The key lives as long as any key, so a leaked secret, a
log that echoes it or a compromised action can use it until it expires or a
person revokes it. Every repository that runs an agent holds one.

Deploys from CI no longer need a stored secret: `POST /v1/auth/oidc/exchange`
(ADR-101) trades a GitHub Actions OIDC token for a five-minute `fp_oidc_`
bearer. That bearer has fixed deploy, preview or log scopes. It is not an
agent: it has no approvals, no budget, no activity log, no toolsets, and the
hosted MCP server refuses it.

## Decision

### 1. A keyless connection is an agent key nobody holds (owner decision 1)

`mcp connect --ci` still creates one agent key per repository, with the
scopes, approvals and label it has today (`ci-<owner>-<name>`). The CLI then
attaches a GitHub Actions trust to it and discards the plaintext; it stores no
secret. The key stays the connection: its scopes, toolsets, approval
categories, budget (ADR-20261209153953), activity log and sandbox attribution
apply to every run. Revoking it (`gregale mcp connection revoke`, `key
delete`) stops every run at its next request and closes its sandboxes, as for
any agent key.

`PUT /v1/agent-connections/{id}/github-actions` attaches the trust (admin
scope and MFA, like the connection's other settings; audited as
`agent_connection.github_actions_trusted`). The key must be the caller's,
usable, and an agent key connection (`agent` scope, not an app agent or a
hosted MCP sign-in). One trust per key; a second call replaces it. Deleting the
key deletes the trust (`ON DELETE CASCADE`).

### 2. What a run must prove (owner decision 3)

The trust pins, and the exchange requires as exact claims of the GitHub
Actions token (issuer `https://token.actions.githubusercontent.com`,
audience `gregale`, RS256):

| Claim | Pinned to |
|---|---|
| `repository_id`, `repository_owner_id` | the repository's immutable IDs at connect time (a recreated repository under the same name does not match) |
| `workflow_ref` | `<owner>/<name>/.github/workflows/gregale-agent.yml@<ref>`, the workflow connect wrote |
| `ref` | the branch connect was run for (`--branch`, default the repository's default branch) |

A token whose `event_name` is `pull_request` or `pull_request_target` is
refused even if the claims match. Another workflow, another branch or a fork
needs its own connect.

Gregale does not check that the account owns the repository, as PyPI and npm
trusted publishing do not: the trust only lets that repository's workflow act
as this account's key. It never lets anyone else's key act in that
repository.

### 3. The exchange and the run token (owner decision 2)

The workflow sends its OIDC token to the existing exchange with
`capability: "agent"` and `connection: <key id>`. The key ID is not secret;
the workflow file carries it. apid verifies the token against the
connection's trust and mints an `fp_run_` token. Its row in
`oidc_exchanged_tokens` names the key (`agent_key_id`). The prefix is not
`fp_oidc_`, so an apid that predates run tokens (N-1 during a rollout, or after
a rollback) never matches one: it refuses it rather than treating it as an
account-wide OIDC bearer.

- **Lifetime:** one hour from the exchange (`AgentRunTokenTTL`). It is not
  cut to the GitHub token's own `exp`. GitHub's token lasts minutes and only
  proves the run at the exchange, as AWS and GCP federation treat it. A run
  longer than an hour exchanges again; the generated workflow's job timeout
  is 30 minutes.
- **Authentication:** apid's auth middleware resolves the bearer to its key
  and treats the request exactly as that key's: the key's revocation and
  expiry, project limits, approvals, budget charge and activity record all
  apply. The token adds nothing and is never broader than the key.
- **Audit:** `auth.agent_run_token.exchanged` records the key ID, repository,
  run ID, run attempt, commit, event and workflow ref.

The hosted MCP server takes the bearer like a key, because it verifies every
bearer through apid.

### 4. Rollout (owner decision 4)

- **Default:** `mcp connect --ci` is keyless. It writes the workflow with
  `permissions: id-token: write` and an exchange step, and stores no secret.
- **`--key`** keeps the stored-secret flow unchanged.
- **Existing setups:** their `GREGALE_AGENT_KEY` secrets keep working.
- **`--force` on a repository with the secret** switches it to keyless:
  - it connects keyless;
  - it deletes the `GREGALE_AGENT_KEY` secret;
  - it revokes the other active keys labelled `ci-<owner>-<name>`.
- **An apid without the trust route** (404 or 405): the CLI revokes the key
  it just minted and tells the person to rerun with `--key`.

## Consequences

- No CI repository holds a Gregale credential that outlives one hour.
- A leaked run token is an agent key for at most an hour; revoking the
  connection ends it at once.
- Runs on other branches need their own connection, which is extra setup for
  teams that run agents from feature branches.
- The connection key still has the default key lifetime, so a keyless
  connection must be reconnected when the key expires, as a stored key must.

## Not in this ADR

- Other CI providers (GitLab, CircleCI): the trust table is GitHub-only for now.
- A run revoking its token at job end.
- Showing the trust in `mcp connection list`.

## Amendment 1 (2026-12-11): a run narrows its token's scopes

A run token gets all of its connection's scopes, so a job that only runs
sandboxes can still deploy. The exchange now takes an optional `scopes` list
with the `agent` capability.

- **Validation at exchange:** each listed scope must be one the connection's
  key has. Anything else is a 400 naming the connection's scopes, so a run
  can never widen its connection. At most `AgentRunScopesMax` (64) entries.
  `scopes` with any other capability is a 400.
- **Always kept:** `agent` and `apps:read`, when the key has them. They make
  the key an agent connection, and the MCP tools start with reads.
- **Storage:** `oidc_exchanged_tokens.agent_scopes text[]`, nullable. NULL
  keeps the key's scopes, as every run token before this amendment does.
- **At each request:** the store gives the principal the key's current scopes
  that are also in `agent_scopes`. A scope the key loses after the exchange is
  lost to the run; a scope it gains is not gained.
- **Response and audit:** the exchange's `scopes` and the
  `auth.agent_run_token.exchanged` event list the scopes the token got.
- **Workflow:** `mcp connect --ci` writes `GREGALE_RUN_SCOPES: ""` into the
  job's env. The exchange step sends it as `scopes` when it is set.
- **Deferred work:** narrowing governs the requests a run makes. Work a request
  starts and Gregale finishes later (a scheduled release, an approved request)
  re-checks the key's liveness and the account's standing, as for any key, not
  the run's scopes.
- **Skew:** the previous release writes NULL (all of the key's scopes) and
  never reads the column.

## Amendment 2 (2026-12-12): activity names the run

Every keyless run acts as its connection's key, so the connection's activity
log cannot tell one run from another: the run's identity is only in the
exchange's audit event. Owner decisions, all recommended options:

- **What a row shows:** the full run identity, from the verified OIDC claims:
  repository, workflow (`workflow_ref`), ref, commit SHA, run ID and attempt,
  and a link to the run (`https://github.com/<repo>/actions/runs/<id>/attempts/<n>`).
- **Storage:** once, on the run token. The exchange writes the identity to
  `oidc_exchanged_tokens.agent_run jsonb`; an activity row written for a
  request made with a run token records `agent_activity.run_token_id`. Reads
  join the two. One token is one run attempt; re-exchanging for a long run
  adds a token with the same run ID.
- **Surface:** each activity entry has a `run` object when a run made it.
  `?run=<run id>` (and `gregale mcp connection activity --run <run id>`) lists
  one run's requests, every attempt and token included. The CLI table gains a
  RUN column (`<run id>/<attempt>`) and prints the link under the row.
- **Scope:** activity rows only. Sandboxes, deploys and other resources a run
  creates do not record the run; each write that created one is in the
  activity log with its run.
- **Retention:** activity keeps its 7 days (`AgentActivityRetention`). A run
  token row outlives the activity that points at it; if it is gone, the entry
  has no `run`.
- **Skew:** both columns are new and nullable. The previous release writes
  neither and never reads them; its rows have no `run`.
