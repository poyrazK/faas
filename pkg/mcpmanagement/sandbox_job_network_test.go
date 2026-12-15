package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPNetworkSettings(t *testing.T) {
	const id = "f78dd533-0cc1-458e-9322-504aff526833"
	const snapshotID = "08989fde-ffc6-4924-a0b0-f44cd03a93e8"
	allowed := []string{"api.example.com"}
	denied := []string{"admin.api.example.com"}
	ref := api.SandboxJobSecretRef{Env: "TOKEN", Reference: "demo/test/PROVIDER_TOKEN"}
	receipt := api.SandboxJob{ID: id, State: api.SandboxJobQueued,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: allowed, Deny: append(slices.Clone(denied), "private.api.example.com")}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandbox-jobs" || r.Header.Get("Idempotency-Key") != "job-network" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		var req api.CreateSandboxJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != snapshotID || req.Network == nil ||
			req.Network.Mode != api.SandboxNetworkWeb || !slices.Equal(req.Network.Allow, allowed) || !slices.Equal(req.Network.Deny, denied) || !slices.Equal(req.Secrets, []api.SandboxJobSecretRef{ref}) {
			t.Errorf("job request = %+v, %v", req.Network, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(receipt)
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}, AllowWrites: true,
	}, api.MCPProtocolVersion)
	out := callTool(t, ctx, cs, "gregale_start_sandbox_job", map[string]any{
		"idempotency_key": "job-network", "snapshot_id": snapshotID, "command": []string{"true"},
		"network": map[string]any{"mode": "web", "allow": allowed, "deny": denied},
		"secrets": []api.SandboxJobSecretRef{ref},
	}, false)
	var network api.SandboxNetwork
	if err := json.Unmarshal(out["network"], &network); err != nil || network.Mode != receipt.Network.Mode ||
		!slices.Equal(network.Allow, receipt.Network.Allow) || !slices.Equal(network.Deny, receipt.Network.Deny) {
		t.Fatalf("job receipt = %s, %v", out, err)
	}
}
