package sandboxdata_test

// adr: 20261027090013 — Guarded workspace changes and recovery through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func workspaceApplyGuest(req api.SandboxWorkspaceApplyRequest) (any, error) {
	if len(req.Changes) != 0 {
		c := req.Changes[0]
		hash := strings.Repeat("a", 64)
		item := api.SandboxWorkspaceApplyItem{State: "applied", Operation: c.Operation, To: c.To, SandboxFileEditResult: api.SandboxFileEditResult{Path: c.Path, Applied: true, BeforeBytes: 3, AfterBytes: 3, BeforeSHA256: hash, AfterSHA256: hash}}
		if req.DryRun {
			item.State, item.Applied, item.PatchOmitted = "preview", false, "rename"
		}
		if c.Path == "unrelated" {
			item.To = "wrong"
		}
		out := map[string]any{"state": item.State, "items": []api.SandboxWorkspaceApplyItem{item}}
		if req.Plan != nil && req.Plan.RequireUndo {
			out["baseline_id"] = req.Plan.BaselineID
			out["undo_id"] = "54ec9532-7d85-4c07-928b-3e2e08d767b4"
		}
		return out, nil
	}
	name := req.Edits[0].Path
	switch name {
	case "legacy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "busy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeFileConflict, Message: "workspace busy"}
	case "oversize":
		return strings.Repeat("!", api.SandboxWorkspaceMaxResponseBytes), nil
	}
	state := "applied"
	item := map[string]any{"state": state, "path": name, "applied": !req.DryRun, "before_sha256": strings.Repeat("a", 64), "after_sha256": strings.Repeat("b", 64), "matches": 1, "before_bytes": 3, "after_bytes": 3, "old_text": "private"}
	if req.DryRun {
		state = "preview"
		item["state"], item["patch"] = state, "-old\n+new\n"
	}
	switch name {
	case "leak":
		item["patch"] = "private"
	case "mismatch":
		item["path"] = "other"
	case "bad":
		item["after_sha256"] = "bad"
	case "inconsistent":
		state = "partial"
	}
	out := map[string]any{"state": state, "items": []any{item}, "idempotency_key": "private"}
	if req.WaitServicesMillis > 0 && name != "missing-verification" {
		const id = "5f4608ba-7494-4591-b561-41775807cdf6"
		out["service_restarts"] = []api.SandboxEditRestartNotice{{Name: "api", RestartID: id, State: "scheduled"}}
		entry := map[string]any{"name": "api", "restart_id": id, "state": "ready", "replacement": "c0123456789abcdef", "logs": "private"}
		if name == "wrong-id" {
			entry["restart_id"] = "4c13c261-4ea1-43fe-aa9e-7f3aeaf5c948"
		}
		if name == "wrong-state" {
			entry["state"] = "starting"
		}
		out["service_verification"] = map[string]any{"outcome": "ready", "items": []any{entry}}
		if req.RollbackOnFailure {
			out["baseline_id"] = "68004acb-4636-43ab-b6d2-661a10b8c744"
			out["undo_id"] = "54ec9532-7d85-4c07-928b-3e2e08d767b4"
			entry["state"], entry["reason"] = "unready", "timeout"
			out["service_verification"] = map[string]any{"outcome": "failed", "items": []any{entry}}
			switch name {
			case "missing-rollback":
			case "restored", "shared-restart", "reused-id":
				next := "4c13c261-4ea1-43fe-aa9e-7f3aeaf5c948"
				if name == "reused-id" {
					next = id
				}
				if name == "shared-restart" {
					out["service_restarts"].([]api.SandboxEditRestartNotice)[0].State = "coalesced"
				}
				out["service_rollback"] = api.SandboxServiceRollback{
					State:           "restored",
					ServiceRestarts: []api.SandboxEditRestartNotice{{Name: "api", RestartID: next, State: "scheduled"}},
					ServiceVerification: &api.SandboxServiceVerification{Outcome: "ready", Items: []api.SandboxServiceVerificationItem{
						{Name: "api", RestartID: next, State: "ready", Replacement: "c1123456789abcdef"},
					}},
				}
			default:
				rollback := map[string]any{"state": "rejected", "failures": []any{map[string]any{"index": 0, "reason": "sha256_mismatch", "old_text": "private"}}}
				if name == "invalid-rollback" {
					rollback["failures"] = []any{map[string]any{"index": 1, "reason": "private"}}
				}
				out["service_rollback"] = rollback
			}
		}
	}
	return out, nil
}

func TestSandboxWorkspaceRollbackGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:apply"
	const body = `{"rollback_on_failure":true,"wait_services_ms":30000,"edits":[{"path":"src/a","old_text":"old","new_text":"new","expected_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	for _, bad := range []string{strings.Replace(body, "30000", "0", 1), strings.Replace(body, "30000", `30000,"dry_run":true`, 1)} {
		if rec := f.do(t, http.MethodPost, route, token, strings.NewReader(bad)); rec.Code != 400 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid policy reached guest")
	}
	for name, want := range map[string]int{
		"src/a": 200, "restored": 200, "legacy": 422,
		"missing-rollback": 502, "invalid-rollback": 502, "shared-restart": 502, "reused-id": 502,
	} {
		rec := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(body, "src/a", name, 1)))
		if rec.Code != want || strings.Contains(rec.Body.String(), "private") {
			t.Fatal(name, rec.Code, rec.Body)
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	next := "new"
	req := api.SandboxWorkspaceApplyRequest{WaitServicesMillis: 30000, RollbackOnFailure: true, Edits: []api.SandboxFileEditRequest{{Path: "src/a", OldText: "old", NewText: &next, ExpectedSHA256: strings.Repeat("a", 64)}}}
	out, err := api.NewClient(server.URL, "account").ApplySandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || out.Success() || out.ServiceRollback == nil || out.ServiceRollback.Failures[0].Reason != "sha256_mismatch" {
		t.Fatal(out, err)
	}
}

func TestSandboxWorkspaceVerificationGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:apply"
	const body = `{"wait_services_ms":30000,"edits":[{"path":"src/a","old_text":"old","new_text":"new","expected_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	for _, bad := range []string{"-1", "60001", `30000,"dry_run":true`} {
		if rec := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(body, "30000", bad, 1))); rec.Code != 400 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid waits reached guest")
	}
	for name, want := range map[string]int{"src/a": 200, "missing-verification": 502, "wrong-id": 502, "wrong-state": 502, "legacy": 422} {
		rec := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(body, "src/a", name, 1)))
		if rec.Code != want || strings.Contains(rec.Body.String(), "private") {
			t.Fatal(name, rec.Code, rec.Body)
		}
	}
	if f.vmmd.requests()[0].Apply.WaitServicesMillis != 30000 {
		t.Fatal("wait was dropped")
	}
}

func TestSandboxWorkspaceApplyGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:apply"
	if !api.IsSandboxDataPath(route) || f.do(t, http.MethodPost, route, "", nil).Code != 404 {
		t.Fatal("missing session gate")
	}
	const body = `{"edits":[{"path":"file","old_text":"old","new_text":"new","expected_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	for _, bad := range []string{`null`, `{}`, `{"edits":[{"path":"file","old_text":"old","new_text":"new"}]}`, strings.Replace(body, `"file"`, `"../file"`, 1), strings.Replace(body, `"edits"`, `"session":"sbx-2","edits"`, 1), strings.Replace(body, `"path"`, `"unknown":1,"path"`, 1)} {
		if r := f.do(t, http.MethodPost, route, token, strings.NewReader(bad)); r.Code != 400 {
			t.Fatal(bad, r.Code, r.Body)
		}
	}
	if r := f.do(t, http.MethodPost, route+"?key=bad", token, strings.NewReader(body)); r.Code != 400 || len(f.vmmd.requests()) != 0 {
		t.Fatal("forwarded malformed write")
	}
	for name, code := range map[string]int{"file": 200, "legacy": 422, "busy": 409, "oversize": 502, "mismatch": 502, "leak": 502, "bad": 502, "inconsistent": 502} {
		r := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(body, `"file"`, `"`+name+`"`, 1)))
		if r.Code != code || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "private") {
			t.Fatalf("%s %d %.220s", name, r.Code, r.Body.String())
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	next := "new"
	req := api.SandboxWorkspaceApplyRequest{Edits: []api.SandboxFileEditRequest{{Path: "src/a", OldText: "old", NewText: &next}}, DryRun: true}
	preview, err := client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || preview.State != "preview" || !strings.Contains(preview.Items[0].Patch, "+new") {
		t.Fatal(preview, err)
	}
	req.DryRun = false
	if _, err := client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, req); err == nil {
		t.Fatal("unguarded write")
	}
	req.Edits[0].ExpectedSHA256 = preview.Items[0].BeforeSHA256
	req.IdempotencyKey = "key-1"
	out, err := client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || !out.Success() || out.State != "applied" || out.Items[0].Patch != "" {
		t.Fatal(out, err)
	}
	calls := f.vmmd.requests()
	last := calls[len(calls)-1]
	if len(calls) != 10 || last.Op != sandboxproto.OpWorkspaceApply || last.WorkspaceSession != "sbx-1" || last.Apply.IdempotencyKey != "key-1" {
		t.Fatal(len(calls), last)
	}
}
