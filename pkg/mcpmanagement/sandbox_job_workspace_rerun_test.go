package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPRerunsEditedWorkspace(t *testing.T) {
	const origin = "0c1d83fb-670f-4777-9472-31728f24aad9"
	const session = "fbf70833-7782-49db-8ea4-856528149c97"
	const snapshot = "0be00e29-0902-4c36-8477-ebbf43328620"
	const key = "mcp-edit"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+testToken || r.Header.Get("Idempotency-Key") != key {
			t.Error("workspace rerun request lost auth or its key")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+origin+"/workspace-source":
			var req api.SandboxJobWorkspaceRerunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SandboxID != session ||
				req.Workdir != "/workspace/project" || len(req.Secrets) != 0 {
				t.Errorf("capture = %+v, %v", req, err)
			}
			if r.Header.Get("Prefer") != api.SandboxWorkspaceCapturePreference {
				t.Error("workspace capture did not request a pending response")
			}
			switch request {
			case 1:
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{Pending: true})
				return
			case 2:
				if r.URL.Query().Get(api.SandboxWorkspaceCapturePollParam) != "1" {
					t.Error("checking an existing capture did not use poll mode")
				}
				api.WriteProblem(w, api.ErrCapacity("the workspace worker lost its connection"))
				return
			case 3:
				if r.URL.Query().Has(api.SandboxWorkspaceCapturePollParam) {
					t.Error("an explicit retry polled the failed capture instead of restarting it")
				}
			}
			_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{SnapshotID: snapshot})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+origin+"/rerun-workspace":
			var req api.SubmitSandboxJobWorkspaceRerunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != snapshot || req.SandboxID != session {
				t.Errorf("submission = %+v, %v", req, err)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: "new-job", State: api.SandboxJobQueued, RerunOf: origin,
				SandboxID: "new-sandbox", SourceSnapshot: &api.SandboxSnapshot{ID: snapshot}})
		default:
			t.Errorf("unexpected workspace rerun request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cs, ctx := connectConfiguredTestServer(t, server, Options{
		AllowWrites: true, Toolsets: []string{ToolsetSandbox}, APIBase: server.URL, Token: testToken,
	}, api.MCPProtocolVersion)
	args := map[string]any{"job_id": origin, "sandbox_id": session, "workdir": "/etc", "idempotency_key": key}
	result := callTool(t, ctx, cs, rerunSandboxJobFromWorkspaceTool, args, true)
	if code := toolCode(t, result); code != "invalid_argument" || requests.Load() != 0 {
		t.Fatalf("outside workspace produced %v and made %d requests", result, requests.Load())
	}
	args["workdir"] = "project"
	result = callTool(t, ctx, cs, rerunSandboxJobFromWorkspaceTool, args, false)
	var pending bool
	if json.Unmarshal(result["capture_pending"], &pending) != nil || !pending ||
		stringField(t, result, "idempotency_key") != key || requests.Load() != 1 {
		t.Fatalf("pending capture returned %v, %d requests", result, requests.Load())
	}
	result = callTool(t, ctx, cs, rerunSandboxJobFromWorkspaceTool, args, true)
	if code := toolCode(t, result); code != api.CodeCapacity || requests.Load() != 2 {
		t.Fatalf("failed capture returned %v, %d requests", result, requests.Load())
	}
	args["retry_failed"] = true
	result = callTool(t, ctx, cs, rerunSandboxJobFromWorkspaceTool, args, false)
	var source api.SandboxSnapshot
	if stringField(t, result, "id") != "new-job" || stringField(t, result, "rerun_of") != origin ||
		json.Unmarshal(result["source_snapshot"], &source) != nil || source.ID != snapshot || requests.Load() != 4 {
		t.Fatalf("workspace rerun returned %v, %d requests", result, requests.Load())
	}
}
