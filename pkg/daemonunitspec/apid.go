// Package daemonunitspec is the per-daemon source of truth for the
// systemd unit files the one-box FaaS platform ships. Each UnitXxx()
// func returns a daemonunit.Unit with the canonical values cd-controlplane
// uses on the EX44 box.
//
// Companion package: pkg/daemonunit — Unit struct + Render / Decode / Diff.
//
// Adding a daemon: add a new spec file here + register it in registry.go
// with a Critical-or-best-effort classification. The generator picks
// the rest up at next `make generate` run.
package daemonunitspec

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/daemonunit"
)

// UnitApid is the canonical unit for faas-apid — public control-plane
// API (spec §4.1).
//
// Wipe-comments-load-bearing rationale that USED to live in the unit
// file body, now preserved here:
//
//   - apid and its private clone-worker mode receive the value-hash HMAC key
//     through LoadCredential. The worker loads fleet/host identities for clone
//     ciphertext and no session credential; other data-plane owners receive
//     only the identities their own unit declares. Private key contents never
//     enter their environments. The public recipient files
//     are credentials too because /etc/faas/secrets is intentionally
//     root-only; their contents are public, but an unprivileged daemon cannot
//     traverse that directory directly.
//   - The rotation-overlap LoadCredential (`:-` flag) on
//     `faas_host_age_identity_previous` is a no-op pre-rotation but
//     essential during the 30-day window after `gregale host-age rotate
//     --commit` (ADR-057); without it, MFA envelopes sealed under the
//     previous identity 503 CodeCapacity.
//   - FAAS_APID_ADVISORY_SOCK=/run/faas/apid.sock is the stateless-advisory
//     gRPC listener vmmd dials to forward guest-init fanotify batches
//     (Wave 0 PR-C / ADR-047).
//   - FAAS_APID_GITHUBD_BRIDGE_SOCK=/run/faas/apid-githubd.sock is the
//     build-enqueue bridge githubd dials for every push and pull-request
//     preview (issue #432 phase 5). Without it githubd refuses every build
//     and apid reports GitHub deploys unavailable (bug hunt #8 H8-10);
//     UnitGithubd sets the same path. ReadWritePaths includes /run/faas so
//     apid can bind it under ProtectSystem=strict.
//   - FAAS_STATUSPAGE_PATH points cmd/apid at the statuspage HTML under
//     /etc/faas; without this the alert-driven "degraded" pill never
//     renders.
//   - FAAS_DPA_PATH points the public account/DPA endpoints at the reviewed
//     artifact installed by the control-plane role.
//   - ReadWritePaths includes /var/lib/faas (audit HMAC keys + API key
//     store; PR-M.3 landed this), /var/log/faas, /var/spool/faas.
//
// See ADR-078 for the migration that wiped these from the unit body.
func UnitApid() daemonunit.Unit {
	return daemonunit.Unit{
		Description:           "onebox-faas apid — public control-plane API (spec §4.1)",
		Documentation:         "https://gregale.dev/docs/ops/apid",
		After:                 []string{"network.target", "postgresql.service", "faas-cp.slice", "faas-apid.socket"},
		Wants:                 []string{"faas-cp.slice"},
		Requires:              []string{"postgresql.service", "faas-apid.socket"},
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type: "notify",
		// `systemctl reload` hands off to a second generation that serves
		// new connections while this one finishes its own (ADR-1736).
		NotifyAccess: "main",
		ExecReload:   handoffReload,
		OOMPolicy:    "continue",
		User:         "faas-apid",
		Group:        "faas",
		ExecStart:    `/opt/faas/current/bin/apid --config /etc/faas/apid.toml`,
		Restart:      "on-failure",
		RestartSec:   "2s",
		// ADR-190: restart when the daemon stops pinging the systemd
		// watchdog (gated on pkg/wire.Liveness).
		WatchdogSec: "90s",

		// A reload runs two apid generations in this cgroup (ADR-1736); the
		// cap fits a spiking successor beside a draining predecessor, and
		// GOMEMLIMIT keeps each process near half (ADR 20261018132058).
		Slice:     "faas-cp.slice",
		MemoryMax: fmt.Sprintf("%dM", api.APIDMemoryMaxMB),

		// apid serves unix and high loopback ports; it never needs host
		// capabilities. Emit an empty bounding set so package defaults cannot
		// silently widen it.
		CapabilityBoundingSet: []string{},
		AmbientCapabilities:   []string{""},

		EnvironmentFile: "/etc/faas/sealed.env -/etc/faas/storage.env -/etc/faas/profiling.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			{Key: "GOMEMLIMIT", Value: fmt.Sprintf("%dMiB", api.APIDGoMemLimitMB)},
			// Operation artifacts and account exports spool to TMPDIR.
			// PrivateTmp puts /tmp on the host /tmp, tmpfs on some hosts,
			// where those bytes count against MemoryMax; the state
			// directory is on disk (bug hunt 2026-10-27 B5).
			{Key: "TMPDIR", Value: "/var/lib/faas-apid"},
			{Key: "FAAS_INTERNAL_MAIL_PRODUCER_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_OUTBOX_RECONCILIATION_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_VERIFICATION_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_PASSWORD_CHANGED_ALERT_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_PASSWORD_RESET_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MAGIC_LINK_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MFA_DISABLED_ALERT_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MFA_DISABLE_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_DEPLOYMENT_FAILED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_AGENT_RUN_DELIVERED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_SUBSCRIPTION_ENDED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_QUOTA_WARNING_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_NONPAYMENT_DELETION_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_ACCOUNT_SUSPENDED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_ACCOUNT_RESTORED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_CAP_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_RESTORE_SLOT_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_PLAN_EXCESS_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_AWAKE_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_SECRET_ROTATION_DUE_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_PAYMENT_FAILED_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MFA_ENABLED_ALERT_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_MFA_RECOVERY_ALERT_OUTBOX_ENABLED", Value: "0"},
			{Key: "FAAS_INTERNAL_MAIL_VERIFICATION_IDENTITY_PATH", Value: "%d/faas_mail_verification_identity"},
			{Key: "FAAS_INTERNAL_MAIL_VERIFICATION_PREVIOUS_IDENTITY_PATH", Value: "%d/faas_mail_verification_identity_previous"},
			{Key: "FAAS_BILLING_MODE", Value: "live"},
			{Key: "FAAS_SESSION_KEY", Value: "%d/faas_session_key"},
			{Key: "FAAS_HOST_AGE_IDENTITY_PATH", Value: "%d/faas_host_age_identity"},
			{Key: "FAAS_FLEET_AGE_IDENTITY_PATH", Value: "%d/faas_fleet_age_identity"},
			{Key: "FAAS_FLEET_AGE_RECIPIENT_PATH", Value: "%d/faas_fleet_age_recipient"},
			{Key: "FAAS_HOST_AGE_RECIPIENT_PATH", Value: "%d/faas_host_age_recipient"},
			{Key: "FAAS_HOST_HMAC_KEY_PATH", Value: "%d/faas_host_hmac_key"},
			{Key: "FAAS_LOG_ARCHIVE_CREDS_PATH", Value: "%d/faas_archive_creds"},
			{Key: "FAAS_APID_ADVISORY_SOCK", Value: "/run/faas/apid.sock"},
			{Key: "FAAS_APID_GITHUBD_BRIDGE_SOCK", Value: GithubdBridgeSocket},
			{Key: "FAAS_STATUSPAGE_PATH", Value: "/etc/faas/statuspage/index.html"},
			{Key: "FAAS_DPA_PATH", Value: "/etc/faas/dpa.md"},
			{Key: "FAAS_REALTIME_SOCKET", Value: "/run/faas/realtimed.sock"},
			// Realtime fair use (ADR-1323), set on every realtime node too.
			{Key: "FAAS_REALTIME_FAIR_USE_ENABLED", Value: "1"},
			// ADR-20261104132753: realtime delivered bytes count as the app's
			// egress; meterd reads them from the usage apid records.
			{Key: "FAAS_REALTIME_USAGE_ENABLED", Value: "1"},
			{Key: "FAAS_APP_TASK_API_ENABLED", Value: "0"},
			{Key: "FAAS_EXECUTION_API_ENABLED", Value: "0"},
			{Key: "FAAS_CI_INTERNAL_ENABLED", Value: "0"},
			{Key: "FAAS_CI_INTERNAL_ACCOUNTS", Value: ""},
			{Key: "FAAS_CI_GITHUB_ENABLED", Value: "0"},
			{Key: "FAAS_CI_GITHUB_CHECKS_ENABLED", Value: "0"},
			{Key: "FAAS_CI_EXECUTION_CHECKS_ENABLED", Value: "0"},
			{Key: "FAAS_CI_AUTOMATION_ENABLED", Value: "0"},
			{Key: "FAAS_CI_DISPATCH_ENABLED", Value: "0"},
			{Key: "FAAS_CI_WORKER_ENABLED", Value: "0"},
			{Key: "FAAS_CI_TRANSPORT_ENABLED", Value: "0"},
			{Key: "FAAS_CI_RETENTION_ENABLED", Value: "0"},
			{Key: "FAAS_CI_GCS_BUCKET", Value: ""},
			{Key: "FAAS_CI_RUNTIME_URL", Value: ""},
			{Key: "FAAS_WORKFLOWS_ENABLED", Value: "1"},
		},
		LoadCredential: []daemonunit.LoadCred{
			{Name: "faas_mail_verification_identity", Path: "/etc/faas/secrets/internal-mail/producer-verification.age", Optional: true},
			{Name: "faas_mail_verification_identity_previous", Path: "/etc/faas/secrets/internal-mail/producer-verification.age.previous", Optional: true},
			{Name: "faas_session_key", Path: "/etc/faas/secrets/session.key"},
			{Name: "faas_host_age_identity", Path: "/etc/faas/secrets/host.age"},
			{Name: "faas_host_age_identity_previous", Path: "/etc/faas/secrets/host.age.previous", Optional: true},
			{Name: "faas_fleet_age_identity", Path: "/etc/faas/secrets/fleet.age"},
			{Name: "faas_fleet_age_identity_previous", Path: "/etc/faas/secrets/fleet.age.previous", Optional: true},
			{Name: "faas_fleet_age_recipient", Path: "/etc/faas/secrets/fleet.age.pub"},
			{Name: "faas_host_age_recipient", Path: "/etc/faas/secrets/host.age.pub"},
			{Name: "faas_host_hmac_key", Path: "/etc/faas/secrets/host.hmac.key"},
			{Name: "faas_archive_creds", Path: "/etc/faas/secrets/storage-box/archive-creds.json", Optional: true},
		},

		NoNewPrivileges:         true,
		ProtectSystem:           "strict",
		ProtectHome:             true,
		PrivateTmp:              daemonunit.BoolPtr(true),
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
		RestrictAddressFamilies: []string{"AF_UNIX", "AF_INET", "AF_INET6"},
		ProtectHostname:         true,
		ProtectClock:            true,
		ProtectProc:             "invisible",

		ReadOnlyPaths:  []string{"/etc/faas"},
		ReadWritePaths: []string{"/srv/fc", "/var/lib/faas", "/var/log/faas", "/var/spool/faas", "/run/faas"},
		StateDirectory: "faas-apid",

		WantedBy: "multi-user.target",
	}
}
