# vmmd's unit refuses kernel calls it never makes

Status: proposed; amended by ADR-20261227150000 (`fanotify_init` is allowed)

Amends: spec §11 (security hardening checklist). Follows
ADR-20261218100939, which left vmmd to its own change.

## Context

vmmd is the node's only root daemon and answers software inside every VM. Its
unit had no system call filter, and vmmd could write kernel files such as
`/proc/sys/kernel/core_pattern`. One wrong file write there runs a program as
root outside the unit.

vmmd keeps `CAP_SYS_ADMIN`, `mount` and `nsenter`, because building jails and
network namespaces needs them. The unit can therefore not contain an attacker
who already runs any code they like in vmmd. It can do two narrower things:
stop a single bad write or path mistake from becoming host root, and take
kernel interfaces with a record of privilege-escalation bugs out of reach. A
process cannot remove its own system call filter.

## Decision

1. **A deny list of system calls**, answered with `EPERM`: systemd's `@clock`,
   `@cpu-emulation`, `@debug`, `@keyring`, `@module`, `@obsolete`, `@raw-io`,
   `@reboot` and `@swap`, plus `acct`, `bpf`, `fanotify_init`, `io_uring_*`,
   `open_by_handle_at`, `process_vm_readv`, `process_vm_writev`, `quotactl`,
   `quotactl_fd` and `userfaultfd`. Every child inherits it: the jailer,
   Firecracker, `ip`, `nft`, `mount`, `nsenter`.
2. **Read-only kernel files**: `/proc/sys/{fs,kernel,vm}`,
   `/proc/sysrq-trigger`, `/sys/firmware`, `/sys/kernel/uevent_helper`,
   `/sys/module` and `/sys/power`. `/proc/sys/fs/binfmt_misc` is made
   inaccessible instead: it is an automount, and one that comes up after vmmd
   starts appears writable on top of a read-only path.
3. **`ProtectKernelLogs=yes`**.
4. **CI runs the real-VM isolation tests inside this unit** as well as outside
   it, plus a snapshot capture and restore, and a probe checks that the refused calls and writes fail there
   (`scripts/test-sandbox-isolation.sh`).

## Rejected

- **`@system-service` as an allow list.** A missing call would stop every VM
  on the node. A deny list of calls nothing uses fails open instead.
- **`ProtectKernelTunables`.** It also covers `/proc/sys/net`, which `sysctl`
  sets inside each instance's network namespace, and `/sys`, where vmmd writes
  cgroups and `lru_gen`.
- **`RestrictNamespaces`.** vmmd creates namespaces, and the setting answers
  `clone3` with `ENOSYS`. vmmd uses `clone3` to start helpers in their cgroup.
- **A device allow list.** It is attached to vmmd's cgroup, and vmmd can move
  itself to another one, so it would not hold.

## Consequences

- Firecracker's `io_uring` block engine and `userfaultfd` snapshot restore
  cannot be used without changing the list. Neither is used today.
- A new helper program inherits the filter. Test it under the unit
  (`vmmdsandbox.RunTests`).
- VMs that survive a vmmd restart keep the filters they started with.
- To turn it off on one node, add a drop-in with `SystemCallFilter=`,
  `ReadOnlyPaths=` and `InaccessiblePaths=` left empty, then restart vmmd.
