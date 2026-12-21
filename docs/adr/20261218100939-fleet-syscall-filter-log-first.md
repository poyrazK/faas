# Fleet syscall filter: log first, enforce later

Status: stage 1 accepted (owner 2026-12-18); stage 2 proposed

Amends: spec §11 (security hardening checklist). Extends the public edge
filter (`faas-gatewayd-public`, `faas-gatewayd-public-edge`) to the other
non-root daemons.

## Context

Only the two public edge listeners run under a `SystemCallFilter`. The other
non-root daemons can make any system call the kernel offers an unprivileged
process: `bpf`, `perf_event_open`, `ptrace`, `mount` and the rest of the
surface that kernel privilege-escalation bugs live in. A compromised daemon
reaches all of it.

Turning a filter on blind is not safe. Several daemons run helper programs
(`mkfs.ext4`, `debugfs`, `ip`, `tc`, `conntrack`, `grype`, `syft`, `cosign`,
`pg_dump`), and a seccomp filter is inherited by every child. One call missing
from the allow list fails a build, a backup or a drain on production, and
nothing short of running the real workload shows which calls those are.

## Decision

### Stage 1: log (this ADR)

1. Every non-root daemon unit that has no `SystemCallFilter` sets
   `SystemCallLog=~@system-service`. A call outside systemd's
   `@system-service` set is written to the audit log and **still runs**.
   Nothing is refused.
2. The line comes from one function, `syscallLogOutsideServiceSet()` in
   `pkg/daemonunitspec`, and `daemonunit.Unit` gains a `SystemCallLog` field
   rendered after the filter block.
3. Two kinds of unit do not get the line:
   - **vmmd.** The filter would be inherited by every jailer and Firecracker
     process. vmmd is hardened in its own change, with `make test-metal` and
     `make leakcheck`.
   - **The public edge listeners.** They already enforce a filter with
     `SystemCallErrorNumber=EPERM`, and a refused call is not logged, so a
     log line there would always read as clean.
4. `TestUnitsLogOrFilterSyscalls` holds every unit to one of those states.
   The two hand-kept unit copies (compute-only schedd, realtimed in the
   gatewayd-internal role) are compared with the generated units for every
   `SystemCall*` line.

The set is `@system-service` alone, without the `~@privileged @resources`
subtraction the public edge uses. Those two groups hold ordinary calls
(`chown`, `setrlimit`): layer staging calls `lchown` once per file
(`pkg/rootfs/layer.go`), and each logged call is one audit record. Whether to
refuse them is a per-daemon question for stage 2.

### Stage 2: enforce (proposed, separate change per daemon)

A daemon moves from the log line to
`SystemCallFilter=@system-service` plus `SystemCallErrorNumber=EPERM` when:

- a release carrying stage 1 has run on every production node for 14 days,
- the daemon's main paths ran in that time (for imaged a base reconcile and a
  scan, for builderd a build, for dbbackupd a backup and a restore, for
  schedd a drain), and
- its records are either absent, or each one is reviewed and the call is
  added to that daemon's filter or removed from the code.

Each daemon's move is its own PR that quotes the query result.

## Reading the log

`host_hardening` runs auditd on every node, and Alloy ships its records to
Loki (ADR-20261107203000). A logged call is one `SECCOMP` record:

```
{job="faas-security", audit_type="SECCOMP"}
```

The record names the program (`exe=`, `comm=`), the uid and the call number
(`syscall=`, with `arch=c000003e` for x86_64). `ausyscall x86_64 <number>` on
a node turns the number into a name. To count by program and call:

```
sum by (exe, syscall) (count_over_time(
  {job="faas-security", audit_type="SECCOMP"}
    | regexp `exe="(?P<exe>[^"]+)".* syscall=(?P<syscall>\d+)` [14d]))
```

On a host without auditd the record goes to the kernel log instead.

## Consequences and risks

- **Record volume.** A daemon that makes a logged call in a tight loop
  writes one audit record per call. The audit backlog is 8,192 records
  (`-b 8192`, `-f 1`); past it the kernel drops records, raises the existing
  `audit_lost` host security event, and may briefly block the calling
  process. Go's runtime and network stack stay inside `@system-service` (the
  public edge runs under that set), so the expected volume is near zero, but
  it is not measured. On the first node of a rollout, run the query above
  before continuing.
- **Turning it off on one node.** A drop-in with an empty `SystemCallLog=`
  clears the list for that unit; remove the drop-in after the spec is fixed.
- **Overhead.** One more seccomp filter per daemon, next to the ones
  `RestrictAddressFamilies`, `RestrictNamespaces` and
  `SystemCallArchitectures` already install. Not measured.
- **Hand-written units** (`.service.j2`: monitoring, firewall, exporters,
  `agentproxyd`) are outside the generator and not covered.
- Needs systemd 247 or later; the hosts run Ubuntu 24.04 (systemd 255).
