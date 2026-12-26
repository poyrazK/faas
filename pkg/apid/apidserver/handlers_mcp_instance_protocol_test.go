package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/toolgrant/granttest"
)

// An admitted probe lists a gateway-only server's tools without an MCP
// credential, so a read-only key must not get one, nor ask for it itself.
func TestMCPInstanceProtocolProbeAdmitsOnlyDeployers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scopes []string
		admit  string
	}{
		{"read-only key", []string{api.ScopeAppsRead}, ""},
		{"deploy key", []string{api.ScopeAppsRead, api.ScopeDeployWrite}, "true"},
		{"admin key", api.ScopesAdminOnly, "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := apidserver.SetupWithScopes(t, tc.scopes)
			store := *e.Store()
			app, publication := granttest.Publication(t, store, *e.Acct(), "probe-admit", "", strings.Repeat("7", 64))
			deploymentID := publication.Outcome.DeploymentID
			instance, err := store.CreateInstance(t.Context(), app.ID, deploymentID, string(state.StateRunning), 256, "", "")
			if err != nil {
				t.Fatal(err)
			}
			probes := 0
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				probes++
				if got := r.Header.Get(api.MCPProbeAdmitHeader); got != tc.admit {
					t.Errorf("%s = %q, want %q", api.MCPProbeAdmitHeader, got, tc.admit)
				}
				_ = json.NewEncoder(w).Encode(api.MCPInstanceProtocolProbeResponse{AppID: app.ID, DeploymentID: deploymentID, InstanceID: instance.ID, HTTPStatus: http.StatusOK})
			}))
			t.Cleanup(gateway.Close)
			(*e.S()).WithGatewaydControlURL(gateway.URL)
			probe := api.MCPInstanceProtocolProbeRequest{Host: "preview.example", Endpoint: "/mcp", ProtocolVersion: api.MCPProtocolVersion, RPCRequest: json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)}
			path := "/v1/apps/" + app.Slug + "/deployments/" + deploymentID + "/instances/" + instance.ID + "/mcp-probe"
			rec := e.Do(t, http.MethodPost, path, probe, map[string]string{api.MCPProbeAdmitHeader: "true"})
			if rec.Code != http.StatusOK || probes != 1 {
				t.Fatalf("probe status %d, gateway probes %d: %s", rec.Code, probes, rec.Body)
			}
		})
	}
}
