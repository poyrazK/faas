# ADR-20261207200000 · gregale_sandbox: commands and files for stateless agents

- **Status:** proposed (owner decisions, 2026-12-07: operations "exec + files", boot "presets + templates + images", exec time "per-plan cap, foreground only", ownership "the opening thread only")
- **Date:** 2026-12-07
- **Builds on:** ADR-20261030125501 (stateless agents and their RAP toolset),
  ADR-20261117065818 (gregale_browser: sessions driven by `sandbox_actions`
  rows), ADR-20261124075005 amendment 4 (gregale_desktop on the same rows),
  ADR-20261027090013 (sandbox sessions and the guest's sandbox protocol).

## Context

A stateless agent gets its platform tools from the `gregale` RAP toolset:
`gregale_sleep`, `gregale_run`, `gregale_github_subscribe`, `gregale_browse`,
`gregale_browser`, `gregale_desktop`, `gregale_pipeline` and `gregale_task`. It can
browse and drive a desktop, but it cannot run a command or touch a file in a
sandbox. Its only path to a shell is `gregale_run`, which boots a whole agent
harness in its own microVM. The model already lives in the app; it needs a
computer, not a second agent.

Sandbox sessions already run commands and move files for HTTP callers
(`/v1/sandboxes/{id}/...` through the data plane) and for MCP clients
(ADR-20261128213000). Neither fits a stateless agent. The data plane answers on
the request, but a RAP tool answers through the thread's callback URL. And the
session token must not reach the model.

## Decision

### 1. One tool, `gregale_sandbox`, one action per call

Actions: `open`, `exec`, `read_file`, `write_file`, `list_files`, `close`.

- `open` admits an ephemeral session for the thread, like `POST /v1/sandboxes`:
  the same switches, plan limits, concurrency and billing apply. It boots
  `preset`, the account's `template` or a public `image` (one of them; the
  first preset when none is named; the `desktop` preset is gregale_desktop's).
  It also takes `network` (default `registries`), `ram_mb` and `lifetime_s`.
  The session exposes no port. It closes after `SandboxExecIdleCloseSec`
  without an action, and at the plan's `SandboxMaxLifetimeSec` at the latest.
  Its first action lists `/workspace` once it is ready, and that listing is
  `open`'s result.
- `exec` runs `argv`, or `shell` as `sh -c`, with optional `workdir`, `env`
  and `timeout_s`. It runs in the foreground only. A failing command is an
  answer, not an error: the result carries `exit_code`, `stdout`, `stderr`,
  `timed_out` and `wall_time_ms`. `env` is not a secret store: the values
  stay in the action's row only until the action ends, when they are removed.
- `read_file` returns up to 64 KiB of a file: text, or base64 when the bytes
  are not UTF-8. `write_file` writes at most `SandboxExecWriteMaxBytes`
  (4 KiB: the stored action's arguments are at most
  `SandboxActionArgsMaxBytes`, 8 KiB, and base64 grows content by a third) and
  creates parent directories. `mode` applies only when the file is new. apid
  refuses an action whose stored arguments would not fit, with a message that
  asks for a shorter command or a smaller part, instead of letting the insert
  fail and the agent retry.
  `list_files` lists up to `SandboxExecListDepthMax` levels and
  `SandboxExecListEntriesMax` entries. Paths are confined to the workspace by
  the guest.
- `close` closes the session and answers at once. It takes only
  `session_id`; any other field is refused, so nothing is silently dropped.

Only the thread that opened a session may act on it. The same rule as
gregale_browser applies: a session whose thread can no longer hear it is
closed. gregale_browser and gregale_desktop refuse a gregale_sandbox session,
and gregale_sandbox refuses theirs.

The invocation needs the app's credential (its `gregale:agents` workload
token, or a `deploy:write` key), as gregale_browser's does.

### 2. Actions are `sandbox_actions` rows of exec kinds

The kinds are `exec`, `file_read`, `file_write` and `file_list`. They join the
kind CHECK as `sandbox_actions_kind_v6_check`: added NOT VALID, then validated
in a second migration. The row's `args.exec` holds the fields.

- apid writes the row, after checking it with `api.ValidateSandboxExecAction`.
- agentd sends it on the session's stream as `SandboxRunAction.exec`, one at a
  time per session. Every session that runs no task now takes actions.
  Browser and desktop kinds are still refused on sessions that are not
  browsers or desktops. Rows exist only for sessions a tool opened.
- vmmd validates the fields again. It runs them over the guest's sandbox
  protocol (`exec`, `file_read`, `file_write`, `file_list`), not through
  `gregale-browser` or a binary in the image, so they work on any image a
  session boots. An action that ran answers JSON with exit code 0; one that
  could not run ends with exit code -1 and the reason.
- An `exec` keeps each stream's first `SandboxExecStreamHeadBytes` and its
  end, and counts the bytes it dropped between them. A failing build's errors
  are at the end.

The session's first action kind (`file_list`) marks the session as
gregale_sandbox's: `SandboxThread.Exec`.

### 3. Limits

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxExecActionTimeoutSec` (one exec) | — | 120 | 600 | 1800 |
| `SandboxExecIdleCloseSec` | — | 600 | 600 | 600 |
| `SandboxExecActionsMax` (per session) | — | 500 | 2000 | 2000 |

File actions run within the browser action timeout. A session that is idle
between actions freezes and is not billed for it (ADR-20261027090013 §4.7). The
idle close is the ephemeral session bound, `SandboxIdleExpirySec` (600 s):
admission refuses a longer one.

### 4. Results fit one inbox message

A tool result is at most `AgentCallbackPayloadMaxBytes` (4 KiB). apid shortens
it until it fits. Output loses its start first, keeping its end, and the
result counts the bytes it dropped. File content keeps its start, and a
listing keeps its first entries. `result_url`
(`GET /v1/sandboxes/{id}/actions/{seq}`) reads the action whole: up to
`SandboxTaskOutputMaxBytes` (256 KiB).

### 5. Rollout

The tool is listed only when apid has `FAAS_AGENT_SANDBOX_TOOL=1`. That is
set only after schedd, agentd and vmmd run the release: an older agentd never
sends exec kinds, and an older vmmd answers "this session takes no browser
actions".

## Consequences

- A stateless agent can build, test and run code without a second harness,
  and pays only for the session's RAM while it runs.
- agentd's action pump also polls sessions gregale_sandbox opened, besides
  browsers and desktops. agentd knows one from its claim: its first action
  (seq 1) is an exec kind. A plain session no tool opened is not polled.
- The limits live in `pkg/api/limits.go` with the other sandbox limits.
- Background commands (servers), ports, code cells and attaching to a session
  the app created over HTTP are not part of this slice.
