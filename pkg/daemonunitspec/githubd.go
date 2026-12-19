package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitGithubd is the canonical unit for faas-githubd — GitHub App
// integration daemon (ADR-046, issue #419).
//
// Wipe-comments-load-bearing rationale:
//
//   - githubd reads the host X25519 private half to authenticate GitHub
//     webhook payloads under the App's signing key. The on-disk file is
//     /etc/faas/secrets/host.age, mode 0400 root:root (spec §11).
//     Like apid, githubd does NOT open the on-disk file directly —
//     systemd copies it into the unit's credential dir (owned by
//     faas:faas) under the %d/faas_host_age_identity path.
//
//     Note: githubd does NOT have a rotation-overlap credential today.
//     apid needs both identities during a 30-day rotate window; githubd
//     reads only the current identity. A future PR may add a similar
//     `:-` LoadCredential for parity; tracked but not blocking.
//
//   - ReadWritePaths=/run/faas is REQUIRED: githubd owns the
//     /run/faas/githubd.sock that the GitHub App webhook handler
//     (apid's /githubd proxy) dials. Without /run/faas in
//     ReadWritePaths, githubd fails to bind the socket with EACCES
//     (PR-E landed this).
//
//   - ReadWritePaths=/var/lib/faas: githubd writes /var/lib/faas
//     attribution hmac key + the github-bot pool credentials.
//
//   - FAAS_APID_GITHUBD_BRIDGE_SOCK is apid's build-enqueue bridge, the
//     same path UnitApid binds. Unset, githubd's stub refuses every push
//     and preview build (bug hunt #8 H8-10).
//
// See ADR-078 for the migration that wiped these from the unit body.
//
// Issue #585 / ADR-127 — sealed.env is apid-only; githubd loads the
// GitHub App credentials (FAAS_GITHUB_APP_ID / CLIENT_ID / CLIENT_SECRET /
// WEBHOOK_SECRET) from /etc/faas/secrets/githubd/githubd.env (0400
// root:root). Private identities, the public fleet recipient, and the App
// PEM are delivered via LoadCredential= so User=faas never needs search
// permission on the root-only /etc/faas/secrets directory.
// GithubdBridgeSocket is the unix socket apid serves the githubd build-enqueue
// bridge on and githubd dials. Both units set it to this one path.
const GithubdBridgeSocket = "/run/faas/apid-githubd.sock"

func UnitGithubd() daemonunit.Unit {
	return daemonunit.Unit{
		Description:           "onebox-faas githubd — GitHub App integration",
		After:                 []string{"network.target", "postgresql.service", "faas-cp.slice"},
		Wants:                 []string{"faas-cp.slice"},
		Requires:              []string{"postgresql.service"},
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type:       "notify",
		User:       "faas",
		Group:      "faas",
		ExecStart:  `/opt/faas/current/bin/githubd --config /etc/faas/githubd.toml`,
		Restart:    "on-failure",
		RestartSec: "2s",
		// ADR-190: restart when the daemon stops pinging the systemd
		// watchdog (gated on pkg/wire.Liveness).
		WatchdogSec: "120s",

		Slice:                 "faas-cp.slice",
		MemoryMax:             "256M",
		CapabilityBoundingSet: []string{},
		AmbientCapabilities:   []string{""},

		EnvironmentFile: "-/etc/faas/compute-db.env -/etc/faas/secrets/githubd/githubd.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			{Key: "FAAS_CI_INTERNAL_ENABLED", Value: "0"},
			{Key: "FAAS_CI_INTERNAL_ACCOUNTS", Value: ""},
			{Key: "FAAS_CI_GITHUB_ENABLED", Value: "0"},
			{Key: "FAAS_CI_GITHUB_CHECKS_ENABLED", Value: "0"},
			{Key: "FAAS_CI_EXECUTION_CHECKS_ENABLED", Value: "0"},
			{Key: "FAAS_CI_AUTOMATION_ENABLED", Value: "0"},
			{Key: "FAAS_HOST_AGE_IDENTITY_PATH", Value: "%d/faas_fleet_age_identity"},
			{Key: "FAAS_HOST_AGE_PUB", Value: "%d/faas_fleet_age_recipient"},
			{Key: "FAAS_GITHUB_APP_KEY_PATH", Value: "%d/faas_github_app_key_unit"},
			{Key: "FAAS_APID_GITHUBD_BRIDGE_SOCK", Value: GithubdBridgeSocket},
		},
		LoadCredential: []daemonunit.LoadCred{
			{Name: "faas_fleet_age_identity", Path: "/etc/faas/secrets/fleet.age"},
			{Name: "faas_fleet_age_identity_previous", Path: "/etc/faas/secrets/fleet.age.previous", Optional: true},
			{Name: "faas_host_age_identity", Path: "/etc/faas/secrets/host.age"},
			{Name: "faas_fleet_age_recipient", Path: "/etc/faas/secrets/fleet.age.pub"},
			// Keep this credential ID distinct from the legacy Ansible
			// 90-faas-github-app-key.conf drop-in so upgraded hosts can load
			// both definitions safely until that compatibility file is retired.
			{Name: "faas_github_app_key_unit", Path: "/etc/faas/secrets/githubd/app.pem"},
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
		ReadWritePaths: []string{"/var/log/faas", "/var/lib/faas", "/run/faas"},

		WantedBy: "multi-user.target",
	}
}
