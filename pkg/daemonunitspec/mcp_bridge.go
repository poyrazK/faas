package daemonunitspec

import "github.com/onebox-faas/faas/pkg/daemonunit"

// UnitMcpBridge returns the hosted management MCP server
// (ADR-20261026195952): mcp-bridged, serving https://api.<platform domain>/mcp
// behind gatewayd-public on loopback. Its state lives in Postgres under a
// lease; the independent state key arrives as a systemd credential. Agents'
// provisioning commands and uploads run the active release's gregale CLI as
// subprocesses with an empty private home, so the unit needs only a private
// /tmp, and a CLI release does not restart it. The default OAuth callbacks
// are the published Claude, ChatGPT, Google Antigravity and Glama ones plus
// loopback;
// an operator replaces ExecStart in a drop-in to change them.
// Metrics are on 127.0.0.1:9110 (the flag's default). The connection admin
// socket sits in a 0700 runtime directory the service user owns: operators
// list and revoke connections as that user with gregale mcp connections.
func UnitMcpBridge() daemonunit.Unit {
	return daemonunit.Unit{
		Description:           "Gregale hosted management MCP server",
		Documentation:         "https://gregale.dev/docs/mcp",
		After:                 []string{"network-online.target", "postgresql.service", "faas-apid.service", "faas-cp.slice"},
		Wants:                 []string{"faas-cp.slice", "faas-apid.service"},
		Requires:              []string{"postgresql.service"},
		StartLimitIntervalSec: "60s",
		StartLimitBurst:       "5",

		Type:  "simple",
		User:  "faas-mcp-bridge",
		Group: "faas",
		ExecStart: `/opt/faas/current/bin/mcp-bridged --state-key-file %d/faas_mcp_bridge_state_key --admin-socket /run/faas-mcp-bridge/admin.sock` +
			` --oauth-redirect-uri https://claude.ai/api/mcp/auth_callback --oauth-redirect-uri https://claude.com/api/mcp/auth_callback` +
			` --oauth-redirect-uri https://chatgpt.com/connector_platform_oauth_redirect` +
			` --oauth-redirect-uri https://antigravity.google/oauth-callback` +
			// Glama's connector (its health checks, tool index and users'
			// connections) and its MCP Inspector, as their published client
			// metadata documents list them.
			` --oauth-redirect-uri https://glama.ai/api/app/mcp/oauth/callback` +
			` --oauth-redirect-uri https://glama.ai/mcp/inspector/oauth/callback` +
			` --oauth-redirect-uri http://localhost/callback --oauth-redirect-uri http://127.0.0.1/callback` +
			// Cursor returns through its private-use scheme; VS Code through
			// vscode.dev or a loopback root on an ephemeral port; Windsurf
			// through a loopback /oauth/callback on an ephemeral port.
			` --oauth-redirect-uri cursor://anysphere.cursor-mcp/oauth/callback` +
			` --oauth-redirect-uri https://vscode.dev/redirect --oauth-redirect-uri http://127.0.0.1/ --oauth-redirect-uri http://127.0.0.1` +
			` --oauth-redirect-uri http://127.0.0.1/oauth/callback` +
			// Hosts match exactly, and clients built on the MCP TypeScript
			// SDK (mcp-remote among them) return to localhost rather than
			// 127.0.0.1, so each loopback callback is listed for both.
			` --oauth-redirect-uri http://localhost/ --oauth-redirect-uri http://localhost` +
			` --oauth-redirect-uri http://localhost/oauth/callback` +
			// Uploads and plan directories live on the state disk, not in the
			// private /tmp, which may be tmpfs inside the 1G memory limit; the
			// bridge bounds the bytes it stages there (bug hunt H92).
			` --upload-dir /var/lib/faas-mcp-bridge/uploads`,
		Restart:    "on-failure",
		RestartSec: "2s",

		RuntimeDirectory:     "faas-mcp-bridge",
		RuntimeDirectoryMode: "0700",
		StateDirectory:       "faas-mcp-bridge",
		StateDirectoryMode:   "0700",

		Slice:     FaasCPSlice,
		MemoryMax: "1G",
		TasksMax:  "256",

		EnvironmentFile: "-/etc/faas/compute-db.env",
		LoadCredential: []daemonunit.LoadCred{
			{Name: "faas_mcp_bridge_state_key", Path: "/etc/faas/secrets/mcp-bridge/state.key"},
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

		ReadOnlyPaths: []string{"/etc/faas"},

		WantedBy: "multi-user.target",
	}
}
