# ADR-20261129160000 · Save a running sandbox session as a template

- **Status:** superseded by ADR-20261209094558 (sandbox checkpoints and named volumes), which keeps this machinery under the checkpoint name; the routes and schema below never shipped.
- **Date:** 2026-11-29
- **Amends:** ADR-20261027090013 §12 (a template may be saved from a session as well as built from a Dockerfile), ADR-20261122132055 §3 (a fork capture may serve a template) and §8 (template captures are metered storage).
- **Builds on:** ADR-20261122132055 (fork captures of a running session, the capture sweep, sandbox storage metering), ADR-005 (cold boot always works), ADR-171 (a restore gets a new identity), ADR-20261027090013 step 13 (session environment).

## Context

E2B and Daytona users prepare an environment once, with packages installed, a model loaded or a dev server running, and start many sandboxes from that point. Today a template is a Dockerfile build (ADR-20261027090013 §12): every session from it boots the image and runs its start command again. A fork (ADR-20261122132055 §3) starts sessions from a running session's memory and disk, but only while the source lives, and only as many as one request names.

## Decision

Owner's choices, 2026-11-29: the template keeps memory and disk; a session with session env set is refused; storage is billed by GB-month with a per-plan count cap; the existing templates API is extended.

### 1. API

- `POST /v1/sandboxes/{id}/template {"name": "..."}` saves a **running ephemeral session without a volume** as a template of that name. It answers `202` with the template, `kind: "saved"`, `saved.state: "saving"`. Refusals:
  - `sandbox_not_savable` (409): the session is not running (ready or frozen), is persistent or has a volume, is a task, or is closing.
  - `sandbox_template_exists` (409): the account has a template of that name, built or saved.
  - `agent_limit_exceeded` with `SandboxSavedTemplatesMax`.
  - `sandbox_unsupported`: the platform has `FAAS_SANDBOX_PERSISTENT` off. Saved templates ride on fork captures, so they are dark behind the same flag.
- `GET /v1/sandbox-templates[/{name}]` lists saved templates beside built ones. A saved one carries `kind: "saved"` and `saved {state, source_sandbox_id, stored_bytes, preset, ram_mb, vcpu, network_mode, browser, error{code,message}}`. `ready` is true once `saved.state` is `ready`.
- `POST /v1/sandboxes {"template": name}` naming a ready saved template starts an **ephemeral** session that restores the template's capture.
  - The session takes the template's shape: preset, RAM, vCPU, network mode and egress policy, browser, image.
  - A request that names a different `ram_mb`, `vcpu` or network mode, asks for the browser when the source had none, names `kind: "persistent"` or names a `snapshot_id` is a validation error.
  - A template still saving or failed is `sandbox_template_not_ready`.
  - The plan's `AgentRunRAMMBMax` still applies, so a downgraded account cannot start a template larger than its plan.
- `DELETE /v1/sandbox-templates/{name}` deletes a saved template. It has no build app. Its capture is swept (§4).
- `PUT /v1/sandbox-templates/{name}` on a saved template's name is `sandbox_template_saved` (409).

### 2. Capture

- apid records the template (`sandbox_templates` row with `app_id NULL`, the source's shape, `state 'saving'`) and sets `sandbox_sessions.template_save_requested_at`, then nudges agentd with `pg_notify` as a fork request does.
- agentd sees `template_save_requested` on its lease renewal. A pending fork goes first. It sends schedd a fork with `require_no_session_env: true` (new field 2 of `SandboxRunFork` and vmmd's `RunSandboxFork`).
- vmmd asks the guest with a new host-only op, `session_state`, which returns the number of session environment variables and never their names or values.
  - Any set → `fork_refused{reason: "session_env_set"}`.
  - A guest-init from before the op → `unsupported_guest`.
  - Otherwise vmmd captures as for a fork and answers `forked{session_env_checked: true}` (new field).
- agentd records the capture with purpose `'template'` (`RecordSandboxTemplateCapture`) on every saving template of that source, and clears the request.
  - A `forked` answer without `session_env_checked` comes from a schedd or vmmd of the previous release, which dropped the check. agentd records that capture as abandoned, so the sweep deletes it, and fails the saves with `unsupported_node`. That keeps the rule "no env in a template" true across a rolling release.
- Final refusals (`session_env_set`, `unsupported_guest`, `unsupported`, `invalid`) fail the saves at once with the reason as `error.code`. Others (`busy`, `failed`) are retried every 5 s.
- The template is `ready` once the shared store holds the whole capture: agentd's upload watcher, or the sweep, marks it uploaded.
- The sweep fails a save:
  - never captured whose source ended: `source_ended`;
  - not captured within `SandboxTemplateSaveCaptureSec` (600): `capture_timeout`;
  - not uploaded within `SandboxTemplateSaveUploadSec` (3600): `upload_timeout`.

The env refusal exists because a template's capture is restored by every session started from it. Secrets in the session environment would be copied into each of them, and the template outlives the session that held them. The check covers the session environment only: a secret written to a file or passed in one command's `env` is part of the capture like any other memory or disk content. The docs say so. A `session_env` call racing the save, between the check and the capture's pause, is not caught. Only the caller can make that race, against their own save.

### 3. Restore

A session from a saved template is inserted with:

- `fork_capture_id` set to the template's capture;
- `saved_template_id` set to the template;
- `template_id` set to the source's built template, if it had one;
- `forked_from` NULL.

The claim path is the fork path (ADR-20261122132055 §3):

- The claim reads the capture through `fork_capture_id` and sends `SandboxRunResume{fork: true, forked_from: <source session>}`.
- The guest gets a new identity and reseeds as a fork does (invariant 5).
- The session is claimable at once: its template is only usable once the capture is uploaded.

A template whose capture is stale (Firecracker upgrade or CPU mismatch) boots cold from its image, as a fork does (ADR-005). **That loses what the capture held:** installed packages and running processes. A disk-only fallback from the captured drive would need `fcvm.Manager.Wake` to boot a captured rootfs without its memory. That is left for a later change; the template stays usable meanwhile.

### 4. Lifetime and storage

- A template capture is never consumed by its source's end, resume, pause expiry or volume grow: the four consume sites skip purpose `'template'`. It is also never consumed by `ConsumeSpentSandboxForkCaptures` (purpose `'fork'` only).
- `ConsumeOrphanedSandboxTemplateCaptures` consumes a live template capture that no saving or ready template holds, once it is a minute old. The existing capture sweep then deletes its objects, once no queued or starting session still restores it.
- Template captures count toward `sandbox_storage_hours.capture_bytes` in the hourly meter (`RecordSandboxStorageHour`). Each capture counts once, however many templates share it. Billing prices them like paused-session captures, by GB-month.

### 5. Limits (`pkg/api/limits.go`)

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxSavedTemplatesMax` | 0 | 3 | 20 | 100 |

Failed saves count until deleted, since they keep their name. `SandboxTemplateSaveCaptureSec = 600` and `SandboxTemplateSaveUploadSec = 3600` are the save deadlines.

### 6. Schema (expand only)

- `20261129160000100`:
  - `sandbox_templates.app_id` drops NOT NULL.
  - New `sandbox_templates` columns: `source_session_id`, `capture_id`, `state` (default `'ready'`), `outcome_code`, `outcome_message`, and the shape: `preset`, `ram_mb`, `vcpu`, `network_mode`, `idle_timeout_sec`, `image_ref`, `image_job_id`, `base_template_id`, `browser`, `egress_allow`, `egress_deny`.
  - New `sandbox_sessions` columns: `template_save_requested_at`, `saved_template_id`.
  - Three CHECKs, added NOT VALID: a built template has an app and no source, a saved one has a source and its shape; the state set; the capture purpose set with `'template'` added.
- `20261129160000200` validates them and drops the narrower purpose check.
- The previous release never writes the new values, so it runs beside this one.

### Metrics

`sandbox_template_saves_total{outcome}`: `captured`, `refused` (a final vmmd refusal) and `orphaned` (the sweep failed the save).

## Consequences

- E2B-style "snapshot a configured sandbox as a template" works without a Dockerfile, keeping running processes.
- One template capture per save is kept for as long as the template, billed as storage. The count cap bounds an account's spend and our disk.
- The cold fallback for a stale capture is weaker than a built template's: it boots the base image, not the prepared one (§3).
- Create-time secrets (`secret_names`, ADR-20261129120000, unmerged) are set as session environment, so a session created with them is refused by the same check. If that ADR lands as built, apid can refuse such a save early from the session row instead of waiting for vmmd.

## As built

Branch `feat/sandbox-session-template`, dark behind `FAAS_SANDBOX_PERSISTENT`. Not yet run on a metal host; the fork metal test is the model for one (`pkg/fcvm/sandbox_fork_metal_test.go`).
