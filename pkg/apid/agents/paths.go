package agents

import "strings"

// IsAgentPath matches /v1/apps/{slug}/session-agents, the agent sessions
// below /v1/apps/{slug}/workflows/{name}/agent-sessions, /v1/agents, /v1/agent-runs, /v1/agent-callbacks,
// /v1/agent-tools, /v1/sandboxes, /v1/sandbox-snapshots, /v1/sandbox-templates
// and everything below
// them: the routes of the
// agents capability (ADR-20261027090010, ADR-20261030125501 §3 and §4,
// ADR-20261027090013).
func IsAgentPath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/v1/apps/"); ok {
		parts := strings.SplitN(rest, "/", 5)
		if len(parts) >= 4 && parts[1] == "workflows" && parts[3] == "agent-sessions" {
			return true
		}
		if len(parts) >= 2 && parts[1] == "session-agents" && (len(parts) == 2 || parts[2] == "") {
			return true
		}
	}
	for _, root := range []string{"/v1/agents", "/v1/agent-runs", "/v1/agent-callbacks", ToolsetPath, "/v1/sandboxes", "/v1/sandbox-snapshots", "/v1/sandbox-templates", "/v1/sandbox-jobs"} {
		if rest, ok := strings.CutPrefix(path, root); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			return true
		}
	}
	return false
}
