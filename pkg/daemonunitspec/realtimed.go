package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitRealtimed is the canonical unit for the managed realtime connection
// owner. The daemon terminates WebSockets on a private Unix socket; the
// gateway's reserved namespace forwards to it, so no public listener or VM
// capability is required here.
func UnitRealtimed() daemonunit.Unit {
	return daemonunit.Unit{
		Description:   "onebox-faas realtimed — managed realtime connection owner",
		Documentation: "https://gregale.dev/docs/ops/realtime",
		// faas-realtimed.socket is opt-in with gatewayd-internal's
		// (faas_compute_durable_listeners, ADR-1736).
		After: []string{"faas-cp.slice", "faas-vmmd.service"},
		Wants: []string{"faas-cp.slice", "faas-vmmd.service"},

		// Type=notify lets `systemctl reload` hand off to a second
		// generation, which becomes the main process once ready (ADR-1736).
		Type:         "notify",
		NotifyAccess: "main",
		ExecReload:   handoffReload,
		OOMPolicy:    "continue",
		User:         "faas",
		Group:        "faas",
		ExecStart:    "/opt/faas/current/bin/realtimed",
		Restart:      "on-failure",
		RestartSec:   "2s",
		Slice:        FaasCPSlice,
		MemoryMax:    "512M",
		// A notify unit pings the watchdog from a live main loop (ADR-190).
		WatchdogSec: "60s",

		EnvironmentFile: "-/etc/faas/secrets/realtimed/realtimed.env -/etc/faas/otel.env",
		Environment: []daemonunit.KV{
			{Key: "FAAS_REALTIME_SOCKET", Value: "/run/faas/realtimed.sock"},
			// Fair use and the outbound budget (ADR-1323) keep realtimed inside
			// MemoryMax: without fair use the node cap stays 10,000 connections,
			// about 520 MB at ~52 KB each. apid sets fair use too.
			{Key: "FAAS_REALTIME_FAIR_USE_ENABLED", Value: "1"},
			// ADR-20261104132753: realtime delivered bytes count as the app's
			// egress; meterd reads them from the usage apid records.
			{Key: "FAAS_REALTIME_USAGE_ENABLED", Value: "1"},
			{Key: "FAAS_REALTIME_OUTBOUND_BUDGET_ENABLED", Value: "1"},
		},

		CapabilityBoundingSet:   []string{},
		AmbientCapabilities:     []string{""},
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
		ReadWritePaths: []string{"/run/faas", "/var/lib/faas/realtime-callbacks"},
		WantedBy:       "multi-user.target",
	}
}
