package sandboxdata_test

// adr: 20261027090013 — Undoing a workspace apply through the session gateway.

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

func workspaceUndoGuest(req api.SandboxWorkspaceUndoRequest) (any, error) {
	original := req.Receipt.Items[0]
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: original.Reverse()}
	inverse := original.Inverse()
	item.Operation, item.To = inverse.Operation, inverse.To
	item.Applied = true
	if req.DryRun {
		item.Applied, item.State, item.Patch = false, "preview", "-next\n+old\n"
	}
	switch original.Path {
	case "stale":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no baseline"}
	case "busy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeFileConflict, Message: "workspace busy"}
	case "legacy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "leak":
		item.Patch = "private"
	case "mismatch":
		item.AfterSHA256 = original.AfterSHA256
	case "unrelated":
		item.Path = "different"
	case "size":
		item.AfterBytes++
	case "receipt":
		return api.SandboxWorkspaceApplyResult{State: item.State, Items: []api.SandboxWorkspaceApplyItem{item}, UndoID: uuid.NewString()}, nil
	}
	out := map[string]any{"state": item.State, "items": []api.SandboxWorkspaceApplyItem{item}, "private": "private"}
	if req.WaitServicesMillis > 0 {
		out["service_verification"] = api.SandboxServiceVerification{Outcome: "no_matches", Items: []api.SandboxServiceVerificationItem{}}
	}
	return out, nil
}

func TestSandboxWorkspaceUndoGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/workspace:undo"
	if !api.IsSandboxDataPath(route) || f.do(t, http.MethodPost, route, "", nil).Code != 404 {
		t.Fatal("missing session gate")
	}
	req := api.SandboxWorkspaceUndoRequest{Receipt: api.SandboxWorkspaceApplyResult{
		State: "applied", BaselineID: uuid.NewString(), UndoID: uuid.NewString(),
		Items: []api.SandboxWorkspaceApplyItem{{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{
			Applied: true, Path: "file", Matches: 1, BeforeBytes: 3, AfterBytes: 4, BeforeSHA256: strings.Repeat("a", 64), AfterSHA256: strings.Repeat("b", 64),
		}}},
	}}
	raw, _ := json.Marshal(req)
	for _, bad := range []string{"null", "{}", strings.Replace(string(raw), `"receipt"`, `"sandbox_id":"other","receipt"`, 1), strings.Replace(string(raw), `"path"`, `"text":"private","path"`, 1), strings.Replace(string(raw), `"applied"`, `"preview"`, 1)} {
		if r := f.do(t, http.MethodPost, route, token, strings.NewReader(bad)); r.Code != 400 || strings.Contains(r.Body.String(), "private") {
			t.Fatal(r.Code, r.Body)
		}
	}
	if r := f.do(t, http.MethodPost, route+"?extra=value", token, bytes.NewReader(raw)); r.Code != 400 || len(f.vmmd.requests()) != 0 {
		t.Fatal("dispatched malformed request")
	}
	for name, want := range map[string]int{"file": 200, "stale": 404, "busy": 409, "legacy": 422, "leak": 502, "mismatch": 502, "unrelated": 502, "size": 502, "receipt": 502} {
		r := f.do(t, http.MethodPost, route, token, strings.NewReader(strings.Replace(string(raw), `"file"`, `"`+name+`"`, 1)))
		if r.Code != want || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "private") {
			t.Errorf("%s %d %.200s", name, r.Code, r.Body.String())
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	req.DryRun = true
	out, err := client.UndoSandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || out.State != "preview" || !strings.Contains(out.Items[0].Patch, "+old") {
		t.Fatal(out, err)
	}
	req.IdempotencyKey = "retry"
	if _, err = client.UndoSandboxWorkspace(t.Context(), "sbx-1", token, req); err == nil {
		t.Fatal("keyed preview")
	}
	req.DryRun = false
	out, err = client.UndoSandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || !out.Success() || !out.Items[0].Applied || out.Items[0].AfterSHA256 != req.Receipt.Items[0].BeforeSHA256 {
		t.Fatal(out, err)
	}
	calls := f.vmmd.requests()
	last := calls[len(calls)-1]
	if len(calls) != 11 || last.Op != sandboxproto.OpWorkspaceUndo || last.WorkspaceSession != "sbx-1" || last.Undo.IdempotencyKey != "retry" {
		t.Fatal(last, len(calls))
	}
	req.WaitServicesMillis = 60000
	out, err = client.UndoSandboxWorkspace(t.Context(), "sbx-1", token, req)
	if err != nil || !out.Success() || out.ServiceVerification == nil || out.ServiceVerification.Outcome != "no_matches" {
		t.Fatal(out, err)
	}
}
