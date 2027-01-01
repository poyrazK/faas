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
2. Release agentd and schedd before apid. Every agentd must boot an ephemeral session with its recorded vCPUs, and every schedd must admit an ephemeral session above the agent-run caps (within the policy's bounds), before apid admits one: an older schedd refuses it as invalid and the session fails.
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

## Amendment 2 (2026-11-29): Ubuntu as a shared base, and pre-captured warm snapshots

### Measurements

`TestMetalSandboxStartBench` (pkg/fcvm, nested virtualization, so relative numbers only; 1 GB, 1 vCPU, 10 starts each, ready p50/p95):

| source | cold | restore |
|---|---|---|
| preset (Alpine agent base) | 679 / 1159 ms | 293 / 328 ms |
| Debian seller image | 4.05 / 4.33 s | 290 / 327 ms |
| `ubuntu` as an image session (this ADR's first design) | 8.72 / 10.4 s | 487 / 498 ms |
| Ubuntu as a drive0 under the platform sandbox layer | 677 / 704 ms | 295 / 321 ms |

An image session's cold start grows with the image, and each account's first `ubuntu` session also waits for its own image run (pull and conversion). Warm snapshots are per account for image sessions, and schedd captures one only after a shape's first cold session on a node ends cleanly; it keeps them in memory, so every schedd restart starts cold.

### Decision

1. **Ubuntu is a platform base.** On agent-pool nodes, imaged stages `FAAS_SANDBOX_UBUNTU_BASE_REF` (the digest-pinned `images/sandbox-ubuntu.Dockerfile` publication) through the same digest-verified base path as the agent base: guest-init as PID 1, the Grype sidecar vmmd's admission gate reads, at `storagekey.BaseForArch("sandbox-ubuntu", arch)`. Unset stages nothing. The Ubuntu base is optional: imaged stages it after the agent base and layers, and a failure is logged without stopping imaged, so agent runs and other sessions keep their drives.
2. **`ubuntu` is a preset session.** With `FAAS_SANDBOX_UBUNTU_BASE=1`, apid admits `preset: "ubuntu"` as a preset session (no image run), which takes precedence over `FAAS_SANDBOX_UBUNTU_IMAGE`. The session row already records its preset; agentd's claim reads it and sends `SandboxRunStart.base = "ubuntu"`. The browser goes only with the agent base.
3. **schedd maps base names to keys.** `FAAS_SCHEDD_SANDBOX_BASES` names the bases schedd boots besides the agent base (`ubuntu`); a session naming another is refused as invalid. schedd sets the spec's `BaseKey` from the name, so the warm-snapshot shape, which already includes the base, keeps the two apart. Snapshots stay in the platform `sandbox-preset` namespace: they hold no session data, like the agent preset's. Bases are node-local (`base/` is a local storage prefix), so `FAAS_SCHEDD_SANDBOX_BASE_NODES` lists the agent-pool nodes whose imaged stages them: base sessions, their resumes and prewarm captures are placed only there, and with none a base session is refused. A reattach boots nothing, so it skips the base check and keeps a running VM even after its base is turned off.
4. **Fails closed across versions.** schedd echoes the base it booted in `AgentRunBooted.base`; agentd closes a session whose requested base is not echoed, so an older schedd can never hand an `ubuntu` session the Alpine base. vmmd needs no change: it already boots any signed base.
5. **Pre-captured warm snapshots.** `FAAS_SCHEDD_SANDBOX_PREWARM` lists shapes as `base:ram_mb:vcpu:network` (for example `agent:1024:1:registries,ubuntu:2048:2:registries`). At start and every five minutes, schedd captures each listed shape on each active agent-pool node whose slot is empty: it admits the capture VM pinned to that node like a session, under a platform account ID (the nil UUID), and skips a node without room, so a capture never displaces a session. A cold session's capture still fills the slots nobody listed. Slots stay in memory and count against `SandboxWarmSnapshotsMax`; a restart re-captures (the owner chose this over a table; amendment 3 replaces it). A capture holds its reservation until it ends (up to three minutes), so schedd prewarms a node only while its admitted RAM, the capture included, stays within `SandboxPrewarmMaxResidencyPct` (50%) of its ceiling. schedds elect no leader, so the operator sets the prewarm list on one agent-run schedd; a per-process salt in each capture's instance ID keeps a second one from booting the same instance. imaged retries a failed Ubuntu base staging in the background with backoff (30 s doubling to 10 min).

### Rollout (all dark)

Migrations: none. Release imaged, then schedd, then agentd, then apid. Then on a test fleet: set the imaged ref, `FAAS_SCHEDD_SANDBOX_BASES=ubuntu` with `FAAS_SCHEDD_SANDBOX_BASE_NODES` naming those nodes, and the prewarm list, and finally `FAAS_SANDBOX_UBUNTU_BASE=1` on apid.

### Consequences

- The first `ubuntu` session of every account starts like a preset: no image run, no per-account snapshot.
- Each prewarmed shape costs one snapshot's disk per node (about the shape's RAM), and its capture briefly holds the shape's RAM on that node.
- The Ubuntu base is a second large drive0 on agent-pool nodes (about 1.2 GB), kept fresh by the same base refresh and scan as the agent base.
- `code-interpreter` keeps its image path; it can move to a base the same way later.

## Amendment 3 (2026-12-22): warm snapshots survive a schedd restart

**Owner decision, 2026-12-22:** keep warm session snapshots across schedd restarts. This replaces amendment 2 §5's "slots stay in memory".

Every schedd restart emptied the slots, so every shape cold-booted until it was captured again. A capture holds the shape's RAM and, on a remote object store, takes about a minute of upload per GB.

1. **A row per capture.** `sandbox_warm_snapshots` records each capture's slot (node, drives, machine shape, network mode) and object keys. schedd is its only writer. A row is `capturing` before vmmd writes an object, `ready` once a session may restore it, and `deleting` until its objects are gone.
2. **Every capture has its own object keys.** Slots used fixed keys, shared even between nodes. A second node's capture replaced the first's objects in the shared store, so a node that refetched one evicted object could pair another VM's memory with its own device state. With recorded deletions, a request to delete an old capture could also have removed its successor ten minutes later.
3. **The live row is the claim.** A slot has at most one `capturing` or `ready` row. Two schedds never capture the same slot, and nothing captures over a snapshot whose node has not answered yet.
4. **Checked before use.** schedd asks each slot's node whether the snapshot would restore there, with the `SnapshotBackingCurrent` call that ADR-20261106214916 added (Firecracker version, kernel, base and guest timers), and compares the CPU platform recorded at capture (ADR-20261024225612). Current ones are taken back. Stale ones are retired and the prewarm in the same pass captures the shape again. Nodes are asked in parallel, listed prewarm shapes first, for at most two minutes, and those that did not answer are asked again a minute later.
5. **A row outlives its objects.** A retired capture's objects are deleted after ten minutes, so restores that already chose it can start, and its row after them. A failed delete keeps the row for the next pass. The row has no foreign key to its node or account, since a cascade would lose the keys. Another agent node deletes for one that is gone.
6. **Unused ones go.** A restart used to clear shapes nobody used any more. Now a snapshot no session restored for `SandboxWarmSnapshotUnusedDays` (7) is retired unless the prewarm list names it. At `SandboxWarmSnapshotsMax` a new shape takes the place of the least recently used one that has been idle for `SandboxWarmSnapshotEvictIdleMin` (60).

A schedd that stops in the middle of a capture leaves its slot claimed for ten minutes, and the shape cold-boots meanwhile. A release that changes the agent base, the guest kernel or Firecracker still captures everything again. Agent-run preset snapshots stay in memory.

Rollout: the migration is additive and precedes schedd. An older schedd ignores the table and writes under its fixed keys, so a rollback leaves the recorded objects alone. Warm snapshots have not been switched on in production, so no stored object needs moving.

## Amendment 4 (2026-12-23): warm snapshots stay on their node

A warm snapshot was compressed and uploaded to the shared store before its capture ended. The capture VM holds its RAM for that long, and only the node that made the snapshot ever restores it. On the EC2 test box, with the production S3 driver writing to a loopback server (so no network time), a 1 GB two-vCPU capture took 16.9 s with the upload and 8.3 s without it (p50, n=5).

1. **No upload.** vmmd writes a warm capture's objects to the node's artifact cache only, as ordinary evictable entries. A node whose storage has no cache in front of it, or a cache over a store on the node itself, writes to the store as before.
2. **The cache sweep knows them.** The node cache sweep removes captures that no row references after six hours, and it did not read `sandbox_warm_snapshots`: a node would have dropped every warm snapshot at that age and fetched it again from the shared store. `capturing` and `ready` rows now count as live, so they are evicted last, and `deleting` ones are evicted first. A new capture ranks as live from its first write, before a sweep has seen its row. If the cache still had no room to keep it, the capture fails and is retried after the usual wait.
3. **A lost copy is a cold boot.** When the cache has evicted a snapshot, or the node's disk is gone, the session that asks for it cold-boots, schedd retires the slot and the shape is captured again (ADR-005). For a node that is gone, the reaper removes the row; if the node returns, its sweep removes the files.

Pause, fork and checkpoint captures are customer data and are still uploaded. Agent-run preset snapshots are unchanged.

Rollout: nothing to migrate. Release vmmd with this before switching warm snapshots on. An older vmmd keeps uploading, and both kinds are deleted the same way.

## Amendment 5 (2026-12-25): warm snapshots in production, without desktops

The goal is a default sandbox session ready in under 200 ms of server time. Production starts took about 360 ms (`created_at` to ready, p50, one at a time) and all of them cold-booted. From vmmd's journal, 239 plain starts on 2026-12-25:

| Step | p50 | p95 |
|---|---:|---:|
| Before the network (mostly the agent egress gateway's checks) | 35 ms | 53 ms |
| Host launches the VM, network build included | 48 ms | 63 ms |
| Guest boots, answers and grows its workspace | 256 ms | 279 ms |
| vmmd total | 344 ms | 396 ms |

Thirteen sandbox tool sessions that restored a snapshot since the day before took vmmd about 91 ms p50 (an estimate from histogram buckets) and 135 ms in total on average. They restore a checkpoint, not a preset's warm snapshot, so the preset's own time is still to be measured.

1. **The production group_vars turn warm snapshots on** and list the default shapes: `agent:1024:2:registries`, `agent:1024:1:registries`, `agent:1024:2:web`, `browser:1024:2:web` and `docker:1024:2:registries`. They also turn on prepared networks for sessions (ADR-149 amendment 2026-12-21).
2. **A desktop is captured only when the prewarm list names its shape**, and production's list does not. This changes amendment 2 §5, where any cold session's capture filled its slot, and ADR-20261124075005 amendment 5 §2, which listed the desktop. That ADR's amendment 21 later measured a warm desktop slower than a cold one on a node whose page cache holds the desktop's files (3.5-4.1 s against 3.0-3.3 s).
3. **After the switch,** compare `sandbox_session_start_seconds{source="preset",method="restore"}` with the table above. Turning both settings off brings cold boots back; a missing or failed snapshot already falls back to one (ADR-005).

## Amendment 6 (2026-12-26): sessions prefer a node that holds their warm snapshot

Warm snapshots are per node, and placement did not look at them: a session went to the node with the most free CPU, and cold-booted there when only a peer held its shape. In production, 45 of 68 session starts between 12:09 and 13:35 UTC on 2026-12-26 cold-booted (438 ms p50) and 23 restored a warm snapshot (108 ms p50). The reads do not say how many of the 45 had a snapshot on the other node.

1. **schedd passes placement the nodes holding a snapshot the session can restore** (its shape and exact drive1) as the locality hint app wakes already use. A Docker session whose shape no node holds hints the same machine's snapshot without Docker.
2. **It stays a bias.** A node without room is never chosen for it, and a holder yields to a peer with more than twice its CPU headroom. The session then cold-boots on the peer, which captures the shape when it ends cleanly, so a busy shape still spreads.
3. **Unchanged:** sessions with volumes, pinned template builds and resumes, which take no warm snapshot. A static egress pin still limits the nodes first.

A template's first session on a node, and every one until a cold session there ends, still cold-boots. Amendment 7 shortens that.

## Amendment 7 (2026-12-26): a shape is captured once its first session has booted

A cold session's shape was captured when the session ended cleanly, so every session of a template that started while the first one ran, however long that was, cold-booted too.

1. **schedd captures the shape as soon as the cold session has booted,** in a second VM under a reservation of its own on the same node. The boot is what proves the shape boots; the capture VM still runs no session data and no template command.
2. **Only with room to spare.** It takes the prewarm's gate (`SandboxPrewarmMaxResidencyPct`). On a fuller node nothing starts, and the session's end captures the shape as before.
3. **One capture for one session.** A session whose boot started a capture starts none at its end. One that was offered a snapshot that did not restore leaves the capture to its end, after that snapshot is dropped.

The cost is a second VM of the session's size on the node while the capture runs, next to the customer's session. The first session of a template on a node, and those that start before its capture lands, still cold-boot.

## Amendment 8 (2026-12-31): an account flag

Naming the image, or turning the base on, opened `ubuntu` to every account with sandbox sessions. It now also needs the account's `sandbox-ubuntu` flag (internal, under `agents`, off by default), so the owner account can try it first, as `code-interpreter` does (ADR-20261027090013 step 14). The first use is VS Code and Cursor over SSH, which do not support Alpine (ADR-20261230150000).

- Without the flag, create answers the same 422 `sandbox_unsupported`. `GET /v1/capabilities` hides `sandbox-ubuntu` while the flag is off or neither switch is on.
- An agent's `gregale_sandbox` opens `ubuntu` under the same switches and flag, for a thread and for a run. It has no request, so only a rule on the account or plan matches there, not one on the organization.
- Hosted repair starts its Ubuntu sandboxes itself, for every paid account, and has its own switch (`FAAS_SANDBOX_REPAIR`), so it does not ask for the flag.
- An apid without this change opens the preset to every account. Turn `faas_sandbox_ubuntu` on only from the release that has the flag.
