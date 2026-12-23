package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxSessionWorkspacePlanCLI(t *testing.T) {
	dir := t.TempDir()
	file, saved := filepath.Join(dir, "changes.yaml"), filepath.Join(dir, "plan.json")
	const edits = "edits:\n  - path: src/a\n    old_text: old\n    new_text: private\n"
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(file, edits)
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
	base := uuid.NewString()
	planID := uuid.NewString()
	calls := 0
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "workspace-token") {
			return
		}
		calls++
		enc := json.NewEncoder(w)
		item := api.SandboxWorkspaceApplyItem{State: "preview", Patch: "-old\n+private\n", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a", Matches: 1, BeforeBytes: 3, AfterBytes: 7, BeforeSHA256: before, AfterSHA256: after}}
		switch r.URL.Path {
		case commandSandbox + "/workspace:plan":
			var req api.SandboxWorkspacePlanRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Edits) != 1 || req.Edits[0].ExpectedSHA256 != "" {
				t.Error(req)
				return
			}
			if !req.RequireUndo {
				_ = enc.Encode(api.SandboxWorkspaceApplyResult{State: "rejected", Items: []api.SandboxWorkspaceApplyItem{{State: "failed", Reason: "not_found", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a"}}}})
				return
			}
			p := api.SandboxWorkspacePlan{PlanID: planID, SandboxID: commandSandboxID, EditsSHA256: api.SandboxWorkspaceEditsSHA256(req.Edits), ExpiresAt: "2026-01-02T03:04:05Z", RequireUndo: true, BaselineID: base, Files: []api.SandboxWorkspacePlanFile{{BeforeSHA256: before, AfterSHA256: after}}}
			_ = enc.Encode(api.SandboxWorkspacePlanResult{SandboxWorkspaceApplyResult: api.SandboxWorkspaceApplyResult{State: "preview", Items: []api.SandboxWorkspaceApplyItem{item}}, Plan: &p})
		case commandSandbox + "/workspace:apply":
			var req api.SandboxWorkspaceApplyRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Plan == nil || req.Plan.PlanID != planID || req.Plan.BaselineID != base || len(req.Edits) != 1 || req.Edits[0].ExpectedSHA256 != "" || *req.Edits[0].NewText != "private" {
				t.Error(req)
				return
			}
			item.State, item.Applied, item.Patch = "applied", true, ""
			_ = enc.Encode(api.SandboxWorkspaceApplyResult{State: "applied", Items: []api.SandboxWorkspaceApplyItem{item}, UndoID: uuid.NewString(), BaselineID: base})
		default:
			t.Error(r.URL)
		}
	})
	run := func(op string, args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "workspace", op, commandSandboxID, "--file", file}, args...))
	}
	if run("plan", "--out", saved) == 0 || !strings.Contains(stdout.String(), "not_found") {
		t.Fatal(stdout, stderr)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatal("saved rejected plan")
	}
	if run("plan", "--out", saved, "--require-undo") != 0 || !strings.Contains(stdout.String(), "+private") || !strings.Contains(stdout.String(), "expires_at=") {
		t.Fatal(stdout, stderr)
	}
	data, err := os.ReadFile(saved)
	if err != nil || !json.Valid(data) || !strings.Contains(string(data), planID) || strings.Contains(string(data), "private") || strings.Contains(string(data), "src/a") {
		t.Fatal(err, string(data))
	}
	if info, err := os.Stat(saved); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal(info, err)
	}
	if run("plan", "--out", saved, "--require-undo") == 0 {
		t.Fatal("overwrote saved plan")
	}
	if run("plan", "--require-undo", "--json") != 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), planID) {
		t.Fatal(stdout, stderr)
	}
	if run("apply", "--plan", saved, "--json") != 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), "undo_id") || strings.Contains(stdout.String(), "private") {
		t.Fatal(stdout, stderr)
	}
	if run("apply", "--plan", saved, "--dry-run") == 0 || run("plan", "--idempotency-key", "key", "--out", saved) == 0 {
		t.Fatal("incompatible flags")
	}
	write(file, strings.Replace(edits, "private", "changed", 1))
	if run("apply", "--plan", saved) == 0 {
		t.Fatal("unreviewed edit")
	}
	write(file, edits)
	for _, bad := range []string{`null`, `{"unknown":"private"}`, string(data) + "{}", strings.Replace(string(data), commandSandboxID, uuid.NewString(), 1), strings.Repeat("x", api.SandboxWorkspacePlanMaxBytes+1)} {
		write(saved, bad)
		if run("apply", "--plan", saved) == 0 || strings.Contains(stderr.String(), "private") {
			t.Fatal(stderr)
		}
	}
	if calls != 5 {
		t.Fatal(calls)
	}
}
