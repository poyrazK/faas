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
| `gregale_run_sandbox_command` | `POST …/exec` with foreground ≤ 60 s or `background: true`, optional process tree `limits` and optional background `idempotency_key` to recover a retained handle on retry |
| `gregale_wait_sandbox_service` | `POST …/exec/{handle}/ready` (writes enabled, TCP connect or HTTP GET on guest loopback) |
| `gregale_list_sandbox_services`, `gregale_get_sandbox_service` | `GET …/services`, `GET …/services/{name}` (read-only) |
| `gregale_list_sandbox_events` | `GET …/events` (read-only background command and service activity with replay, filters and optional long polling) |
| `gregale_start_sandbox_service` | `PUT …/services/{name}` with a command, optional process tree `limits`, startup `readiness`, ongoing `health_check`, bounded `restart_policy` and `restart_on_edit` paths |
| `gregale_stop_sandbox_service`, `gregale_restart_sandbox_service` | `POST …/services/{name}/stop`, `POST …/services/{name}/restart` |
| `gregale_delete_sandbox_service` | `DELETE …/services/{name}` stops the service and forgets its definition |
| `gregale_start_sandbox_stack` | `PUT …/stack` validates up to eight named services and their dependencies, then starts the stack in the guest |
| `gregale_get_sandbox_stack` | `GET …/stack` reads service states, startup times, attempts and unmet dependencies |
| `gregale_wait_sandbox_stack` | `GET …/stack/wait` waits up to 60 seconds for startup and reports `wait_outcome` (read-only) |
| `gregale_retry_sandbox_stack` | `POST …/stack/retry` retries a selected branch or all failures with optional `idempotency_key` and `wait_ms` (writes enabled) |
| `gregale_stop_sandbox_stack` | `DELETE …/stack` cancels pending launches and removes services in reverse dependency order |
| `gregale_get_sandbox_command_stats` | `GET …/exec/{handle}/stats` (read-only status, final usage, termination reason and available cgroup diagnostics without argv or logs, with optional `live: true` for one sample of the running process group) |
| `gregale_list_sandbox_commands`, `gregale_get_sandbox_command`, `gregale_kill_sandbox_command` | `GET …/exec`, `GET …/exec/{handle}` (offset paging, `wait_seconds` translated to `wait_ms` with `wait_for` set to `exit` by default or `output`), `DELETE …/exec/{handle}` |
| `gregale_run_sandbox_code` | `POST …/code` |
| `gregale_read_sandbox_file`, `gregale_write_sandbox_file`, `gregale_list_sandbox_files`, `gregale_remove_sandbox_file` | `GET`/`PUT …/files`, `GET …/files:range`, `GET …/files:list`, `POST …/files:remove` |
| `gregale_search_sandbox_files` | `POST …/files:search` (read-only) |
| `gregale_edit_sandbox_file` | `POST …/files:edit` (writes enabled, including previews) |
| `gregale_edit_sandbox_files` | `POST …/workspace:apply` previews or applies guarded changes across up to 32 paths and reports rollback outcomes (writes enabled, including previews) |
| `gregale_create_sandbox_edit_plan` | `POST …/workspace:plan` previews edits and returns a session-scoped plan with hashes for apply (writes enabled) |
| `gregale_undo_sandbox_workspace_edits` | `POST …/workspace:undo` previews or reverses one complete apply with a retained baseline (writes enabled, including previews) |
| `gregale_create_sandbox_workspace_baseline` | `POST …/workspace:baseline` (writes enabled) |
| `gregale_diff_sandbox_workspace` | `POST …/workspace:diff` (read-only) |
| `gregale_restore_sandbox_workspace_file` | `POST …/workspace:restore` (writes enabled, including previews) |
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

With `offset` or `tail: true` the read tool uses the
[workspace range endpoint](20261027090013-sandbox-sessions.md#reading-part-of-a-file-amendment-2026-12-16).
Omitting both keeps prefix reads available on older sessions. The
`next_offset` cursor counts the original bytes returned. When a page
ends inside a UTF-8 character, the tool leaves that character for the next
page if the preceding bytes form nonempty text. If even the first
character does not fit, the page uses base64 and still advances.

The read-only search tool uses the same
[workspace search limits](20261027090013-sandbox-sessions.md#searching-the-workspace)
as the gateway. It returns paths and short previews as untrusted data.
Agents can use a match's byte offset for a follow-up range read.

The [edit tool](20261027090013-sandbox-sessions.md#atomic-file-edits)
requires writes enabled even for `dry_run`. It returns match count,
byte sizes, hashes and the path without exposing file contents. Pass
the preview's `before_sha256` as `expected_sha256` to detect changes.

[Workspace comparisons](20261027090013-sandbox-sessions.md#workspace-change-tracking)
use a single guest-memory baseline per session. Creating one replaces
the previous baseline and requires writes enabled. A comparison leaves
it unchanged. Patches require both `retain_text` on capture and
`include_patches` on comparison. Treat paths and patch text as untrusted.

[Restoring a file](20261027090013-sandbox-sessions.md#restoring-a-workspace-file)
requires writes enabled, including for `dry_run`. A restore preview
shows the change from current to retained text. Replacing an existing
file requires its current hash. Recreating a missing file requires
`expected_missing`. The server forwards one operation to the guest.

For a [workspace edit plan](20261027090013-sandbox-sessions.md#workspace-edit-plans),
send `edits` or `changes` to `gregale_create_sandbox_edit_plan`.
Use [changes](20261027090013-sandbox-sessions.md#creating-renaming-and-deleting-files)
to mix create, edit, rename and delete operations. Both rename paths count
against the limit. Review the preview.
Pass its `plan` and the same ordered input to `gregale_edit_sandbox_files`
in the same session within ten minutes. A planned write automatically
uses the plan ID for retries unless a key is supplied.

For [batch undo](20261027090013-sandbox-sessions.md#undoing-a-workspace-apply),
capture a baseline with `retain_text` before editing and pass `require_undo`
when planning or submitting direct edits. Save the complete applied receipt. Pass it
as `receipt` to `gregale_undo_sandbox_workspace_edits` in the same session.
Review `dry_run` first. If a file changed, the entire undo is rejected.

For [workspace-triggered service restarts](20261027090013-sandbox-sessions.md#restarting-services-after-workspace-edits),
set `restart_on_edit` on the service or stack member. A successful apply or
undo reports `service_restarts`. Keep that field when submitting an undo
receipt. To [verify replacements](20261027090013-sandbox-sessions.md#verifying-workspace-restarts),
set `wait_services_ms` on the write (1–60000 ms) and check
`service_verification.outcome` separately from `state`. A timeout preserves
the applied files and their receipt. For ordinary verification, retry with the same
key or plan while the receipt is retained. Inspect `edit_restart_history`
with `gregale_get_sandbox_service` for the corresponding `restart_id`.

For [automatic rollback](20261027090013-sandbox-sessions.md#automatic-rollback-on-startup-failure),
capture retained originals and set `rollback_on_failure: true` with
`wait_services_ms` on `gregale_edit_sandbox_files`. Use `require_undo`
when planning. A confirmed startup failure can trigger one guarded undo.
Inspect the original `service_verification` and the separate
`service_rollback` result. A keyed replay returns the saved decision.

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

## Amendment (2026-12-23): one-off code runs

An agent that only needs to compute something had to start a session, run a
command and close it. Two tools now use disposable runs (ADR-171) instead:
`gregale_run_code` submits one source file and waits up to 45 seconds, and
`gregale_get_code_run` reads a run by ID.

- They are in the `sandbox` toolset under the `disposable-runs` capability,
  not `agents`: the two features are released separately.
- Both are listed only on account-wide connections with writes. A
  `sandboxes:write` key cannot call the executions routes.
- Once a run is admitted, a failed read or a closed wait answers with the
  pending run and its ID, not an error, so an agent does not submit it twice.
  An optional `request_id` becomes the idempotency key.
- Closed-world: a run has no network.
