package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPDebugReturnsReadyWorkspaceWithoutToken(t *testing.T) {
	const jobID = "12331ba8-6d3d-4c2a-bbaa-0ee2decd74fa"
	const sandboxID = "5d89596a-f380-4574-8862-72c73314db0b"
	const snapshotID = "86eb9768-44f8-44d0-a732-5774cc257584"
	const key = "mcp-debug-key"
	expires := time.Now().Add(15 * time.Minute)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("debug lost its account authorization")
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+jobID+"/debug":
			if r.Header.Get("Idempotency-Key") != key {
				t.Error("debug lost the retry key")
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobDebugSession{JobID: jobID, SandboxID: sandboxID, State: "queued",
				ExpiresAt: expires, SnapshotID: snapshotID, MaxCommandSeconds: 300})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+sandboxID:
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sandboxID, State: "ready", SnapshotID: snapshotID,
				ExpiresAt: expires, Token: "local-token-canary"})
		default:
			t.Errorf("unexpected debug request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cs, ctx := connectConfiguredTestServer(t, server, Options{
		AllowWrites: true, Toolsets: []string{ToolsetSandbox}, APIBase: server.URL, Token: testToken,
	}, api.MCPProtocolVersion)
	args := map[string]any{"job_id": jobID, "idempotency_key": key, "wait_seconds": 0}
	pending := callTool(t, ctx, cs, openSandboxJobDebugTool, args, false)
	if string(pending["ready"]) != "false" || stringField(t, pending, "sandbox_id") != sandboxID || requests.Load() != 1 {
		t.Fatalf("unexpected pending debug result %v", pending)
	}
	args["wait_seconds"] = 1
	result := callTool(t, ctx, cs, openSandboxJobDebugTool, args, false)
	if string(result["ready"]) != "true" || result["token"] != nil || stringField(t, result, "workdir") != "/workspace" ||
		stringField(t, result, "sandbox_id") != sandboxID || requests.Load() != 3 {
		t.Fatalf("unexpected ready debug result %v", result)
	}
}
