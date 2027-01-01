package api

import (
	"net/http"
	"strings"
	"testing"
)

// A limit error says the limit in a customer's words; the limits.go entry
// stays in it for looking the limit up.
func TestErrAgentLimitSaysTheLimitInPlainWords(t *testing.T) {
	for name, tc := range map[string]struct {
		limit         string
		max, observed int
		title, detail string
		status        int
	}{
		"queue":           {"AgentRunQueuedPerAccount", 2, 2, "Plan limit reached", "The free plan allows 2 sandboxes and agent runs waiting to start, and 2 are waiting now; try again when one starts (limit AgentRunQueuedPerAccount).", http.StatusTooManyRequests},
		"lifetime":        {"SandboxMaxLifetimeSec", 1800, 3600, "Sandbox limit reached", "The free plan allows a sandbox lifetime of 1800 seconds; this request needs 3600 (limit SandboxMaxLifetimeSec).", http.StatusForbidden},
		"not in the plan": {"SandboxPersistentMax", 0, 1, "Sandbox limit reached", "The free plan does not include persistent sandboxes (limit SandboxPersistentMax).", http.StatusForbidden},
		// What a Free create asking for a paid feature answers
		// (planFeatureLimit): it read "allows SandboxDockerEnabled of 0".
		"docker":    {"SandboxDockerEnabled", 0, 1, "Sandbox limit reached", "The free plan does not include Docker in a sandbox (limit SandboxDockerEnabled).", http.StatusForbidden},
		"web":       {"SandboxWebDistinctDomains", 0, 1, "Sandbox limit reached", "The free plan does not include the web network mode (limit SandboxWebDistinctDomains).", http.StatusForbidden},
		"browser":   {"SandboxBrowserActionsMax", 0, 1, "Sandbox limit reached", "The free plan does not include the sandbox browser (limit SandboxBrowserActionsMax).", http.StatusForbidden},
		"own image": {"AgentImageLayerMaxMB", 0, 1, "Plan limit reached", "The free plan does not include your own images (limit AgentImageLayerMaxMB).", http.StatusForbidden},
		"snapshot":  {"SandboxSnapshotBytesPerAccount", 0, 1, "Sandbox limit reached", "The free plan does not include sandbox snapshots (limit SandboxSnapshotBytesPerAccount).", http.StatusForbidden},
		// A limit only agent runs meet keeps its title; bytes read as MiB.
		"runs a day":     {"AgentRunsPerDay", 5, 5, "Agent limit reached", "The free plan allows 5 agent runs a day, and 5 ran today (limit AgentRunsPerDay).", http.StatusTooManyRequests},
		"snapshot bytes": {"SandboxSnapshotBytesPerAccount", 10 << 30, 10<<30 + 1, "Sandbox limit reached", "The free plan allows 10240 MiB of saved sandbox snapshots; this request needs 10241 (limit SandboxSnapshotBytesPerAccount).", http.StatusForbidden},
		"no entry":       {"SandboxSomethingNew", 3, 4, "Sandbox limit reached", "The free plan allows SandboxSomethingNew of 3; this request needs 4.", http.StatusForbidden},
	} {
		p := ErrAgentLimit(PlanFree, tc.limit, tc.max, tc.observed)
		if p.Title != tc.title || p.Detail != tc.detail || p.Status != tc.status || p.Code != CodeAgentLimit {
			t.Errorf("%s: %d %q %q", name, p.Status, p.Title, p.Detail)
		}
	}
	for limit, w := range agentLimitWords {
		if strings.Count(w.allows, "%d") > 1 || strings.Count(w.held, "%d") > 1 || (w.held != "" && w.allows == "") || (w.allows == "" && w.feature == "") {
			t.Errorf("%s: a malformed entry %+v", limit, w)
		}
	}
}
