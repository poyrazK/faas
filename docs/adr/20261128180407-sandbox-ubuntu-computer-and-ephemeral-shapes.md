# ADR-20261128180407 · An Ubuntu sandbox computer, and hot-configured ephemeral session shapes

- **Status:** accepted (owner decisions, 2026-11-28; everything ships dark)
- **Date:** 2026-11-28
- **Scope:** `images/sandbox-ubuntu.Dockerfile`, apid `pkg/apid/sandboxes`, apid runtime config, agentd session vCPUs
- **Amends:** ADR-20261027090013 §2 (a second platform image for sessions) and §7 (ephemeral RAM and vCPU caps become operator-tunable)
- **Builds on:** ADR-20261027090013 step 14 (preset `code-interpreter` boots a platform image as an image session), ADR-20261122132055 §5 (large shapes run only on declared nodes), ADR-20261101215228 (hot runtime config)

## Context

Every preset session boots agent-base, which is Alpine (musl). That base was chosen because the harness presets ship musl builds and it was the base the memory experiments measured. As a general-purpose computer it fails common agent work:

- manylinux Python wheels, Playwright's bundled browsers, and many vendor CLIs and prebuilt binaries need glibc;
- people moving from E2B, Daytona or Modal expect Debian or Ubuntu and `apt`.

A customer can already boot any OCI image (`image: ubuntu:24.04`). That image lacks what sessions expect, though: the `app` user at uid 1000 with passwordless `sudo`, `/workspace`, git and a toolchain.

Ephemeral sessions are also small: 1/2/2 vCPU and 1/2/4 GB (Hobby/Pro/Scale), from `AgentRunVCPUMax` and `AgentRunRAMMBMax`, shared with agent runs. Builds and test suites are CPU-bound. Sizes belong in hot config so the operator can raise them during launch without a release (the owner's rule for operator limits).

## Decision

### 1. The `sandbox-ubuntu` platform image

- `images/sandbox-ubuntu.Dockerfile` is built from Ubuntu 24.04 (glibc) and published with the runtime bases (`ghcr.io/poyrazk/sandbox-ubuntu`). It carries:
  - Node 22, copied from the official Debian build;
  - Python 3 with `pip` and `venv`, with the PEP 668 marker removed so `pip install` works as in other sandboxes;
  - `build-essential`, git, curl, ripgrep, jq, and common archive and network tools;
  - the user `app` (uid 1000, home `/home/app`) with passwordless `sudo` (ADR-20261027090013 §10);
  - `/workspace`, owned by `app`.
- guest-init stays PID 1, as for every image session.

### 2. Preset `ubuntu`

- `POST /v1/sandboxes {preset: "ubuntu"}` becomes an image session of the image named by apid's `FAAS_SANDBOX_UBUNTU_IMAGE`, pinned by digest. This is the same path as `code-interpreter`.
- While the variable is empty (the default), the preset answers `sandbox_unsupported`. That is how it ships dark.
- It takes no `image`, `template`, `pull`, `registry_auth` or `browser`. The browser stays an agent-base preset feature.
- Its default RAM is `SandboxImageDefaultRAMMB`.
- agent-base and agent runs are unchanged.

### 3. Hot ephemeral shapes: `sandbox_ephemeral_shape`

- A new apid runtime-config key holds `{"enabled": bool, "plans": {"<plan>": {"ram_mb": N, "vcpu": N}}}`. The default is `{"enabled": false, "plans": {}}`.
- **Off:** admission is exactly today's. RAM is capped by `AgentRunRAMMBMax`, and `vcpu` on an ephemeral session is refused.
- **On:**
  - An ephemeral session's RAM is capped by the plan's `ram_mb`, and `vcpu` is accepted up to the plan's `vcpu`.
  - A plan left out keeps today's values (`AgentRunRAMMBMax`, `AgentRunVCPUMax`).
  - Values are bounded by `SandboxEphemeralRAMMBBound` and `SandboxEphemeralVCPUBound` in `pkg/api/limits.go`.
- The session records the vCPUs it asked for, and agentd boots it with them. A session that names none keeps the plan default.
- Sessions above `SandboxLargeShapeRAMMB` or `SandboxLargeShapeVCPU` still start only on the nodes in `FAAS_SCHEDD_SANDBOX_LARGE_NODES` (ADR-20261122132055 §5).
- Agent runs keep `AgentRunVCPUMax` and `AgentRunRAMMBMax`.

## Rollout

1. Merge. The image publishes on main; nothing changes for customers.
2. Release agentd before apid. Every agentd must boot an ephemeral session with its recorded vCPUs before apid admits one.
3. Set `FAAS_SANDBOX_UBUNTU_IMAGE` to the published digest on a test fleet and run the sandbox journey.
4. Set `sandbox_ephemeral_shape` with `gregalectl config set` on a test fleet.

Customer release follows the sandbox release plan, with docs and SDK preset names at that time.

## Consequences

- One more platform image to scan, refresh and keep small.
- The Ubuntu preset starts through the image-run cache, not agent-base's shared warm drive. Startup is measured before release, and a shared Ubuntu drive0 is the follow-up if it is too slow.
- Operators can raise session sizes without a release. Billing follows the session's RAM as today.

## Rejected alternatives

- **A second shared drive0 staged by imaged.** Faster starts, but it touches imaged, schedd, vmmd and the snapshot shapes. It is a later step if measurements call for it.
- **Switching agent-base to Ubuntu.** This changes every run and session at once and cannot ship dark.
- **New size values in `limits.go` behind a flag.** Each change would need a release; the owner chose hot config.

## Amendment 1 (2026-11-28): startup metric

Startup is measured before a warm pool or a shared Ubuntu drive0 is built. agentd records `sandbox_session_start_seconds{stage, source, method}` for every fresh session start (not resumes or reattaches):

- `stage`: `queue` (created to claimed), `place` (claimed to placed), `relay` (placed to booted, less vmm), `vmm` (vmmd's `boot_ms`: drive or image prep plus boot or restore) and `total` (created to ready).
- `source`: `preset`, `image` (including platform images such as `ubuntu`), `template`, `browser` or `fork`.
- `method`: `restore` (vmmd's `WAKE_RESTORE`) or `cold`.

`created` is the session row's `created_at`, written by Postgres; a stage whose instants are out of order (clock skew) is skipped rather than recorded negative. The metric is internal telemetry and changes nothing customers see. The agent runs dashboard shows its p95.
