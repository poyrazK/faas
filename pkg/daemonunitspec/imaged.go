package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitImaged is the canonical unit for faas-imaged — OCI + rootfs layer
// builder (spec §4.6, ADR-003, ADR-005, ADR-053).
//
// Post-DEPLOY-1 / ADR-075 architecture: cap_sys_admin no longer lives on
// this daemon. The parent-ref overlay mount is an RPC to vmmd
// (pkg/imaged/vmmclient.go → MountOverlayParent on the vmmdgrpc unix
// socket); vmmd does the mount under cap_sys_admin. imaged now runs
// with a CapabilityBoundingSet that EXCLUDES cap_sys_admin, and the
// AmbientCapabilities=cap_sys_admin directive that PR-F added is GONE. It
// retains only CAP_CHOWN and CAP_DAC_OVERRIDE as ambient capabilities: OCI
// layer extraction must materialise customer-declared uid/gid ownership and
// then keep traversing restrictive directories (for example distroless'
// root-owned 0700 /home/nonroot) while the daemon itself remains the
// unprivileged faas-imaged user.
//
// Wipe-comments-load-bearing rationale:
//
//   - The CapabilityBoundingSet listed below is what imaged LEGITIMATELY
//     needs (setuid/setgid for OCI user-ns, dac_override for parent
//     staging, kill for SIGTERM, sys_chroot for builderd's chroot paths).
//     cap_sys_admin is the load-bearing omission — that's the architectural
//     boundary.
//   - FAAS_BASE_STAGING_ROOT=/dev/shm/faas-base-staging: tmpfs staging
//     for the parent-ref overlay. The kernel rejects overlay mounts whose
//     upper fs doesn't support tmpfile; host /tmp is ext4 on cd-controlplane
//     EX44, /dev/shm is tmpfs. This is the regression that broke every
//     cd-controlplane deploy 2026-08-04 → 2026-08-05 (PR-K.2 + ADR-053).
//   - ReadWritePaths covers the per-fc path: /srv/fc/{snap,base,sigs} +
//     /dev/shm/faas-base-staging + logs/spool, plus the shared Grype DB
//     cache so an expired vulnerability database can refresh under the
//     systemd sandbox. /srv/fc/sigs was missed when ADR-038 landed and
//     crash-looped imaged on the DO box.
//
// See ADR-078 for the migration that wiped these from the unit body.
//
// Issue #585 / ADR-127 — sealed.env is apid-only; imaged keeps compute-db.env
// (DATABASE_URL) but no longer inherits the full sealed.env. The host.age
// identity is delivered via LoadCredential= (the env var holds the
// %d/<name> tmpfs path), the same pattern apid uses. FAAS_BUILDER_BASE_REF
// is informational on the imaged path — the v1 sealed.env.example comment
// notes that the operator MUST pin a digest; the TOML form remains the
// canonical source for typed config (cmd/imaged/main.go:392-401).
func UnitImaged() daemonunit.Unit {
	return daemonunit.Unit{
		Description:           "onebox-faas imaged — image/snapshot orchestrator (spec §4.6, ADR-003, ADR-005)",
		Documentation:         "https://gregale.dev/docs/ops/imaged",
		After:                 []string{"network.target", "faas-cp.slice", "faas-vmmd.service"},
		Wants:                 []string{"faas-cp.slice", "faas-vmmd.service"},
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type:       "notify",
		User:       "faas-imaged",
		Group:      "faas",
		ExecStart:  `/opt/faas/current/bin/imaged --config /etc/faas/imaged.toml`,
		Restart:    "on-failure",
		RestartSec: "2s",
		// ADR-190: OCI pull/extract work runs off the runtime loop; the
		// budget only needs to outlast a stop-the-world pause.
		WatchdogSec: "300s",
		// imaged reconciles every runtime base assigned to the node before
		// sd_notify(READY=1). A new generation can require OCI downloads,
		// extraction, content validation and vulnerability scans, and the
		// agent drives (the 4.7 GB agent base and the 1.8 GB sandbox
		// desktop) are staged here too: the release pre-stage leaves them to
		// the serving imaged. On the rc.415 roll (2026-12-20) the first node
		// rebuilt both for the release's guest-init in about 26 minutes and
		// the second fetched and verified the new copies in about 13; at 20
		// minutes systemd killed bhs-2's healthy reconciliation and failed
		// the node roll. Keep systemd from killing a healthy reconciliation.
		TimeoutStartSec: "45min",

		Slice: "faas-cp.slice",
		// imaged is bounded by its slice, as vmmd is. Its own memory is
		// small (about 50 MB, above 2 GB only while mkfs.ext4 converts the
		// Go runtime base); what grows is page cache, above all the 3.4 GB
		// Grype vulnerability database every scan reads. A 4G cap kept
		// evicting that database: on 2026-10-31 a compute node at 4G hit
		// the cap 129,649 times and Grype took p50 78 s / p90 336 s, while
		// the other node, bounded only by this 6G slice, took 8.9 s / 60 s.
		// Page cache is reclaimable, so under slice pressure the kernel
		// takes it back before vmmd or a builder VM runs short.
		MemoryMax: FaasCPSliceMemoryMax,

		// DEPLOY-1 erased cap_sys_admin; the parent-ref mount is an RPC to
		// vmmd now. CAP_CHOWN preserves OCI uid/gid metadata. CAP_DAC_OVERRIDE
		// is required after that ownership transfer so the unprivileged daemon
		// can inspect and package customer-owned 0700 directory trees. The
		// systemd filesystem sandbox still limits which host paths are writable.
		// CAP_FOWNER is required by the Grype scan path: debugfs restores
		// the base ext4's root ownership on the extracted copy via
		// CAP_CHOWN, so the chmod that makes it readable needs ownership
		// or CAP_FOWNER. Without it every scan wrote the fail-closed
		// CRITICAL=9999 sidecar and vmmd refused to boot any VM.
		AmbientCapabilities: []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER"},

		CapabilityBoundingSet: []string{
			"cap_chown",
			"cap_dac_override",
			"cap_fowner",
			"cap_fsetid",
			"cap_kill",
			"cap_setgid",
			"cap_setuid",
			"cap_setpcap",
			"cap_net_bind_service",
			"cap_sys_chroot",
		},

		// Issue #585 / ADR-127: sealed.env dropped; compute-db.env carries
		// DATABASE_URL and storage.env carry the shared OCI snapshot/layer
		// backend. imaged-storage.env is loaded afterwards so only imaged gets
		// the write/delete lifecycle credential; request-serving daemons keep
		// the read-only pull credential from storage.env. The optional '-'
		// prefix keeps image-seeded nodes bootable before provisioning.
		// profiling.env carries FAAS_PROFILING_ENABLED, which decides whether
		// an app's continuous profiling setting reaches its guest (ADR-819).
		EnvironmentFile: "-/etc/faas/compute-db.env -/etc/faas/storage.env -/etc/faas/imaged-storage.env -/etc/faas/runtime-bases.env -/etc/faas/profiling.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			// ProtectSystem=strict makes the host /tmp read-only. Keep OCI
			// layer verification and upload scratch on the writable base disk.
			{Key: "TMPDIR", Value: "/srv/fc/base"},
			{Key: "FAAS_BASE_STAGING_ROOT", Value: "/dev/shm/faas-base-staging"},
			{Key: "FAAS_BASE_EXTRACT_ROOT", Value: "/srv/fc/base-staging"},
			{Key: "FAAS_BASE_TMP_ROOT", Value: "/srv/fc/base"},
			{Key: "FAAS_HOST_AGE_IDENTITY_PATH", Value: "%d/faas_fleet_age_identity"},

			// Per-runtime function runner binaries (spec §4.9). imaged
			// stages the runner into the app layer at
			// /usr/local/bin/faas-runner when a deployment's app_type is
			// `function`; without a path it refuses the build with
			// "function runner binary not configured for runtime X".
			//
			// These were never wired. deploy/packer/scripts/compile-runners.sh
			// builds the binaries and the image ships them at
			// /opt/faas/current/bin/runners/<runtime>/faas-runner, and
			// cmd/imaged/main.go has read FAAS_FUNCTION_RUNNER_<RUNTIME>
			// since M6 — but nothing ever set the variables, so EVERY
			// function deploy failed at build time on every node. Observed
			// 2026-09-03: `gregale deploy --template function-node` fails
			// with the message above, and basic-node-fn had accumulated 26
			// consecutive failed deployments and lost its live deployment
			// entirely, 404ing every wake.
			//
			// The only prior reference to the wiring is a comment in
			// deploy/lima/faas-metal.yaml calling it an "M8 PR" follow-up
			// that never landed.
			//
			// imaged os.Stat()s each path at boot and returns a startup
			// error if one is missing, so a bad path fails loudly rather
			// than silently reproducing this bug. Runtime list and env-var
			// names are the closed set in cmd/imaged/main.go:441-446; keep
			// them in lockstep.
			{Key: "FAAS_FUNCTION_RUNNER_NODE22", Value: "/opt/faas/current/bin/runners/node22/faas-runner"},
			{Key: "FAAS_FUNCTION_RUNNER_NODE24", Value: "/opt/faas/current/bin/runners/node24/faas-runner"},
			{Key: "FAAS_FUNCTION_RUNNER_PYTHON312", Value: "/opt/faas/current/bin/runners/python312/faas-runner"},
			{Key: "FAAS_FUNCTION_RUNNER_PYTHON313", Value: "/opt/faas/current/bin/runners/python313/faas-runner"},
			{Key: "FAAS_FUNCTION_RUNNER_GO124", Value: "/opt/faas/current/bin/runners/go124/faas-runner"},
			{Key: "FAAS_FUNCTION_RUNNER_GO124_ALPINE", Value: "/opt/faas/current/bin/runners/go124-alpine/faas-runner"},
		},
		LoadCredential: []daemonunit.LoadCred{
			{Name: "faas_fleet_age_identity", Path: "/etc/faas/secrets/fleet.age"},
			{Name: "faas_fleet_age_identity_previous", Path: "/etc/faas/secrets/fleet.age.previous", Optional: true},
			{Name: "faas_host_age_identity", Path: "/etc/faas/secrets/host.age"},
		},

		NoNewPrivileges:       true,
		ProtectSystem:         "strict",
		ProtectHome:           true,
		PrivateTmp:            daemonunit.BoolPtr(true),
		ProtectKernelTunables: true,
		ProtectKernelModules:  true,
		ProtectKernelLogs:     true,
		SystemCallLog:         syscallLogOutsideServiceSet(),
		ProtectControlGroups:  true,
		// Two directives of the standard set are left out on purpose:
		//
		//   - RestrictSUIDSGID: staging a runtime base restores the setuid
		//     bit on files the base image ships that way
		//     (pkg/rootfs/base_setuid.go). The directive would fail every
		//     base build.
		//   - PrivateDevices: it replaces /dev with a private mount, and
		//     imaged reads the overlay vmmd mounts for it under
		//     /dev/shm/faas-base-staging. Whether that mount still reaches
		//     a private /dev has not been tested on a host.
		//
		// ProtectClock still closes the device policy (it implies
		// DeviceAllow=char-rtc), so imaged cannot open a host disk even
		// with CAP_DAC_OVERRIDE. Its helpers (mkfs.ext4, debugfs, e2fsck,
		// grype, syft, cosign) work on regular files only.
		SystemCallArchitectures: "native",
		LockPersonality:         true,
		RestrictNamespaces:      true,
		RestrictRealtime:        true,
		// AF_NETLINK stays allowed for the third-party scanners: a failed
		// Grype run writes the fail-closed sidecar and vmmd then refuses
		// to boot the artifact.
		RestrictAddressFamilies: []string{"AF_UNIX", "AF_INET", "AF_INET6", "AF_NETLINK"},
		ProtectHostname:         true,
		ProtectClock:            true,
		ProtectProc:             "invisible",

		ReadOnlyPaths: []string{"/etc/faas"},
		ReadWritePaths: []string{
			"/srv/fc/snap", "/srv/fc/base", "-/srv/fc/run-environments", "/srv/fc/base-staging", "/srv/fc/scans", "/srv/fc/sigs",
			"/var/log/faas", "/var/spool/faas", "/var/lib/faas/cache", "/var/lib/faas/grype", "/var/cache/faas/builds/.leases",
			"/dev/shm/faas-base-staging",
		},

		WantedBy: "multi-user.target",
	}
}
