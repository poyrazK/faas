package agents

import "strings"

// IsAgentPath matches routes gated by the agents capability, including
// artifact downloads under the owning app, /v1/apps/{slug}/session-agents
// and the agent sessions below /v1/apps/{slug}/workflows/{name}/agent-sessions
// (ADR-20261027090010, ADR-20261030125501 §3 and §4, ADR-20261027090013,
// ADR-20261214153100), and what agents' customers connect
// (ADR-20261027090017).
func IsAgentPath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/v1/apps/"); ok {
		slug, tail, _ := strings.Cut(rest, "/")
		if slug == "" {
			return false
		}
		if strings.HasPrefix(tail, "agent-artifacts/") || tail == "session-agents" || tail == "session-agents/" {
			return true
		}
		parts := strings.SplitN(tail, "/", 4)
		return len(parts) >= 3 && parts[0] == "workflows" && parts[2] == "agent-sessions"
	}
	for _, root := range []string{"/v1/agents", "/v1/agent-runs", "/v1/agent-score", "/v1/agent-telemetry", "/v1/agent-traces", "/v1/run-summaries", "/v1/agent-trace-stats", "/v1/agent-trace-settings", "/v1/agent-conversations", "/v1/agent-chat", "/v1/agent-callbacks", ToolsetPath, "/v1/sandboxes", "/v1/desktop-runs", "/v1/desktop-run-batches", "/v1/desktop-run-schedules", "/v1/browser-runs", "/v1/browser-recipes", "/v1/browser-run-batches", "/v1/browser-run-schedules", "/v1/sandbox-snapshots", "/v1/sandbox-templates", "/v1/sandbox-jobs", "/v1/sandbox-sdk", "/v1/sandbox-job-definitions", "/v1/sandbox-pipelines", "/v1/oauth-clients", "/v1/tenant-connections"} {
		if rest, ok := strings.CutPrefix(path, root); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			return true
		}
	}
	return false
}
