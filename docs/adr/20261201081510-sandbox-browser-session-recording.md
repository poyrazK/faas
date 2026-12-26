# ADR-20261201081510 · Sandbox browser: session recording and replay

- **Status:** proposed (owner decisions, 2026-12-01: format "Frames + action log", "Opt-in per session", retention "Plan-based days, GB-month", privacy "Pause recording" while a person holds control)
- **Date:** 2026-12-01
- **Amends (when accepted):** ADR-20261116182615 §1 (a `record` create option), ADR-20261128180713 §1 (the live view's screencast feeds the recorder; human control pauses it).
- **Amended by:** amendment 1 below (a key of its own for each recording), ADR-20261124075005 amendment 7 (desktop sessions record too, through `gregale-desktop`).
- **Builds on:** ADR-20261128180713 (live view, control lease, actions API, profiles' reservation and storage meter), ADR-20261117065818 §5 (screenshots in the artifact store, served by apid), ADR-20261122132055 (stored bytes metered per GB-hour, billed per GB-month).

## Context

An agent's browser session leaves little behind: each action's result and, when asked, one screenshot kept for a day. When an agent fails a task ("it clicked the wrong button", "the page never loaded", "it gave up on step 4") the customer cannot see what the browser showed in between, and a person who reviews an agent's work for audit has nothing to look at. Dedicated browser products lead with session replay for both reasons.

The live view (ADR-20261128180713 §1) already turns the active tab into a stream of JPEG frames with CDP `Page.startScreencast`, and vmmd already moves archives out of a host-only guest area into object storage with a reservation through agentd. A recording reuses both.

## Decision

### 1. What a recording is

- **Frames.** While a recording runs, `gregale-browser` keeps a screencast on the active tab (whether or not anyone watches the live view) and writes its frames at most `SandboxBrowserRecordingFPS` (2) a second: JPEG, quality 50, scaled to at most 1280×800. CDP only sends a frame when the page repaints, so an idle page records nothing; a frame identical to the last one written is dropped.
- **Timeline.** Every frame and event carries milliseconds since the recording started. Events, written by `gregale-browser` as JSON lines beside the frames:
  - `navigate` (url, title) for every top-level navigation, `tab_open`, `tab_switch`, `tab_close` (tab, url);
  - `action` (seq, kind) when `gregale-browser act` starts an action and `action_end` (seq, exit_code) when it ends; the action's arguments and result stay in `sandbox_actions`, which the API joins by `seq`;
  - `control_taken` and `control_returned` (no viewer identity in the guest file);
  - `paused`/`resumed` (§3) and `truncated` (§4).
- **Segments.** `gregale-browser` closes a segment every `SandboxBrowserRecordingSegmentSec` (10 s) or 4 MB: one file holding its frames and its timeline lines, in a host-only guest area `/run/faas/browser-recording` (outside `/workspace`, like the profile area). A segment is the unit that is uploaded, served and billed.

### 2. Turning it on

- `POST /v1/sandboxes` takes `record: true`. It needs `browser: true` and a plan whose `SandboxBrowserRecordingMaxMB` is above 0; otherwise `422` with the limit, the plan's value and the docs URL (Free records nothing).
- `gregale_browser` `open` takes `record: true`. TS SDK: `createSession({browser: true, record: true})`. CLI: `gregale sandbox create --browser --record`.
- A recording runs for the whole session: it starts when the browser is ready and ends when the session closes. One session has at most one recording. It cannot be turned on mid-session (a later amendment could).
- A session restored from a capture (resume, fork) continues its recording; a fork starts a new one only if the fork's own start says `record: true`.

### 3. Privacy

- **Pause while a person holds control.** While the live view's control lease is held (ADR-20261128180713 §1), `gregale-browser` writes no frames; the timeline gets `paused` (reason `human_control`) and `resumed` when control is handed back. A person typing a password or a 2FA code is never recorded. Card details they leave in a payment form are drawn as dots in the frames after the hand-back (ADR-20261128180713 §4). Watching in `view` mode does not pause it.
- **Stored under the account's prefix.** A recording is stored like screenshots (ADR-20261117065818 §5), in the artifact store, served only by apid to the account's own credentials, with the storage provider's encryption at rest. Amendment 1 adds a key of its own for each recording.
- **Who can read it.** The read surface with MFA where the account requires it, as for screenshots. A session opened by `gregale_browser` is the thread's own; its recording is readable by the account, not by other threads.

### 4. Upload, limits and retention

- **Upload.** vmmd takes closed segments every 15 s while the VM runs (it never wakes a frozen one) and all of them when the session closes, with an archive op on a new area `browser_recording` (a guest older than this ADR refuses the field, see #8322). Each upload reserves through agentd on the session's `RunSandbox` stream (`persist_requested` → `persist_grant`, kind `browser_recording`) and is written to `agents/browser-recordings/<account>/<session>/<segment>.seg`. A failed upload keeps the segment in the guest for the next pass; segments still in the guest when the VM is lost are lost.
- **Size cap.** A recording stops writing frames at `SandboxBrowserRecordingMaxMB`; the timeline gets `truncated` and keeps recording events, so a customer still sees what happened after the cap.
- **Retention.** A recording is kept `SandboxBrowserRecordingRetentionDays` after its session ends, then deleted by agentd's sweep. `DELETE …/recording` deletes it earlier. A plan downgrade keeps existing recordings for their original retention.
- **Billing.** Stored recording bytes are metered hourly in `sandbox_storage_hours.browser_recording_bytes`, recorded by agentd's sweep, shown by `GET /v1/sandbox-storage` and counted in its GB-hours, billed per GB-month at the stored-bytes price (still open, ADR-20261122132055 §6); until then metered, not billed. Recordings do not count toward `SandboxSnapshotBytesPerAccount` (they are not restorable state); `SandboxBrowserRecordingGBPerAccount` caps them per account: a segment past it is refused and dropped (frames lost, the session runs on), while a recording past its own `SandboxBrowserRecordingMaxMB` is `truncated` and keeps its action log. A recording that starts with the quota full, or loses a segment whose archive outgrew what the cap or quota left, is marked `truncated` too. A recording asked to be deleted stops being metered and stops counting toward the quota at once.
- **Resumes and restores.** A session restored from a capture keeps recording with the recorder state its guest memory has. A session that boots a new VM into a recording it already has (a cold resume) continues it: agentd sends what the recording may still store, its next segment number and its duration so far, and the recorder numbers and stamps its segments after them.

### 5. Reading and replay

- `GET /v1/sandboxes/{id}/recording` → `{state: recording|finished, truncated, started_at, ended_at, bytes, frames, duration_ms, expires_at, player_url, segments: [{n, start_ms, end_ms, frames, bytes, url}]}`. It answers after the session ends, until the recording expires.
- `GET /v1/sandboxes/{id}/recording/timeline` → every event in order, with each `action`/`action_end` joined to its `sandbox_actions` row by the action ID vmmd passes the guest (seq, kind, state, exit code, `result_url`). A segment that cannot be read is a `gap` event, and an event line over 64 KiB is skipped; neither fails the timeline.
- `GET /v1/sandboxes/{id}/recording/segments/{n}` streams one segment as stored: a tar.gz of its JPEG frames (named by millisecond), `events.jsonl` and `meta.json`.
- `GET /v1/sandboxes/{id}/recording/player` serves a self-contained replay page (static HTML and JS embedded in apid, no faas-web dependency): play, pause, speed, scrub, the timeline beside the frames, jump to an action. It reads the three routes above with the viewer's own session cookie or token.
- `GET /v1/browser-recordings` lists the account's recordings; `DELETE /v1/sandboxes/{id}/recording` deletes one.
- TS SDK: `session.recording()`, `client.browserRecordings.list()`. CLI: `gregale sandbox browser recording get|list|delete|download <id> [--out dir]`; `download` writes the segments and a copy of the player for offline viewing. MCP: `gregale_browser` returns `recording_url` (the player) in its `close` result.

### Limits (`pkg/api/limits.go`)

| Limit | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| `SandboxBrowserRecordingMaxMB` (per recording) | 0 | 100 | 250 | 500 |
| `SandboxBrowserRecordingRetentionDays` | — | 7 | 30 | 90 |
| `SandboxBrowserRecordingGBPerAccount` (GB) | 0 | 5 | 50 | 200 |
| `SandboxBrowserRecordingFPS` | — | 2 | 2 | 2 |
| `SandboxBrowserRecordingSegmentSec` | — | 10 | 10 | 10 |

At 2 frames a second of ~25 KB, a busy page records about 180 MB an hour; most agent sessions are minutes long and idle between actions.

## Rollout

Dark behind `FAAS_SANDBOX_BROWSER_RECORDING`, in one PR built in slices:

1. **Guest:** the recorder, segments, pause on control lease and the `browser_recording` area in `gregale-browser` and guest-init.
2. **Storage:** the `sandbox_browser_recordings` table and `sandbox_storage_hours.browser_recording_bytes` (expand migrations), agentd reservation, meter and retention sweep, vmmd upload.
3. **API:** `record` on create, the read routes, the player, `gregale_browser` `record` and `recording_url`.
4. **Clients:** TS SDK, CLI, docs, a journey step in the browser journey.

Order: migration, agent-base and vmmd, schedd and agentd, apid. apid admits `record: true` only behind the switch, after the runtime with the recorder is released; a node without it refuses the start's recording field (`sandbox_unsupported`). Metal checks before the switch: a recorded session's frames and timeline match its actions; a takeover pauses frames and resumes them; the size cap truncates frames and keeps events; leakcheck clean.

## Open questions

1. **Sealing.** Answered by amendment 1.
2. **Price.** Recordings bill at the stored-bytes price that is still undecided (ADR-20261122132055 §6).
3. **Console.** A link from the Gregale console's sandbox page to the player belongs to the console's own team; the API-served player works without it.

## Rejected alternatives

- **DOM replay (rrweb).** Pixel-exact and smaller, but cross-origin iframes and canvas do not replay, and it injects a script into every page the agent visits (owner chose frames).
- **MP4 in the guest.** Easy to share, but ffmpeg in agent-base and video encoding in the session's CPU and RAM budget (owner chose frames).
- **Always-on recording.** Every customer would pay storage and every page with personal data would be kept (owner chose opt-in).
- **Recording what a person does in control.** Typed credentials would be stored (owner chose to pause).
- **Recordings in the persisted workspace.** A workspace is restorable state with its own cap and lifetime; a recording outlives its session and has a retention of its own.

## Amendment 1 (2026-12-25): each recording has a key of its own

Pages can show personal data, and a recording is kept for up to 90 days. The provider's encryption at rest does not protect it from anyone who can read the bucket, such as a leaked storage credential or a compute node.

- **The key.** When apid admits `record: true` it makes an age X25519 key pair for that session. The private half is sealed to the account seal domain (`sandbox_sessions.record_key_sealed`), bound to the account and checked against its public half, and only apid opens it. The public half is stored beside it (`record_recipient`). If the key cannot be made, the create fails with `503`: a recording that should be encrypted never starts without its key.
- **Writing.** agentd puts the public half in each segment's persist grant (`seal_recipient`). vmmd encrypts the archive to it as it streams from the guest and stores only `<storage_key>.age`. The node never holds the private half, so it cannot read back a segment it stored.
- **Reading.** apid opens the key once per request and decrypts as it serves a segment or reads its events. The API, player, SDKs and CLI do not change. `bytes` and `sha256` remain the archive's own, so billing, quotas and `Content-Length` do not change either.
- **Mixed segments.** `sandbox_browser_recording_segments.sealed` says how each segment is stored. Segments stored before this amendment, and those of a node too old to encrypt, stay readable; agentd logs a warning for the latter. The sweep deletes both forms.
- **What it does not cover.** The timeline's joined actions, screenshots and PDFs are stored as before. Someone who holds apid's account-domain identity and the database can still open a recording.

**Rollout.** Off behind apid's `FAAS_SANDBOX_BROWSER_RECORDING_SEALED`. Order: the migration, then vmmd, schedd, agentd and every apid, then the switch. Turning it off stops new keys; recordings that have one still open. Rolling apid back past this amendment makes encrypted segments unreadable until it is rolled forward again.

**Rejected.** *A key per segment made by vmmd*, as browser profiles have: the node would hold every key it makes, and it would need a recipient that apid opens. *Sealing to the fleet identity*: every node could open every recording.
