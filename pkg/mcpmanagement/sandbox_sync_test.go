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
	conflict, bulk, ran := false, false, false
	cli := func(_ context.Context, args []string, _ []byte) (LocalCLIResult, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, args)
		if bulk {
			data, _ := json.Marshal(api.NewProblem(409, api.CodeSandboxSyncBulkDelete, "Sync would delete many files", "60 of 60 synced files"))
			return LocalCLIResult{ExitCode: 1, Stderr: data}, nil
		}
		if slices.Contains(args, "--show-conflicts") {
			return LocalCLIResult{Stdout: []byte(`{"conflicts":[{"path":"main.go","remote":"f:bb","places":[{"local":"mine","remote":"theirs"}]}]}`)}, nil
		}
		if ran {
			return LocalCLIResult{ExitCode: 2, Stdout: []byte(`{"sandbox_id":"sbx-1","command":{"exit_code":2,"stderr":"1 failed"},"changed":[{"side":"pull","op":"put","path":"a.go"}],"after":{"applied":true}}`)}, nil
		}
		if args[2] == "undo" {
			return LocalCLIResult{Stdout: []byte(`{"restored":1}`)}, nil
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
	if string(out["applied"]) != "false" || !strings.Contains(string(out["code"]), api.CodeSandboxSyncConflict) || !strings.Contains(string(out["conflicts"]), "theirs") {
		t.Fatalf("conflict result = %v", out)
	}
	conflict = false
	callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir,
		"resolved": []map[string]string{{"path": "main.go", "remote": "f:bb"}}}, false)
	if last := calls[len(calls)-1]; !slices.Equal(last[len(last)-2:], []string{"--resolved", "f:bb=main.go"}) {
		t.Fatalf("resolved args = %v", last)
	}
	callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir, "diff": true}, false)
	if last := calls[len(calls)-1]; last[len(last)-1] != "--diff" {
		t.Fatalf("diff args = %v", last)
	}
	callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir,
		"only": []map[string]string{{"path": "main.go", "version": "f:bb"}, {"path": "src"}}}, false)
	if last := calls[len(calls)-1]; !slices.Equal(last[len(last)-2:], []string{"--only=f:bb=main.go", "--only=src"}) {
		t.Fatalf("only args = %v", last)
	}
	// A failing program is an answer: its exit code, output and files.
	ran = true
	out = callTool(t, ctx, cs, sandboxSyncTool, map[string]any{"sandbox_id": "sbx-1", "path": dir, "shell": "npm test", "timeout_seconds": 60}, false)
	if want := []string{"sandbox", "session", "sync", "sbx-1", dir, "--timeout", "60s", "--", "/bin/sh", "-c", "npm test"}; !slices.Equal(calls[len(calls)-1], want) || !strings.Contains(string(out["command"]), `"exit_code":2`) {
		t.Fatalf("run = %v with %v", out, calls[len(calls)-1])
	}
	ran = false
	for _, bad := range []map[string]any{{"shell": "x", "command": []string{"y"}}, {"shell": "x", "dry_run": true}, {"shell": "x", "diff": true}, {"shell": "x", "only": []map[string]string{{"path": "a"}}}, {"shell": "x", "direction": "push"}, {"timeout_seconds": 5}, {"shell": "x", "timeout_seconds": 3601}} {
		bad["sandbox_id"], bad["path"] = "sbx-1", dir
		callTool(t, ctx, cs, sandboxSyncTool, bad, true)
	}
	if !listedTools(t, ctx, cs)[sandboxSyncUndoTool] {
		t.Fatal("the undo tool is not listed")
	}
	out = callTool(t, ctx, cs, sandboxSyncUndoTool, map[string]any{"path": dir, "from": "latest", "file": "main.go"}, false)
	if want := []string{"sandbox", "session", "undo", dir, "--from=latest", "--path=main.go"}; string(out["restored"]) != "1" || !slices.Equal(calls[len(calls)-1], want) {
		t.Fatalf("undo = %v with %v", out, calls[len(calls)-1])
	}
	callTool(t, ctx, cs, sandboxSyncUndoTool, map[string]any{"path": dir, "force": true}, true)
	calls = calls[:2]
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
