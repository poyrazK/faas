# ADR-20261128213000: Sandbox session tools in the management MCP

Date: 2026-11-28
Status: Accepted
Amends: ADR-20261026152009 (adds the `sandbox` toolset)
Builds on: ADR-20261027090013 (sandbox sessions), ADR-20261122132055
(persistent sessions)

## Context

Sandbox sessions have a full API (control plane in apid, data plane in
gatewayd-internal), E2B-compatible shims and an Agents SDK client, but the
management MCP server had no sandbox tools. An agent connected to Gregale over
MCP, which is how most agents reach Gregale, could not start a session or run
anything in one.

The owner chose on 2026-11-28:

- **Scope:** core, persistent and code: create, list, read, update and close
  sessions; foreground and background commands with output reads and kill;
  file read, write, list and remove; ports; pause, resume and fork; Python
  code cells.
- **Approval:** tools act directly within plan limits. Only a public port
  asks the user first.
- **Catalog:** a new opt-in `sandbox` toolset.
- **Consent:** the existing deploy-write authority the `/v1/sandboxes` routes
  already require. No new scope or migration.

## Decision

### 1. Tools

| Tool | Route |
|---|---|
| `gregale_list_sandboxes`, `gregale_get_sandbox` | `GET /v1/sandboxes`, `GET /v1/sandboxes/{id}` (`wait_seconds` polls until ready) |
| `gregale_create_sandbox` | `POST /v1/sandboxes`, then waits up to 20 s for ready |
| `gregale_update_sandbox`, `gregale_close_sandbox` | `PATCH`, `DELETE /v1/sandboxes/{id}` |
| `gregale_pause_sandbox`, `gregale_resume_sandbox`, `gregale_fork_sandbox` | `POST …/pause`, `…/resume` (waits for ready), `…/fork` |
| `gregale_run_sandbox_command` | `POST …/exec`; foreground ≤ 60 s or `background: true` |
| `gregale_list_sandbox_commands`, `gregale_get_sandbox_command`, `gregale_kill_sandbox_command` | `GET …/exec`, `GET …/exec/{handle}` (offset paging, `wait_seconds`), `DELETE …/exec/{handle}` |
| `gregale_run_sandbox_code` | `POST …/code` |
| `gregale_read_sandbox_file`, `gregale_write_sandbox_file`, `gregale_list_sandbox_files`, `gregale_remove_sandbox_file` | `GET`/`PUT …/files`, `GET …/files:list`, `POST …/files:remove` |
| `gregale_list_sandbox_ports`, `gregale_expose_sandbox_port`, `gregale_close_sandbox_port` | `GET`/`POST …/ports`, `DELETE …/ports/{port}` |

Left out on purpose: browser sessions and actions (other work owns them),
image registry credentials (no credentials pass through MCP), templates,
snapshots, egress policy, session env and terminals. They can follow in later
batches.

### 2. Bounds

Every result stays under the server's 128 KiB bound: foreground output
≤ 96 KiB (default 32 KiB), background output pages ≤ 48 KiB per stream,
file reads ≤ 64 KiB (text, or base64 for other bytes), writes ≤ 256 KiB,
file lists ≤ 500 entries, and code result values over 16 KiB are replaced by
a note to save them to a file. Foreground commands and code cells run for at
most 60 s, inside an 80 s tool timeout; the data-plane client allows 90 s
before giving up on the response. Longer work runs in the background.

### 3. Session tokens

Data-plane calls need the session token that `GET /v1/sandboxes/{id}`
mints. The server reads it, caches it per session until 20 s before it
expires, and never returns it in a result. A session that is not ready is
answered before any data-plane call: `sandbox_not_ready` (read again with
`wait_seconds`), `sandbox_paused` (resume first) or `sandbox_ended`. A
data-plane not-found drops the cached token and answers
`sandbox_unreachable`. This replaces the bare 404 a paused session's
data-plane call gives on the API today.

A private port's preview token is returned. It covers one port, expires
within `SandboxPreviewTokenTTLSec`, and is what opens the URL. Port lists
leave it out.

### 4. Who gets the tools

Sessions belong to the account. The tools are registered only when:

- the connection has no app consent (`AllowedApps`) and no organization; and
- a hosted OAuth grant has writes and account-wide default-environment write
  consent (the session routes require deploy-write even for reads).

Read tools are listed on read-only local connections; write tools need
`--allow-writes`. All tools are under the `agents` product capability, so
`HideUnavailableCapabilities` leaves them out while sandboxes are off for the
account. apid still checks scopes, plan limits and the capability on every
call.

### 5. Public ports ask the user

The approval gate (ADR-20261104140058) classifies routes, not bodies, so it
cannot tell a public port from a private one. `gregale_expose_sandbox_port`
with `visibility: public` sends a form input request (SEP-2322; older protocol
versions get an SDK-driven elicitation) asking the user to confirm. The
request state names the session and port, so a retry for another port is
asked again, and no server state is kept (hosted transports can be
stateless). A declined request answers `public_port_declined`; a client that
cannot show forms answers `public_port_needs_user` and suggests a private
port.

### 6. Hints

Open-world: `gregale_run_sandbox_command`, `gregale_run_sandbox_code` and
`gregale_expose_sandbox_port`. Idempotent: close, kill, close port, remove,
write and update.

## Consequences

- An MCP-connected agent can use a Gregale sandbox end to end without the SDK.
- The `pkg/api` client gains `CreateSandbox`, `UpdateSandbox`, port calls and
  session-token data-plane calls. `client_sandboxes.go` is identical to the
  file in PR #8208, so the two branches merge cleanly.
- Persistent sessions, forks and the code interpreter are still dark on the
  API side; their tools answer the API's refusal until those are on.
