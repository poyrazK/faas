# ADR-20261110183000: Compute nodes report suspicious kernel activity with Tetragon

- Status: Accepted
- Date: 2026-11-10
- Related: ADR-20261107203000 (host security evidence off host),
  ADR-20261107220000 (kernel lockdown), ADR-20261022111812 (seal domains),
  `docs/runbooks/compute-node-compromise.md`

## Context

Compute nodes run untrusted guest code. A guest that escapes Firecracker
lands as the VM's jailer uid (20000-29999) inside a chroot. ADR-20261107203000
ships logins, sudo, account changes, kernel notices and the auditd record off
the host, but none of those see what an escaped process does next: ask for
root, open the node's keys, load a module or attach to another process.

## Decision

1. **Tetragon on compute nodes, observe only.** The `tetragon` role installs a
   pinned release (`tetragon_version`, checked against the release's
   sha256) into its own directory and runs it as a systemd unit with
   `CPUWeight=20` and a memory cap. `faas_tetragon_enabled` turns it on per
   environment; it is off by default. No policy blocks or kills: enforcement
   comes after production data shows the false-positive rate.
2. **Four policies, filtered in the kernel:**
   - `faas-setuid-root`: `setuid`, `setreuid`, `setresuid` asking for uid or
     euid 0;
   - `faas-secret-open`: any open under `/etc/faas/secrets/`;
   - `faas-module-load`: `init_module`, `finit_module`;
   - `faas-ptrace`: `PTRACE_ATTACH`, `PTRACE_SEIZE`, `process_vm_writev`.
3. **Only those events leave Tetragon.** The export allowlist keeps kprobe
   events only (no exec or exit stream), the export is rate-limited and
   rotated, and its file is readable by `adm`.
4. **The existing pipeline carries them.** Alloy tails the export into the
   `job="faas-security"` stream (`source="tetragon"`, label
   `tetragon_policy`) and counts in `faas_security_events_total{event}`:

   | event | alert | when |
   |---|---|---|
   | `tetragon_jailed_setuid_root` | page | a process with a jailer uid asks for root |
   | `tetragon_jailed_secret_open` | page | a process with a jailer uid opens a node secret |
   | `tetragon_secret_open` | warn | a node secret opened by a program outside `alloy_security_tetragon_secret_reader_exes` |
   | `tetragon_module_load` | warn | a kernel module load |
   | `tetragon_ptrace` | warn | a ptrace attach or cross-process memory write |

   `FaasTetragonDown` warns when the unit is installed but not active.

## Consequences

- An escape that asks for root, reads the node's keys, loads a module or
  attaches to a daemon is in Loki and alerts within the alert interval, even
  if the attacker later wipes the node.
- `security_file_open` runs on every file open; the prefix match is done in
  BPF, so the cost is one string compare per open.
- Tetragon itself runs as root with BPF; it is another root daemon to keep
  patched. Kernel lockdown (integrity) still allows it.
- The control plane does not run it yet.

## Amendment (2026-11-10): release integrity

Every control-plane and compute host runs `gregalectl release verify` from an
hourly timer (`release_integrity` role). It verifies the current release
against `release-manifest.json`, the manifest embedded in and signed with the
release tarball (`releaseinstall.Verify`), and checks every process whose
executable is under `/opt/faas`: it must run from an installed release that
verifies, from a file not replaced since it started, unless the replaced file
was byte for byte the signed release's own (amended 2026-12-24: installing a
release again replaces its files, and vmmd's stream bridges outlive that; the
check hashes `/proc/<pid>/exe`). The node join pre-stage,
the compute edge's pinned cloudflared and CI canaries are skipped; an audit
hotfix is reported.

It writes `faas_release_integrity_ok`, a check timestamp and
`faas_release_manifest_info{release,digest}`, the sha256 of the signed
manifest bytes, and logs failures as `faas-release-integrity`, which Alloy
ships off the host. Alerts: `FaasReleaseIntegrityFailed` (page),
`FaasReleaseIntegrityStale` (warn, no check for 3 hours) and
`FaasReleaseManifestDiverged` (page, hosts on one release report different
digests: a manifest edited to cover a swapped binary).

The check runs on the host it checks, so root there can stop or fake it. The
evidence it leaves off the host (stale alert, Loki lines, the other hosts'
digests) is what it adds; remote attestation (TPM, IMA) is not covered.
Runbook: [FaasReleaseIntegrity](../runbooks/FaasReleaseIntegrity.md).

## Amendment 2 (2026-12-31): alerts without the log pipeline

Decision 4 left counting to Alloy, which runs only with the log pipeline
(`faas_obs_logs_enabled`). On the first production node that pipeline was off,
so Tetragon recorded events that no alert could see.

- `faas-tetragon-events`, a small unprivileged service of the `tetragon` role,
  follows the export and writes the same
  `faas_security_events_total{event}` to node_exporter's textfile collector.
  The `faas_host_security` alerts work unchanged. Alloy may run beside it: an
  event counted twice still alerts once.
- Six days of that node's events held none from a jailer uid, so the page
  events stay quiet in normal operation. The longest gap between any two
  events was 31 seconds, because systemd drops to a service's user through
  `setresuid`. `FaasTetragonBlind` uses that as a heartbeat: 15 minutes of
  silence warns. The policies are therefore not narrowed.
- An event must reach a scrape. Each start of the reader is its own series
  (label `start`), so a count that repeats an earlier one is still new; the
  saved position waits 60 seconds behind a counted event, so one counted just
  before a stop is counted again; rotated exports are finished after a
  restart, and the position names its export by a hash of the first line, so
  it is never applied to another file. A backlog is read in parts of 5 seconds
  with a count written after each. An alert may repeat for one event; it may
  not be lost.
- `tetragon_events_dropped` (warn) counts gaps: Tetragon's own rate-limit
  records, a truncated or deleted export, an unreadable part or line, a saved
  position that is unreadable, a request for root whose caller has no known
  uid. A gap is held back for the scrape like an event. That node had
  dropped 112 events in one minute of a deploy unnoticed, so the limit is 3000
  a minute instead of 600.
- systemd's executor (`/proc/self/fd/<n>`, which loads credentials) and the
  `lsattr` and `file` Ansible's modules run may open a secret, but only as
  those run them: any memfd binary has such a path, and `file -f` prints a
  file. Alloy sees only the path, so its list is wider; it labels lines, the
  reader raises the alert.
- The jailed range covers each VM's bridge too (30000-39999, one per jailer
  uid), before any list. Tetragon's process record, credentials included, is
  the one from exec: a process that changed uid since still shows the old one,
  and one whose exec was missed shows none. The `faas-setuid-root` and
  `faas-secret-open` policies therefore also export the caller's uid and
  effective uid at the call, and either may match. Alloy still matches the uid
  at exec only.
- `FaasTetragonBlind` also covers a reader that is stopped, disabled, removed
  or never installed while Tetragon runs.
- Tetragon's health server, which listens on every address by default, is off.

Limits: the count leaves the host with Prometheus' next scrape (15 seconds),
and the event itself stays on the host until the log pipeline is on. Root on
the node can stop the reader, which raises `FaasTetragonBlind`, not a page. It
can also imitate an accepted program, or write the .prom file itself.

**Rollout.** bhs-3 first (2026-12-24). On 2027-01-01 a drill there raised the
page in 31 seconds, with Tetragon at 0.2% of a core and the reader below 0.1%,
and bhs-2 was added.
