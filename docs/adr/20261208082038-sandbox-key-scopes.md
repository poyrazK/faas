# ADR-20261208082038 · Sandbox key scopes: `sandboxes:read` and `sandboxes:write`

- **Status:** accepted (owner decisions, 2026-12-08: shape "read + write", coverage "sessions + account kit", compatibility "additive", headless keys "derive from toolsets")
- **Date:** 2026-12-08
- **Builds on:** ADR-034 (scoped API keys), ADR-20261029085359 (agent keys),
  ADR-20261027090013 (sandbox sessions), ADR-20261128213000 (MCP sandbox
  tools).

## Context

Every sandbox write route requires `ScopesDeployWriteSurface`
(`admin` or `deploy:write`), and every sandbox read route requires
`ScopesReadSurface` (`admin` or `apps:read`). A key that only needs a
computer must therefore carry `deploy:write`, which also deploys, promotes,
rolls back and scales every app on the account.

Headless agents hit this first. `gregale mcp connect --headless` and `--ci`
mint `agent` + `deploy:write` whatever toolsets the agent lists, and the MCP
server registers its sandbox write tools only for a connection whose key
carries `deploy:write`. An agent set up only to run code in a sandbox holds
the account's deploy authority.

## Decision

### 1. Two scopes

- `sandboxes:read` reads sessions and their account kit.
- `sandboxes:write` creates, drives and closes sessions and manages their
  kit. It includes `sandboxes:read`, as `runs:write` includes `runs:read`.

Both join `api.validScopes` and the `api_keys` scope vocabulary
(`api_keys_scopes_vocab_v8_chk`, replacing v7 online).

### 2. Coverage

The routes move to two new surfaces:

- `ScopesSandboxesReadSurface` = `admin`, `apps:read`, `sandboxes:read`,
  `sandboxes:write`.
- `ScopesSandboxesWriteSurface` = `admin`, `deploy:write`, `sandboxes:write`.

They cover `/v1/sandboxes` and everything under it (actions, ports, file
links, live view, recordings, pause, resume, fork, batch create), and the
account kit: `/v1/sandbox-storage`, `/v1/sandbox-snapshots`,
`/v1/browser-profiles`, `/v1/desktop-profiles`, an organization's browser
profiles, `/v1/browser-recordings`, `/v1/sandbox-egress-proxies`,
`/v1/sandbox-egress-policy` and `/v1/sandbox-browser-challenge-channels`.
Disposable sandbox jobs are sessions too: `/v1/sandbox-jobs`, a session's
repository checkout and the workspace source upload under
`/v1/sandbox-snapshots/source` sit on the same surfaces. A job's secrets
(`/v1/sandbox-job-secrets`) stay on the secrets write surface, and every
job and checkout route still needs an account-wide key. Each route keeps whether it is a read or a write today: a route that mints a
data-plane or preview token (`GET /v1/sandboxes/{id}`, `GET .../ports/{port}`)
stays on the write surface.

Templates are read on the sandbox read surface, so a sandbox key can list and
use them. Creating or deleting a template stays on `ScopesDeployWriteSurface`:
a template is built from an app's deployment.

A session linked to an app (a CLI app session, or one from a template or
snapshot that reads an app) still needs the caller's app read access
(`CanAccessLinkedApp`): the new scopes grant no app access of their own.

### 3. Additive

`deploy:write` and `apps:read` stay in the surfaces. Every existing key, CLI
login and MCP connection keeps the access it has.

### 4. MCP

An agent-key MCP connection registers the sandbox write tools when its key
carries `deploy:write` or `sandboxes:write`. `AllowWrites`, which gates
releases and other app writes, still needs `deploy:write`.

### 5. Headless and CI keys follow their toolsets

`mcp connect --headless` and `--ci` mint `agent` plus:

- `deploy:write` when any selected toolset other than `sandbox` is listed
  (the default `core` included, so today's keys do not change);
- `sandboxes:write` alone when `sandbox` is the only toolset.

`--scopes` still overrides for `--ci`. Agent keys always carry `apps:read`
(ADR-20261029085359), so a sandbox-only agent key is `agent`, `apps:read`
and `sandboxes:write`.

## Consequences

- A headless agent that only needs a computer no longer holds deploy
  authority.
- MCP browser sign-in (`MCPGrantableScopes`) does not offer the new scopes in
  this change; amendment 2 adds `sandboxes:write` to it.
- Removing `deploy:write` from the sandbox surfaces would need its own
  deprecation release; it is not planned.

## Amendment 1 (2026-12-10): headless default stays `core`, with a hint

Owner decision 2026-12-10 ("opt-in + hint"). Headless agents could not find
sandboxes, because `--headless` and `--ci` default to the `core` toolset. The
default does not change: adding the sandbox tools to every headless agent would
widen what an unattended key does without anyone choosing it. Instead, when the
selected toolsets include neither `sandbox` nor `all`,
`gregale mcp connect --headless` prints a hint (and returns it as
`sandbox_hint` in JSON) and `--ci` adds it to its next steps. The hint names
the rerun with the selected toolsets plus `sandbox` and says that
`--toolsets sandbox` alone mints a key that cannot deploy.

## Amendment 2 (2026-12-10): browser sign-in can grant `sandboxes:write`

Owner decision 2026-12-10. A person connecting an agent through MCP browser
sign-in could give it sandboxes only together with deploy access. Now:

- `sandboxes:write` is a grantable hosted MCP scope (`MCPGrantableScopes`) and
  takes bit 8 of the sign-in code's scopes (`MCPCodeScopes`, after
  `approvals:connect` at bit 7). The two-digit `MC2` field holds 8 bits, so a
  code with bit 8 or higher uses a three-digit form, `MC3` + three hex digits
  + 64 hex digits; the prefix stays part of the code's hash, so the scope set
  cannot be changed. One- and two-digit codes are unchanged.
- The consent page's optional access offers "Start sandboxes", unticked
  (sandboxes stay opt-in, as in amendment 1, an exception to the
  every-permission-ticked rule of ADR-20261127160000 §6). It may accompany a
  connection without deploy access; such a connection lists the sandbox write
  tools and nothing that deploys. With deploy access it adds nothing new:
  `deploy:write` already reaches the sandbox routes.
- An organization's agent policy may list `sandboxes:write`. A policy that
  allows `deploy:write` allows it too, so policies saved before it existed
  keep their sandbox writes; a policy without `deploy:write` can now allow
  sandboxes alone.
- `org_agent_policies.allowed_scopes` gets a wider CHECK covering every
  grantable scope. The original CHECK allowed only `deploy:write`,
  `secrets:request`, `storage:manage` and `postgres:manage`, so saving a
  policy that listed `env:write`, `usage:read` or `data:read` failed on
  Postgres; the replacement fixes that too.

Compatibility: an N-1 apid refuses an `MC3` code request with 400; the
hosted bridge then signs in without the sandbox capability, and the review
page does not list it. While apid replicas of N and N-1 both serve, an `MC3`
code minted on N and approved or exchanged on N-1 fails as an invalid code;
the person starts the connection again. The window lasts one apid rollout
and only affects people who ticked sandboxes. In the same window, an
organization's default policy read from apid N lists `sandboxes:write`; a
client that saves that list back to an N-1 replica gets 400 for the unknown
scope and saves again after the rollout. Codes without the sandbox
capability are unchanged.
