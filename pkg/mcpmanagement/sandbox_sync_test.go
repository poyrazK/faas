package mcpmanagement

// adr: 20261218140941 slice 5 — gregale_sync_sandbox_workspace runs the
// serving CLI's `sandbox session sync` on a local connection only, and a
// conflict reaches the agent as applied=false with the conflicting paths.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxSyncTool(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var calls [][]string
	conflict, bulk := false, false
	cli := func(_ context.Context, args []string, _ []byte) (LocalCLIResult, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, args)
		if bulk {
			data, _ := json.Marshal(api.NewProblem(409, api.CodeSandboxSyncBulkDelete, "Sync would delete many files", "60 of 60 synced files"))
			return LocalCLIResult{ExitCode: 1, Stderr: data}, nil
		}
		if conflict {
			p := api.NewProblem(409, api.CodeSandboxSyncConflict, "Sync conflict", "1 path changed on both sides")
			p.SyncConflicts = []api.SandboxSyncConflict{{Path: "main.go", Local: "f:aa", Remote: "f:bb", Base: "f:cc"}}
			data, _ := json.Marshal(p)
			return LocalCLIResult{ExitCode: 1, Stderr: data}, nil
		}
		return LocalCLIResult{Stdout: []byte(`{"sandbox_id":"sbx-1","applied":true,"pushed":{"written":2,"deleted":0,"bytes":10}}`)}, nil
	}
	cs, ctx := newLocalFixture(t, true, "").connect(t, true, func(o *Options) { o.LocalCLI = cli })
	if !listedTools(t, ctx, cs)[sandboxSyncTool] {
		t.Fatal("the sync tool is not listed on a local connection with writes")
	}
	out := callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir, "to": "/workspace/app",
		"direction": "push", "on_conflict": "local", "no_git": true}, false)
	if string(out["applied"]) != "true" {
		t.Fatalf("result = %v", out)
	}
	want := []string{"sandbox", "session", "sync", "sbx-1", dir, "--to", "/workspace/app", "--direction", "push", "--on-conflict", "local", "--git=false"}
	if !slices.Equal(calls[0], want) {
		t.Fatalf("cli args = %v, want %v", calls[0], want)
	}
	conflict = true
	out = callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir}, false)
	if string(out["applied"]) != "false" || !strings.Contains(string(out["code"]), api.CodeSandboxSyncConflict) || !strings.Contains(string(out["conflicts"]), "main.go") {
		t.Fatalf("conflict result = %v", out)
	}
	bulk = true
	out = callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir, "allow_deletes": true}, false)
	if string(out["applied"]) != "false" || !strings.Contains(string(out["code"]), api.CodeSandboxSyncBulkDelete) || !slices.Contains(calls[2], "--allow-deletes") {
		t.Fatalf("bulk delete result = %v, args %v", out, calls[2])
	}
	for _, bad := range []map[string]any{{"sandbox_id": "sbx-1", "path": "relative"}, {"sandbox_id": "-x", "path": dir}, {"sandbox_id": "sbx-1", "path": "/"}} {
		callTool(t, ctx, cs, sandboxSyncTool, bad, true)
	}
	if len(calls) != 3 {
		t.Fatalf("refused calls still ran the CLI: %v", calls)
	}
}

func TestSandboxSyncToolOnlyLocalWithWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes bool
		mutate func(*Options)
	}{
		{"read-only", false, func(*Options) {}},
		{"no CLI runner", true, func(o *Options) { o.LocalCLI = nil }},
		{"app consent", true, func(o *Options) { o.AllowedApps = map[string]string{"alpha": "app-one"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs, ctx := newLocalFixture(t, true, "").connect(t, tc.writes, tc.mutate)
			if listedTools(t, ctx, cs)[sandboxSyncTool] {
				t.Fatal("the sync tool is listed")
			}
		})
	}
}
