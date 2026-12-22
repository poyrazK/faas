package mcpmanagement

// adr: 20261214155209 §3 — gregale_sandbox_stats answers a session's usage
// and estimate, adds live stats only while it runs, and never resumes a
// paused session.

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxStatsTool(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)

	out := callTool(t, ctx, cs, sandboxStatsTool, map[string]any{"sandbox_id": "sbx-ready"}, false)
	var usage api.SandboxUsage
	if err := json.Unmarshal(out["usage"], &usage); err != nil || usage.Estimate.AmountMillicents != 2500 || usage.Estimate.Billed {
		t.Fatalf("usage = %s (%v)", out["usage"], err)
	}
	var live api.SandboxStats
	if err := json.Unmarshal(out["live"], &live); err != nil || live.Current == nil || live.Current.CPUPercent != 29 || len(live.History) != 0 {
		t.Fatalf("live = %s (%v)", out["live"], err)
	}

	out = callTool(t, ctx, cs, sandboxStatsTool, map[string]any{"sandbox_id": "sbx-ready", "history": true}, false)
	if err := json.Unmarshal(out["live"], &live); err != nil || len(live.History) != sandboxStatsHistoryMax ||
		live.History[len(live.History)-1].CPUPercent != 29 {
		t.Fatalf("live with history = %d samples (%v)", len(live.History), err)
	}

	reads := f.statsReads
	out = callTool(t, ctx, cs, sandboxStatsTool, map[string]any{"sandbox_id": "sbx-paused"}, false)
	if stringField(t, out, "state") != "paused" || out["live"] != nil || f.statsReads != reads {
		t.Fatalf("paused = %v", out)
	}
	for _, p := range f.dataAuth {
		if p == "" {
			t.Fatal("a data call went without the session token")
		}
	}
}
