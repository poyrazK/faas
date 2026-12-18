package agents

import "strings"

// IsAgentPath matches routes gated by the agents capability, including
// artifact downloads under the owning app (ADR-20261027090010,
// ADR-20261030125501 §3 and §4, ADR-20261027090013, ADR-20261214153100).
func IsAgentPath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/v1/apps/"); ok {
		slug, tail, _ := strings.Cut(rest, "/")
		return slug != "" && strings.HasPrefix(tail, "agent-artifacts/")
	}
	for _, root := range []string{"/v1/agents", "/v1/agent-runs", "/v1/agent-callbacks", ToolsetPath, "/v1/sandboxes", "/v1/sandbox-snapshots", "/v1/sandbox-templates", "/v1/sandbox-jobs", "/v1/sandbox-sdk", "/v1/sandbox-job-definitions", "/v1/sandbox-pipelines"} {
		if rest, ok := strings.CutPrefix(path, root); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			return true
		}
	}
	return false
}
