package sandboxdata_test

// adr: 20261027090013 — Workspace edit plans through the session gateway.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func workspacePlanGuest(req api.SandboxWorkspacePlanRequest) (any, error) {
	response, err := workspaceApplyGuest(req.Preview())
	if err != nil {
		return nil, err
	}
	out, ok := response.(map[string]any)
	if !ok {
		return response, nil
	}
	p := &api.SandboxWorkspacePlan{PlanID: uuid.NewString(), SandboxID: "sbx-1", ExpiresAt: "2030-02-03T04:05:06Z", EditsSHA256: req.Preview().ChangesSHA256(), RequireUndo: req.RequireUndo,
		Files: []api.SandboxWorkspacePlanFile{{BeforeSHA256: strings.Repeat("a", 64), AfterSHA256: strings.Repeat("b", 64)}},
	}
	if req.RequireUndo {
		p.BaselineID = uuid.NewString()
	}
	if len(req.Changes) > 0 {
		p.Files[0].AfterSHA256 = p.Files[0].BeforeSHA256
	}
	switch req.Preview().Operations()[0].Path {
	case "no-plan":
		return out, nil
	case "wrong-session":
		p.SandboxID = "sbx-2"
	case "different":
		p.Files[0].AfterSHA256 = strings.Repeat("c", 64)
	case "wrong-edits":
		p.EditsSHA256 = strings.Repeat("c", 64)
	case "downgrade":
		p.RequireUndo, p.BaselineID = false, ""
	case "expiry":
		p.ExpiresAt = "bad"
	case "unavailable":
		return api.SandboxWorkspacePlanResult{SandboxWorkspaceApplyResult: api.SandboxWorkspaceApplyResult{State: "rejected", Items: []api.SandboxWorkspaceApplyItem{{State: "failed", Reason: "not_found", SandboxFileEditResult: api.SandboxFileEditResult{Path: "unavailable"}}}}}, nil
	}
	out["plan"] = p
	return out, nil
}

func TestSandboxWorkspaceChangesGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	p := api.SandboxWorkspacePlanRequest{RequireUndo: true, Changes: []api.SandboxWorkspaceFileChange{{Operation: "rename", Path: "src/a", To: "src/b"}}}
	preview, err := client.PlanSandboxWorkspace(t.Context(), "sbx-1", token, p)
	if err != nil || preview.Plan == nil || preview.Items[0].To != "src/b" {
		t.Fatal(preview, err)
	}
	apply := api.SandboxWorkspaceApplyRequest{Plan: preview.Plan, Changes: p.Changes}
	out, err := client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, apply)
	if err != nil || !out.Success() || out.UndoID == "" {
		t.Fatal(out, err)
	}
	undo, err := client.UndoSandboxWorkspace(t.Context(), "sbx-1", token, api.SandboxWorkspaceUndoRequest{Receipt: out})
	if err != nil || !undo.Success() || undo.Items[0].Path != "src/b" || undo.Items[0].To != "src/a" {
		t.Fatal(undo, err)
	}
	const route = "/v1/sandboxes/sbx-1/workspace:plan"
	for body, want := range map[string]int{
		`{"changes":[{"operation":"rename","path":"unrelated","to":"dst"}]}`:                         502,
		`{"changes":[{"operation":"rename","path":"a","to":"b"},{"operation":"delete","path":"b"}]}`: 400,
		`{"changes":[{"operation":"delete","path":"../a"}]}`:                                         400,
	} {
		if rec := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); rec.Code != want {
			t.Fatal(rec.Code, rec.Body)
		}
	}
}

func TestSandboxWorkspacePlanGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:plan"
	const applyRoute = "/v1/sandboxes/sbx-1/workspace:apply"
	if !api.IsSandboxDataPath(route) || f.do(t, http.MethodPost, route, "", nil).Code != 404 {
		t.Fatal("missing session authentication")
	}
	const body = `{"edits":[{"path":"file","old_text":"old","new_text":"new"}],"require_undo":true}`
	for _, bad := range []string{"null", "{}", strings.Replace(body, "file", "../file", 1), strings.Replace(body, `"edits"`, `"sandbox_id":"sbx-2","edits"`, 1), strings.Replace(body, `"edits"`, `"dry_run":true,"edits"`, 1), strings.Replace(body, `"edits"`, `"idempotency_key":"key","edits"`, 1)} {
		if r := f.do(t, http.MethodPost, route, token, strings.NewReader(bad)); r.Code != 400 {
			t.Fatal(r.Code, r.Body)
		}
	}
	if r := f.do(t, http.MethodPost, route+"?plan=extra", token, strings.NewReader(body)); r.Code != 400 || len(f.vmmd.requests()) != 0 {
		t.Fatal("dispatched invalid plan request")
	}
	for name, want := range map[string]int{"file": 200, "no-plan": 502, "wrong-session": 502, "different": 502, "wrong-edits": 502, "downgrade": 502, "expiry": 502, "unavailable": 200, "legacy": 422, "busy": 409, "oversize": 502} {
		r := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(body, "file", name, 1)))
		if r.Code != want || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "private") {
			t.Errorf("%s %d %.200s", name, r.Code, r.Body.String())
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	var req api.SandboxWorkspacePlanRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	req.RequireUndo = false
	preview, err := client.PlanSandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || !preview.Success() || preview.Plan == nil || preview.Items[0].Patch == "" {
		t.Fatal(preview, err)
	}
	apply := api.SandboxWorkspaceApplyRequest{Edits: req.Edits, Plan: preview.Plan}
	out, err := client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, apply)
	if err != nil || !out.Success() || out.Items[0].Patch != "" {
		t.Fatal(out, err)
	}
	calls := f.vmmd.requests()
	n := len(calls)
	if calls[n-2].Op != sandboxproto.OpWorkspacePlan || calls[n-2].WorkspaceSession != "sbx-1" || calls[n-1].Apply.Plan.PlanID != preview.Plan.PlanID || calls[n-1].Apply.Edits[0].ExpectedSHA256 != "" {
		t.Fatal("incorrect plan round trip")
	}
	apply.Edits[0].OldText = "changed"
	raw, _ := json.Marshal(apply)
	if _, err = client.ApplySandboxWorkspace(t.Context(), "sbx-1", token, apply); err == nil {
		t.Fatal("changed edits accepted")
	}
	if r := f.do(t, http.MethodPost, applyRoute, token, bytes.NewReader(raw)); r.Code != 400 {
		t.Fatal(r.Code)
	}
	apply.Edits[0].OldText = "old"
	apply.Plan.SandboxID = "sbx-2"
	raw, _ = json.Marshal(apply)
	if r := f.do(t, http.MethodPost, applyRoute, token, bytes.NewReader(raw)); r.Code != 400 || len(f.vmmd.requests()) != n {
		t.Fatal("forwarded cross-session plan")
	}
}
