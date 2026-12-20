package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitSchedd is the canonical unit for faas-schedd — scheduler +
// instance state machine owner (spec §4.3, §6).
//
// Wipe-comments-load-bearing rationale:
//
//   - schedd is the SOLE writer to the `instances` table
//     (CLAUDE.md Component ownership).
//   - `PrivateTmp=` MUST be `no` for the same reason as vmmd: with
//     `=yes`, schedd.sock lands inside schedd's per-mount-namespace tmpfs
//     and imaged (which dials from its own mount ns) gets "no such file
//     or directory" even though `ss -lnx` shows the LISTEN entry
//     (run 30839233808). schedd does NOT declare RuntimeDirectory=faas;
//     it inherits the bind-mount from vmmd's declaration via
//     ReadWritePaths=/run/faas.
//
// See ADR-078 for the migration that wiped this from the unit body.
//
// Issue #585 / ADR-127 — sealed.env is apid-only. schedd keeps compute-db.env
// (DATABASE_URL) + loads the internal-svc sealed blob via a per-daemon
// EnvironmentFile=/etc/faas/secrets/schedd/schedd.env (0400 root:root);
// the file holds `FAAS_INTERNAL_SVC_KEY_SEALED_BLOB=<base64-of-age-ciphertext>`,
// a content-shaped env var that the loader at cmd/schedd/internal_svc_minter.go:127
// expects via os.Getenv (NOT a path). The LoadCredential+%d/ pattern is for
// PATH-shaped env vars only — using it for content would set the env var
// to a tmpfs path string and break the unseal call. FAAS_NODE_NAME +
// FAAS_GATEWAY_SYNTH_TARGET are operator-set via the ansible 99-faas-node-name.conf
// drop-in (role-specific; not in this unit) so the same daemon binary
// ships across fsn-1 / fsn-2.
func UnitSchedd() daemonunit.Unit {
	return daemonunit.Unit{
		Description: "onebox-faas schedd — scheduler + lifecycle owner",
		// faas-schedd.socket is opt-in: the control-plane role adds
		// Wants=/After= on it, with the matching listen address, in a
		// drop-in when faas_schedd_listen_addr is set (ADR-1736).
		After: []string{"network.target", "postgresql.service", "faas-cp.slice", "faas-brokerq.slice"},
		Wants: []string{"faas-cp.slice", "faas-brokerq.slice"},
		// PostgreSQL is local on the control plane and remote on
		// compute-node schedds. Readiness owns the DATABASE_URL
		// dependency, so a missing local postgres unit must not prevent
		// the node-local daemon from starting.
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type:  "notify",
		User:  "faas-schedd",
		Group: "faas",
		ExecStartPre: []string{
			// The parent is root-owned 0750, so the unprivileged service
			// user cannot recreate this directory after host cleanup. The
			// '+' prefix elevates only this preparation command; ExecStart
			// still runs as faas-schedd with the full sandbox below.
			`+/usr/bin/install -d -o faas-schedd -g faas -m 0770 /var/lib/faas/oci-tmp`,
			// Private state that must survive a restart: the layers schedd
			// has verified (ADR-038 amendment). 0700 because a record lets
			// a verification skip hashing.
			`+/usr/bin/install -d -o faas-schedd -g faas -m 0700 /var/lib/faas/schedd`,
			// Apply the broker-egress tc qdisc on the brokerq
			// host interface before schedd starts polling. The
			// actual command is synthesised by
			// pkg/sched.BrokerTcCommands at first-boot from
			// FAAS_BROKER_EGRESS_MBIT — when EgressMbit == 0
			// the slice + ExecStartPre line are no-ops, matching
			// the Hobby / no-quota plan shape (ADR-118 §9).
			`/opt/faas/current/bin/schedd-brokerq-apply`,
		},
		ExecStart:  `/opt/faas/current/bin/schedd --config /etc/faas/schedd.toml`,
		Restart:    "on-failure",
		RestartSec: "2s",
		// ADR-190 / ADR-191: the main loop's stall budget is 60 s now
		// that Prime and the reconcile arms run on the bounded work
		// pool; the watchdog waits a further 120 s without pings
		// before restarting. The 2x relationship is pinned by
		// TestScheddWatchdogOutlastsMainLoopBudget.
		WatchdogSec: "120s",

		Slice: "faas-cp.slice",
		// Layer verification streams remote OCI blobs through the shared
		// cache. Linux charges the resulting dirty file-backed pages to
		// schedd until XFS writes them back, even though schedd's steady-state
		// anonymous memory is small. A production node hit the old 256M hard
		// limit with ~221M of file cache and OOM-killed the lifecycle owner.
		// Keep reclaim pressure at the original budget, but leave enough hard
		// headroom for bounded layer materialisation to finish and flush.
		MemoryHigh: "256M",
		MemoryMax:  "1G",
		// Read-only conntrack enumeration uses nfnetlink, which the kernel
		// gates behind CAP_NET_ADMIN. Keep the unit and capsDecl identical.
		CapabilityBoundingSet: []string{"CAP_NET_ADMIN"},
		AmbientCapabilities:   []string{"CAP_NET_ADMIN"},

		// Issue #585 / ADR-127: sealed.env dropped; per-daemon
		// schedd.env (FAAS_INTERNAL_SVC_KEY_SEALED_BLOB=<base64>)
		// loaded alongside compute-db.env. The optional '-' prefix
		// on both means a missing file at boot is non-fatal — the
		// loader then falls back to the plaintext-PEM path
		// (loadOrGenerateSchedKey).
		// Shared OCI storage is the authoritative snapshot/layer source on
		// multi-box deployments. The optional prefix keeps single-box/local
		// development bootable when storage.env has not been provisioned yet.
		EnvironmentFile: "-/etc/faas/compute-db.env -/etc/faas/secrets/schedd/schedd.env -/etc/faas/storage.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			{Key: "TMPDIR", Value: "/var/lib/faas/oci-tmp"},
			{Key: "FAAS_HOST_AGE_IDENTITY_PATH", Value: "%d/host.age"},
			{Key: "FAAS_SIGN_PUB", Value: "%d/faas_sign_pub"},
			// ADR-143: public-beta units enable the runtimes that their API
			// and CLI advertise. The vmmd JobColdBoot RPC and durable workflow
			// executor are both wired before the loop starts.
			{Key: "FAAS_JOBS_DISPATCH", Value: "1"},
			{Key: "FAAS_CI_INTERNAL_ENABLED", Value: "0"},
			{Key: "FAAS_CI_INTERNAL_ACCOUNTS", Value: ""},
			{Key: "FAAS_CI_GITHUB_ENABLED", Value: "0"},
			{Key: "FAAS_CI_DISPATCH_ENABLED", Value: "0"},
			{Key: "FAAS_CI_TRANSPORT_ENABLED", Value: "0"},
			{Key: "FAAS_CI_RUNTIME_URL", Value: ""},
			{Key: "FAAS_WORKFLOWS_ENABLED", Value: "1"},
			// ADR-489: run stored workflow integration steps through
			// outboundd (beta, 2026-11-21); outboundd sets the same switch.
			{Key: "FAAS_WORKFLOW_OUTBOUND_ENABLED", Value: "1"},
			// ADR-1189: fire the prewarm intents the API accepts (ADR-160);
			// without the drain they would stay pending.
			{Key: "FAAS_PREWARM_ENABLED", Value: "1"},
		},
		LoadCredential: []daemonunit.LoadCred{
			{Name: "fleet.age", Path: "/etc/faas/secrets/fleet.age"},
			{Name: "fleet.age.previous", Path: "/etc/faas/secrets/fleet.age.previous", Optional: true},
			{Name: "host.age", Path: "/etc/faas/secrets/host.age"},
			{Name: "host.age.previous", Path: "/etc/faas/secrets/host.age.previous", Optional: true},
			{Name: "faas_sign_pub", Path: "/etc/faas/secrets/sign-pub.pem"},
		},

		NoNewPrivileges:         true,
		ProtectSystem:           "strict",
		ProtectHome:             true,
		PrivateTmp:              daemonunit.BoolPtr(false), // inherits /run/faas via vmmd's bind-mount
		PrivateDevices:          true,
		ProtectKernelTunables:   true,
		ProtectKernelModules:    true,
		ProtectKernelLogs:       true,
		SystemCallLog:           syscallLogOutsideServiceSet(),
		ProtectControlGroups:    true,
		SystemCallArchitectures: "native",
		LockPersonality:         true,
		RestrictNamespaces:      true,
		RestrictRealtime:        true,
		RestrictSUIDSGID:        true,
		// AF_NETLINK is load-bearing: `conntrack -L` (pkg/sched/flowcount)
		// and the `ip`/`tc` calls in schedd-brokerq-apply talk to the
		// kernel over netlink. The flow counter fails open, so dropping
		// this family would not stop schedd; it would silently reap
		// instances that still hold open connections.
		RestrictAddressFamilies: []string{"AF_UNIX", "AF_INET", "AF_INET6", "AF_NETLINK"},
		ProtectHostname:         true,
		ProtectClock:            true,
		ProtectProc:             "invisible",

		ReadOnlyPaths:  []string{"/etc/faas"},
		ReadWritePaths: []string{"/run/faas", "/var/lib/faas", "/var/log/faas"},

		WantedBy: "multi-user.target",
	}
}
