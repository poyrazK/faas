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

func TestSandboxSessionWorkspaceChangesCLI(t *testing.T) {
	file := filepath.Join(t.TempDir(), "changes.yaml")
	if err := os.WriteFile(file, []byte("changes:\n  - operation: rename\n    path: src/a\n    to: src/b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "changes-token") {
			return
		}
		var req api.SandboxWorkspaceApplyRequest
		if r.URL.Path != commandSandbox+"/workspace:apply" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Changes) != 1 || req.Changes[0].To != "src/b" || !req.DryRun {
			t.Error(req)
		}
		hash := strings.Repeat("a", 64)
		item := api.SandboxWorkspaceApplyItem{Operation: "rename", To: "src/b", State: "preview", PatchOmitted: "rename", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a", BeforeSHA256: hash, AfterSHA256: hash, BeforeBytes: 3, AfterBytes: 3}}
		_ = json.NewEncoder(w).Encode(api.SandboxWorkspaceApplyResult{State: "preview", Items: []api.SandboxWorkspaceApplyItem{item}})
	})
	if code := main.Run([]string{"sandbox", "session", "workspace", "apply", commandSandboxID, "--file", file, "--dry-run"}); code != 0 || !strings.Contains(stdout.String(), "operation=rename to=src/b") {
		t.Fatal(code, stdout, stderr)
	}
}

func TestSandboxSessionWorkspaceRollbackCLI(t *testing.T) {
	edits := filepath.Join(t.TempDir(), "changes.yaml")
	hash := strings.Repeat("a", 64)
	if err := os.WriteFile(edits, []byte("edits:\n  - path: src/a\n    old_text: old\n    new_text: new\n    expected_sha256: "+hash+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "rollback-token") {
			return
		}
		calls++
		var req api.SandboxWorkspaceApplyRequest
		if r.URL.Path != commandSandbox+"/workspace:apply" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.RollbackOnFailure || req.WaitServicesMillis != 30000 || !req.RequireUndo {
			t.Error(req)
		}
		item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{Applied: true, Matches: 1, Path: "src/a", BeforeSHA256: hash, AfterSHA256: strings.Repeat("b", 64), BeforeBytes: 3, AfterBytes: 3}}
		first, next := uuid.NewString(), uuid.NewString()
		out := api.SandboxWorkspaceApplyResult{State: "applied", BaselineID: uuid.NewString(), UndoID: uuid.NewString(), Items: []api.SandboxWorkspaceApplyItem{item},
			ServiceRestarts:     []api.SandboxEditRestartNotice{{Name: "api", RestartID: first, State: "scheduled"}},
			ServiceVerification: &api.SandboxServiceVerification{Outcome: "failed", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: first, State: "failed", Reason: "start_failed"}}},
			ServiceRollback: &api.SandboxServiceRollback{State: "restored",
				ServiceRestarts:     []api.SandboxEditRestartNotice{{Name: "api", RestartID: next, State: "scheduled"}},
				ServiceVerification: &api.SandboxServiceVerification{Outcome: "ready", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: next, State: "ready", Replacement: commandHandle}}}}}
		_ = json.NewEncoder(w).Encode(out)
	})
	run := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "workspace", "apply", commandSandboxID, "--file", edits, "--rollback-on-failure"}, args...))
	}
	if run() == 0 || run("--wait-services", "--dry-run") == 0 || calls != 0 {
		t.Fatal("unsafe flags accepted")
	}
	if run("--wait-services", "--timeout", "30s") == 0 || !strings.Contains(stdout.String(), "reason=start_failed") || !strings.Contains(stdout.String(), "Service rollback restored") || !strings.Contains(stdout.String(), "Service verification ready") {
		t.Fatal(stdout, stderr)
	}
	if run("--wait-services", "--json") == 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), "service_rollback") || calls != 2 {
		t.Fatal(stdout, stderr)
	}
}

func TestSandboxSessionWorkspaceUndoCLI(t *testing.T) {
	dir := t.TempDir()
	edits, receipt := filepath.Join(dir, "changes.yaml"), filepath.Join(dir, "receipt.json")
	hash := strings.Repeat("a", 64)
	if err := os.WriteFile(edits, []byte("edits:\n  - path: src/a\n    old_text: old\n    new_text: next\n    expected_sha256: "+hash+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base, undoID := uuid.NewString(), uuid.NewString()
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{
		Path: "src/a", Matches: 1, Applied: true, BeforeBytes: 3, AfterBytes: 4, BeforeSHA256: hash, AfterSHA256: strings.Repeat("b", 64),
	}}
	calls := 0
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "workspace-token") {
			return
		}
		calls++
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case commandSandbox + "/workspace:baseline":
			var req api.SandboxWorkspaceBaselineRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.RetainText || req.Path != "src" || strings.Join(req.ExcludeDirs, ",") != "vendor,cache" {
				t.Error(req)
			}
			_ = enc.Encode(api.SandboxWorkspaceBaseline{BaselineID: base, Path: "src", Files: 1, Bytes: 3, RetainedFiles: 1, RetainedBytes: 3})
		case commandSandbox + "/workspace:apply":
			var req api.SandboxWorkspaceApplyRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.RequireUndo || req.DryRun {
				t.Error(req)
			}
			out := api.SandboxWorkspaceApplyResult{State: "applied", BaselineID: base, UndoID: undoID, Items: []api.SandboxWorkspaceApplyItem{item}}
			if req.WaitServicesMillis > 0 {
				if req.WaitServicesMillis != 30000 {
					t.Error(req.WaitServicesMillis)
				}
				id := uuid.NewString()
				out.ServiceRestarts = []api.SandboxEditRestartNotice{{Name: "api", RestartID: id, State: "scheduled"}}
				out.ServiceVerification = &api.SandboxServiceVerification{Outcome: "timeout", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: id, State: "starting", Replacement: commandHandle}}}
			}
			_ = enc.Encode(out)
		case commandSandbox + "/workspace:undo":
			var req api.SandboxWorkspaceUndoRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Receipt.BaselineID != base || req.Receipt.UndoID != undoID || len(req.Receipt.Items) != 1 || req.Receipt.Items[0] != item {
				t.Error(req)
			}
			result := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: item.Reverse()}
			result.Applied = true
			state := "applied"
			switch {
			case req.DryRun:
				state, result.State, result.Applied, result.Patch = "preview", "preview", false, "-next\n+old\n"
			case req.IdempotencyKey == "conflict":
				state = "rejected"
				result = api.SandboxWorkspaceApplyItem{State: "failed", Reason: "sha256_mismatch", SandboxFileEditResult: api.SandboxFileEditResult{Path: item.Path}}
			case req.IdempotencyKey != "undo-1":
				t.Error(req)
			}
			out := api.SandboxWorkspaceApplyResult{State: state, Items: []api.SandboxWorkspaceApplyItem{result}}
			if req.WaitServicesMillis > 0 {
				if req.WaitServicesMillis != 1500 || req.Receipt.ServiceVerification == nil || req.Receipt.ServiceVerification.Outcome != "timeout" {
					t.Error(req)
				}
				id := uuid.NewString()
				out.ServiceRestarts = []api.SandboxEditRestartNotice{{Name: "api", RestartID: id, State: "scheduled"}}
				out.ServiceVerification = &api.SandboxServiceVerification{Outcome: "ready", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: id, State: "ready", Replacement: commandHandle}}}
			}
			_ = enc.Encode(out)
		default:
			t.Error(r.URL)
		}
	})
	run := func(op string, args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "workspace", op, commandSandboxID}, args...))
	}
	if run("baseline", "--path", "src", "--retain-text", "--exclude-dir", "vendor", "--exclude-dir", "cache") != 0 || !strings.Contains(stdout.String(), base) {
		t.Fatal(stdout, stderr)
	}
	if run("apply", "--file", edits, "--require-undo", "--json") != 0 || !json.Valid(stdout.Bytes()) {
		t.Fatal(stdout, stderr)
	}
	if err := os.WriteFile(receipt, stdout.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if run("undo", "--receipt", receipt, "--dry-run") != 0 || !strings.Contains(stdout.String(), "+old") {
		t.Fatal(stdout, stderr)
	}
	if run("undo", "--receipt", receipt, "--idempotency-key", "conflict") == 0 || !strings.Contains(stdout.String(), "sha256_mismatch") {
		t.Fatal(stdout, stderr)
	}
	if run("undo", "--receipt", receipt, "--idempotency-key", "undo-1", "--json") != 0 || !json.Valid(stdout.Bytes()) || strings.Contains(stdout.String(), "+old") {
		t.Fatal(stdout, stderr)
	}
	if run("apply", "--file", edits, "--require-undo", "--wait-services", "--json") == 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), "timeout") || !strings.Contains(stdout.String(), undoID) {
		t.Fatal("timeout lost the undo receipt", stdout, stderr)
	}
	if err := os.WriteFile(receipt, stdout.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if run("undo", "--receipt", receipt, "--idempotency-key", "undo-1", "--wait-services", "--timeout", "1.5s") != 0 || !strings.Contains(stdout.String(), "Service verification ready") || !strings.Contains(stdout.String(), "replacement="+commandHandle) {
		t.Fatal(stdout, stderr)
	}
	for _, bad := range [][]string{{"--timeout", "1s"}, {"--wait-services", "--timeout", "61s"}, {"--wait-services", "--timeout", "0s"}, {"--wait-services", "--timeout", "1us"}, {"--wait-services", "--dry-run"}} {
		if run("apply", append([]string{"--file", edits, "--require-undo"}, bad...)...) == 0 || run("undo", append([]string{"--receipt", receipt}, bad...)...) == 0 {
			t.Fatal("invalid wait", bad)
		}
	}
	if run("undo", "--receipt", receipt, "--dry-run", "--idempotency-key", "bad") == 0 || run("undo", "--file", edits) == 0 || run("apply", "--receipt", receipt) == 0 {
		t.Fatal("accepted incompatible flags")
	}
	for _, bad := range []string{`{"state":"preview"}`, `{"text":"private"}`, `{} {}`} {
		if err := os.WriteFile(receipt, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if run("undo", "--receipt", receipt) == 0 || strings.Contains(stderr.String(), "private") {
			t.Fatal(stderr)
		}
	}
	if calls != 7 {
		t.Fatal(calls)
	}
}

func TestSandboxSessionWorkspaceApplyCLI(t *testing.T) {
	file := filepath.Join(t.TempDir(), "changes.yaml")
	save := func(body string) {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const yaml = "edits:\n  - path: src/a\n    old_text: old\n    new_text: new\n"
	hash := strings.Repeat("a", 64)
	calls := 0
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "workspace-token") {
			return
		}
		calls++
		var req api.SandboxWorkspaceApplyRequest
		if r.Method != http.MethodPost || r.URL.Path != commandSandbox+"/workspace:apply" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Edits) != 1 || req.Edits[0].Path != "src/a" || *req.Edits[0].NewText != "new" {
			t.Errorf("unexpected %s %+v", r.URL, req)
			return
		}
		item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a", Matches: 1, Applied: true, BeforeBytes: 3, AfterBytes: 3, BeforeSHA256: hash, AfterSHA256: strings.Repeat("b", 64)}}
		state := "applied"
		switch {
		case req.DryRun:
			state, item.State, item.Applied, item.Patch = "preview", "preview", false, "-old\n+new\n"
		case req.IdempotencyKey == "conflict":
			state = "rejected"
			item = api.SandboxWorkspaceApplyItem{State: "failed", Reason: "sha256_mismatch", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a"}}
		case req.IdempotencyKey != "change-1" || req.Edits[0].ExpectedSHA256 != hash:
			t.Error("missing guards")
		}
		result := api.SandboxWorkspaceApplyResult{State: state, Items: []api.SandboxWorkspaceApplyItem{item}}
		if state == "applied" {
			result.ServiceRestarts = []api.SandboxEditRestartNotice{{Name: "api", State: "scheduled"}}
		}
		_ = json.NewEncoder(w).Encode(result)
	})
	run := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "workspace", "apply", commandSandboxID, "--file", file}, args...))
	}
	save(yaml)
	if run("--dry-run") != 0 || !strings.Contains(stdout.String(), "+new") || !strings.Contains(stdout.String(), hash) {
		t.Fatal(stdout, stderr)
	}
	if run() == 0 {
		t.Fatal("unguarded apply")
	}
	save(yaml + "    expected_sha256: " + hash + "\n")
	if run("--json", "--idempotency-key", "change-1") != 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), "applied") || !strings.Contains(stdout.String(), "service_restarts") {
		t.Fatal(stdout, stderr)
	}
	if run("--idempotency-key", "change-1") != 0 || !strings.Contains(stdout.String(), "Service api\trestart=scheduled") {
		t.Fatal(stdout, stderr)
	}
	if run("--idempotency-key", "conflict") == 0 || !strings.Contains(stdout.String(), "sha256_mismatch") {
		t.Fatal(stdout, stderr)
	}
	for _, bad := range []string{yaml + "    unexpected: private-value\n", yaml + "---\n" + yaml, `{"edits":[]}`} {
		save(bad)
		if run("--dry-run") == 0 || strings.Contains(stderr.String(), "private-value") {
			t.Fatal(stderr)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}
