# ADR-20261224185300 · Pause a sandbox session with its files alone

- **Status:** accepted, on in production since 2026-12-29 (owner; `FAAS_SANDBOX_FILESYSTEM_PAUSE`)
- **Date:** 2026-12-24
- **Amends (when accepted):** ADR-20261122132055 §2 (a pause may leave the memory out) and §9 (`pause` takes a mode); ADR-20261218142233 §5 (a disk-only start no longer needs a fork, and boots the captured drive1 beside a volume).
- **Builds on:** ADR-005 (cold boot always works), ADR-20261209094558 §1.4 (a capture's drive1 can cold-boot a session) and §2.3 (the guest sync).

## Context

A persistent session's pause writes the guest's whole memory. Its time, its upload and the bytes it stores grow with the session's memory, and the memory is what makes a pause large: a 4 GB session stores gigabytes to keep a shell and some files. Many agents need only the files: the packages they installed and the workspace. They start their processes again anyway.

E2B offers this as `pause({ mode: 'filesystem' })` (earlier `keepMemory: false`). A user who moves from E2B finds the option missing.

Main already has both halves. A checkpoint whose memory cannot restore cold-boots its captured drive1, and a disk-only start (ADR-20261218142233 §5) does so on purpose. Only the capture always writes the memory.

## Decision

### 1. API

`POST /v1/sandboxes/{id}/pause` takes an optional body `{"mode": "full" | "filesystem"}`. No body, or no mode, is `full`, the pause as it was.

- `filesystem` keeps the root filesystem and the `/workspace` volume. Memory, processes, session environment variables, `/tmp`, `/dev/shm` and open connections are gone after the resume, and the template's start commands run again.
- The session's view says what was kept in `pause_mode`. A resume from a filesystem pause reports `resumed_cold: true`, as any resume without memory does.
- Off (`FAAS_SANDBOX_FILESYSTEM_PAUSE` unset), `filesystem` is `sandbox_unsupported`. Another value is a validation error.
- Pauses the platform starts (idle, run limit, drain) stay `full`: a session that did not ask keeps its processes.

### 2. Capture

1. vmmd syncs the guest (`OpSync`, the sync named volumes use).
2. It pauses the VM and takes a reflink of drive1. Firecracker writes no snapshot, so no memory, vmstate or backing object exists.
3. It publishes the drive under the capture's drive key, node first, and destroys the VM like any pause. The volume is backed up as in a full pause.

Writes the guest makes between the sync and the pause may be lost, as in a power cut. drive1 is ext4 with a journal, so the filesystem stays consistent.

**A pause never loses what it was not asked to lose.** The capture keeps the memory too, and `pause_mode` says `full`, when:

- the guest cannot sync;
- a fork of the session is waiting for the capture, since a fork copies memory;
- the node or schedd is from before this change and ignores the field.

### 3. Resume and fork

agentd sends the capture with `disk_only`. vmmd boots its drive1 cold, with the session's volume attached. Before this change a disk-only start with a volume booted the bare image layer, so software installed outside `/workspace` was lost; it now boots the captured drive1 there too, which also applies to sandbox tools.

A fork of a session in a filesystem pause boots the same way. It has no memory, so it gets no fork marker (`GREGALE_FORKED_FROM`).

A disk-only capture is never the base of a memory delta. Durability (`node`, then `remote`) waits for the drive and the volume backup alone.

### 4. Rows

- `sandbox_sessions.pause_disk_only`: the mode of the requested pause.
- `sandbox_session_captures.disk_only`: the capture holds the drive alone. A CHECK keeps its memory and vmstate sizes 0, its backing off and its delta base empty.

Memory bytes are 0, so a filesystem pause's `stored_bytes` counts only the volume. The drive is not metered for either mode (ADR-20261122132055 §8).

### 5. Clients

`gregale sandbox session pause <id> --mode filesystem`; `mode` on `gregale_pause_sandbox`; `pause({ mode })` and `pause({ keepMemory })` in `@gregale/sandbox-e2b`, `pause(mode=…)` and `pause(keep_memory=…)` in `gregale-sandbox-e2b`; `session.pause({ mode })` in `@gregale/agents-sandbox`.

### 6. Metrics

`filesystem_pause` is a new reason on the cold resume counter, so asked-for cold resumes stay apart from failed restores.

## Rollout

1. Ship with the switch off. Both migrations are expand-only.
2. Run `TestMetalSandboxFilesystemPause` and `leakcheck` on a native x86_64 KVM host.
3. Once agentd, schedd and every vmmd run the release, set `FAAS_SANDBOX_FILESYSTEM_PAUSE=1` on apid.

Before a rollback below this release, turn the switch off and let sessions in a filesystem pause resume: an older agentd would ask vmmd to restore a memory object that does not exist. Such a resume falls back to a cold boot on the volume, which loses files outside `/workspace`.

## Alternatives

- **Drop the memory after a full pause.** It costs the same time and I/O, and only the storage shrinks.
- **Make it the default.** A session would lose its running processes without asking.
- **A per-session idle mode**, so automatic pauses keep the files alone. Useful for cost, and possible later on the same columns. Not built.
