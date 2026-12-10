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
  this change; a consent page entry can follow.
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
