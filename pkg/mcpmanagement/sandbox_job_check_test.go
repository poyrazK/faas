package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPCheckAvailableWithWritesDisabled(t *testing.T) {
	const snapshot = "f78dd533-0cc1-458e-9322-504aff526833"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandbox-jobs/check" || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req api.SandboxJobCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != snapshot || req.Repository != "" {
			t.Errorf("check request %+v, %v", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.SandboxJobCheck{Source: api.SandboxJobCheckSource{Kind: api.SandboxJobSourceSnapshot, SnapshotID: snapshot}})
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetSandbox},
	}, api.MCPProtocolVersion)
	out := callTool(t, ctx, cs, "gregale_check_sandbox_job", map[string]any{
		"snapshot_id": snapshot, "command": []string{"true"},
	}, false)
	var source api.SandboxJobCheckSource
	if err := json.Unmarshal(out["source"], &source); err != nil || source.SnapshotID != snapshot {
		t.Fatalf("check receipt = %s, %v", out, err)
	}
}
