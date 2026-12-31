package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitVmmd is the canonical unit for faas-vmmd — microVM supervisor.
// vmmd is the ONLY root component (spec §4.4, CLAUDE.md component
// ownership). It owns firecracker + the jailer + the overlay mount
// RPC handler (DEPLOY-1).
//
// Wipe-comments-load-bearing rationale that USED to live in the unit
// file body, now preserved here:
//
//   - /run/faas is a host-shared tmpfs directory provisioned by tmpfiles.d
//     and reasserted by vmmd's host-side install/chown fixups. vmmd must
//     not declare RuntimeDirectory=faas: systemd's per-unit runtime mount
//     can remove or hide gatewayd/schedd sockets during a vmmd restart.
//     schedd + gatewayd-internal + imaged write into the shared host path
//     via ReadWritePaths=/run/faas.
//   - RuntimeDirectory=faas-ibridge (mode 0711, preserved) is one socket
//     directory per unprivileged instance bridge (connection-survival ADR
//     slice 1a). It sits under /run, which only root can write, not under
//     /run/faas, which group faas can: no other daemon can swap the
//     directory vmmd creates and chowns inside. Preserved so bridges can
//     outlive vmmd (P1c).
//   - FileDescriptorStoreMax=4096: vmmd keeps every job's exit listener in
//     systemd's fd store, so a guest that reports its exit while vmmd
//     restarts waits in the backlog for the successor (vmmd restart
//     adoption ADR, guest channels).
//   - PrivateTmp MUST be `=no` — `=yes` makes /run/faas land inside
//     vmmd's per-mount-namespace tmpfs and become invisible from the
//     host, breaking every other daemon's dial of /run/faas/vmmd.sock
//     (run 30839233808).
//   - vmmd has CAP_NET_BIND_SERVICE so it can bind the /metrics low
//     TCP port if MetricsAddr is set in TOML.
//
// See ADR-078 for the migration that wiped these from the unit body.
//
// Issue #585 / ADR-127 — sealed.env is apid-only; vmmd keeps compute-db.env
// (DATABASE_URL) but no longer inherits the full sealed.env. The host.age
// recipient path (PUBLIC half, mode 0444) is set as a literal Environment=
// entry — vmmd only ever opens it read-only for envelope sealing on the
// apid path (which vmmd does not do directly; apid does), so the env var
// is informational for vmmd.
func UnitVmmd() daemonunit.Unit {
	return daemonunit.Unit{
		Description:   "onebox-faas vmmd — microVM supervisor (the only root component, spec §4.4)",
		Documentation: "https://gregale.dev/docs/ops/vmmd",
		After: []string{
			"faas-tenant.slice", "faas-cp.slice", "faas-cp-build.slice",
			// Borrowed builder slots (ADR-20261118154632).
			"faas-borrowed.slice",
			"faas-tenant-free.slice", "faas-tenant-hobby.slice",
			"faas-tenant-pro.slice", "faas-tenant-scale.slice",
			// Sandbox sessions (ADR-20261205174347 amendment 2).
			"faas-tenant-sandbox.slice",
			// Spec §11 fence pins: keep the per-VM cgroup controllers
			// enabled across systemd reloads (roles/systemd_slices).
			"faas-tenant-fence.slice",
			"faas-tenant-free-fence.slice", "faas-tenant-hobby-fence.slice",
			"faas-tenant-pro-fence.slice", "faas-tenant-scale-fence.slice",
			"faas-cp-build-fence.slice", "faas-borrowed-fence.slice",
			"faas-tenant-sandbox-fence.slice",
			"nftables.service", "br-tenants-up.service",
		},
		Wants: []string{
			"faas-tenant.slice", "faas-cp.slice", "faas-cp-build.slice",
			// Borrowed builder slots (ADR-20261118154632).
			"faas-borrowed.slice",
			"faas-tenant-free.slice", "faas-tenant-hobby.slice",
			"faas-tenant-pro.slice", "faas-tenant-scale.slice",
			// Sandbox sessions (ADR-20261205174347 amendment 2).
			"faas-tenant-sandbox.slice",
			// Spec §11 fence pins: keep the per-VM cgroup controllers
			// enabled across systemd reloads (roles/systemd_slices).
			"faas-tenant-fence.slice",
			"faas-tenant-free-fence.slice", "faas-tenant-hobby-fence.slice",
			"faas-tenant-pro-fence.slice", "faas-tenant-scale-fence.slice",
			"faas-cp-build-fence.slice", "faas-borrowed-fence.slice",
			"faas-tenant-sandbox-fence.slice",
			"nftables.service", "br-tenants-up.service",
		},
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type: "notify",
		// ADR-471/399: private failure reports and resource intent survive restart.
		StateDirectory:     "faas/vmmd-failures faas/vmmd-resources",
		StateDirectoryMode: "0700",
		// Connection-survival slice 1a: the bridges' socket directory.
		RuntimeDirectory:         "faas-ibridge",
		RuntimeDirectoryMode:     "0711",
		RuntimeDirectoryPreserve: "yes",
		// No User=/Group=: vmmd is root by design.
		ExecStart: `/opt/faas/current/bin/vmmd --config /etc/faas/vmmd.toml`,
		ExecStartPre: []string{
			`/usr/bin/install -d -o root -g faas -m 0775 /run/faas`,
			`/usr/bin/chmod 0775 /run/faas`,
			`/usr/bin/install -d -o root -g root -m 0700 /run/faas/stream`,
			`/usr/bin/install -d -o root -g faas -m 0750 /var/log/faas/vmmd-archive`,
		},
		// Re-assert the shared host-directory ownership after startup.
		// This keeps a hand-edited or manually repaired /run tree safe for
		// gatewayd and schedd after a vmmd restart.
		ExecStartPost: []string{
			`/usr/bin/chown root:faas /run/faas`,
			`/usr/bin/chmod 0775 /run/faas`,
		},
		Restart: "on-failure",
		// HTTP forwarding permits die with vmmd. Reap its bridge processes and
		// compatibility shell children before a replacement permit owner starts.
		// Jailer VMs live in their separate delegated tenant/build scopes.
		KillMode: "control-group",
		// vmmd opens Postgres before it binds its serving sockets so a
		// compute node never advertises itself without a durable identity.
		// During a simultaneous fleet boot, the control-plane database can
		// still be replaying WAL when this node reaches self-registration.
		// A 2s retry exhausted systemd's default five-start burst before
		// Postgres became reachable and left the node failed permanently.
		// Fifteen seconds keeps transient recovery automatic without turning a
		// permanent configuration error into a tight restart loop.
		RestartSec: "15s",
		// ADR-190: the parent-mount sweep beats every 30 s with a 90 s
		// budget; the watchdog waits a further 120 s without pings.
		// Firecracker children survive a vmmd restart and are adopted
		// or reaped by ReapOrphanedJails on the next boot.
		WatchdogSec:            "120s",
		FileDescriptorStoreMax: "4096",
		// Startup walks the log-archive spool before sd_notify(READY=1). After
		// a boot storm the walk over tens of thousands of instance
		// directories took 137 s on a cold cache during a rollout, past the
		// 90-second default, and systemd killed a healthy start (hunt #10,
		// H10-80). The watchdog still bounds a wedged daemon once it is up.
		TimeoutStartSec: "5min",

		Slice: "faas-cp.slice",

		// vmmd was the only one of the nine gated daemons without a
		// memory bound (the others run 256M-4G). The cap appears to
		// have been dropped when Delegate=yes was added, on the
		// assumption it would also bound the delegated children.
		//
		// It does not. Verified on a live compute node: vmmd's own
		// cgroup holds exactly one process at ~19 MB, while firecracker
		// VMs live under faas-tenant.slice/<plan>/<uuid> — a sibling
		// tree the jailer creates with its own memory.max = plan + 8 MB
		// (§11). Nothing tenant-facing sits in vmmd's cgroup, so a
		// bound here constrains only vmmd.
		//
		// 2026-09-03: under sustained load vmmd reached 2.1 GB RSS and
		// the then-3 GB faas-cp.slice OOM-killed
		// it. systemd restarted it in 2 s, but the node never returned to
		// rotation — schedd's watchdog had already set
		// compute_nodes.active=false, and neither the heartbeat (which
		// enumerates active nodes only) nor UpsertComputeNodeFromVmmd
		// (which preserves active on conflict) can clear it. Every app on
		// the node served 503 until an operator intervened. See
		// docs/runbooks/FaasComputeNodeStuckInactive.md.
		//
		// That growth is no longer undiagnosed, and MemoryHigh=512M /
		// MemoryMax=1G (the first containment attempt) made things
		// strictly worse. Both facts are measured:
		//
		//  1. The 2.1 GB was LocalCacheBackend.Put teeing a snapshot blob
		//     into a bytes.Buffer — ~2x the blob with doubling growth.
		//     Not a leak. Fixed by streaming that Put to a spool file.
		//
		//  2. A per-unit memory bound on vmmd does not measure vmmd.
		//     tmpfs pages are charged to whichever cgroup WRITES them,
		//     and vmmd populates each jail chroot on /srv/fc/jail (tmpfs)
		//     with a ~400 MB layer.ext4 per instance. Verified on a live
		//     node: writing 200 MB into the jail from a shell charged
		//     user.slice, not vmmd, while vmmd's own shmem sat at 450 MB
		//     of jail content it had written. So vmmd's cgroup carries
		//     roughly (live instances x layer size), and a single Scale
		//     instance already exceeded MemoryHigh=512M.
		//
		//     Worse, shmem with no swap is unreclaimable. MemoryHigh does
		//     not throttle-and-reclaim against it, it spins: measured
		//     pgscan 138,686,137 against pgsteal 2,494,654 (55 pages
		//     scanned per page freed) with 2.1M refaults, because the only
		//     evictable pages left were the executables' own text. Every
		//     process vmmd forked thrashed on its own code — a `tc qdisc
		//     add` sat in D state in filemap_fault for a full 35 s
		//     cold-boot budget until it was killed. Lifting the bound live
		//     took setup_network from 18,586 ms to 87 ms.
		//
		// So: no MemoryHigh (it cannot do its job against unreclaimable
		// shmem), and MemoryMax deliberately equal to the slice ceiling —
		// vmmd is bounded BY ITS SLICE, not by a tighter per-unit cap that
		// would really be a cap on jail residency. imaged also takes the
		// slice ceiling, for its scanner's page cache. The CI hardening
		// gate still sees a MemoryMax.
		//
		// The remaining design smell is that jail tmpfs is charged to a
		// control-plane slice at all; sizing that properly (or moving
		// the charge to the tenant scope, which widenSnapshotMemoryCgroup
		// already does for the mem file) needs an ADR.
		MemoryMax: FaasCPSliceMemoryMax,

		// vmmd owns the node-local snapshot fan-out worker, so it needs the
		// lifecycle credential to publish snapshots as well as the shared
		// read-only OCI registry configuration used by request-serving daemons.
		EnvironmentFile: "-/etc/faas/compute-db.env -/etc/faas/storage.env -/etc/faas/imaged-storage.env -/etc/faas/runtime-bases.env -/etc/faas/profiling.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			// Go's default GOGC=100 garbage collection and allocation were
			// 5-8% of vmmd's request-path CPU (prod perf profile 2026-11-21,
			// steady 1000 req/s). GOGC=200 is the gateways' measured setting
			// (gatewayd_internal.go). No GOMEMLIMIT: this cgroup is mostly the
			// jail tmpfs charge (TestUnitVmmd_NoMemoryHigh), not vmmd's heap,
			// so a soft limit derived from MemoryMax would mean nothing.
			{Key: "GOGC", Value: "200"},
			{Key: "TMPDIR", Value: "/srv/fc/base"},
			// Public half of the host X25519 age key — read by vmmd's
			// seal path (which does NOT exist in vmmd; this env var is
			// retained so future age-sealed payloads don't require a
			// restart with a fresh sealed.env — see ADR-057).
			{Key: "FAAS_HOST_AGE_RECIPIENT_PATH", Value: "/etc/faas/secrets/host.age.pub"},
			// The archive envelope is optional: vmmd keeps serving live logs
			// when the host has not provisioned durable object storage.
			{Key: "FAAS_LOG_ARCHIVE_CREDS_PATH", Value: "%d/faas_archive_creds"},
		},
		LoadCredential: []daemonunit.LoadCred{
			{Name: "faas_archive_creds", Path: "/etc/faas/secrets/storage-box/archive-creds.json", Optional: true},
		},

		// Keep this list in lockstep with cmd/vmmd/caps.go. vmmd still needs
		// broad host-management privileges to build namespaces, mounts, device
		// nodes and delegated cgroups, but it must not inherit every capability
		// merely because it is the fleet's sole root daemon.
		CapabilityBoundingSet: []string{
			"cap_chown",
			"cap_dac_override",
			"cap_fowner",
			"cap_kill",
			"cap_setgid",
			"cap_setuid",
			"cap_setpcap",
			"cap_net_bind_service",
			"cap_net_admin",
			"cap_sys_chroot",
			"cap_sys_ptrace",
			"cap_sys_admin",
			"cap_mknod",
		},
		AmbientCapabilities: []string{"CAP_NET_BIND_SERVICE"},

		NoNewPrivileges: true,
		// jailer creates and manages the per-VM cgroup below the
		// systemd-owned tenant/build slices. ProtectControlGroups would
		// make that write path read-only and leave the Firecracker child
		// charged to vmmd's 256M supervisor limit.
		Delegate:      true,
		ProtectSystem: "strict",
		ProtectHome:   true,
		PrivateTmp:    daemonunit.BoolPtr(false), // /run/faas is host-shared.
		// vmmd writes the delegated per-VM memory/cpu fences under the
		// systemd cgroup hierarchy. ProtectKernelTunables would remount
		// those control files read-only inside the service namespace even
		// though ProtectControlGroups is disabled.
		ProtectKernelTunables: false,
		ProtectKernelModules:  true,
		ProtectControlGroups:  false,
		// A write to one of these kernel files runs a program as root outside
		// this unit (core_pattern, uevent_helper) or weakens the host. The rest
		// of ProtectKernelTunables' set stays writable: sysctl sets
		// /proc/sys/net inside each instance's network namespace, and the
		// idle ladder writes /sys/kernel/debug/lru_gen (ADR-20261224190000).
		ReadOnlyPaths: []string{
			"-/proc/sys/fs", "-/proc/sys/kernel", "-/proc/sys/vm", "-/proc/sysrq-trigger",
			"-/sys/firmware", "-/sys/kernel/uevent_helper", "-/sys/module", "-/sys/power",
		},
		// A write to binfmt_misc's register file also runs a program as root.
		// It is an automount: mounted after vmmd starts, it would appear
		// writable on top of the read-only /proc/sys/fs.
		InaccessiblePaths: []string{"-/proc/sys/fs/binfmt_misc"},
		// RestrictNamespaces and ProtectProc are deliberately absent: vmmd
		// creates tenant namespaces, starts host helpers inside their cgroup
		// with clone3 (which RestrictNamespaces answers with ENOSYS), and
		// inspects its cross-UID jailer children through /proc. AF_NETLINK is used by ip/nft/tc and AF_VSOCK by the
		// host-side guest signal receivers.
		SystemCallArchitectures: "native",
		SystemCallFilter:        []string{vmmdRefusedSyscalls},
		SystemCallErrorNumber:   "EPERM",
		ProtectKernelLogs:       true,
		LockPersonality:         true,
		RestrictRealtime:        true,
		RestrictSUIDSGID:        true,
		RestrictAddressFamilies: []string{"AF_UNIX", "AF_INET", "AF_INET6", "AF_NETLINK", "AF_VSOCK"},
		ProtectHostname:         true,
		ProtectClock:            true,

		ReadWritePaths: []string{"/etc/faas/secrets", "/run/faas", "/run/netns", "/srv/fc", "/var/log/faas", "/var/lib/faas/cache", "/sys/fs/cgroup/faas.slice"},

		WantedBy: "multi-user.target",
	}
}

// vmmdRefusedSyscalls are the system calls neither vmmd nor anything it
// starts makes (jailer, Firecracker, ip, nft, mount, nsenter): every child
// inherits the filter. It is a deny list, not @system-service, because a call
// missing from an allow list would stop every VM on the node. The named calls
// are kernel interfaces with a record of privilege-escalation bugs, or a way
// into other processes and the host's files (ADR-20261224190000).
// fanotify_init is not among them: vmmd gates sandbox volumes that load on
// demand with it (ADR-20261227150000). That class of group needs
// CAP_SYS_ADMIN, which Firecracker does not have.
const vmmdRefusedSyscalls = "~@clock @cpu-emulation @debug @keyring @module @obsolete @raw-io @reboot @swap " +
	"acct bpf io_uring_enter io_uring_register io_uring_setup open_by_handle_at " +
	"process_vm_readv process_vm_writev quotactl quotactl_fd userfaultfd"
