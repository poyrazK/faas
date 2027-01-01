package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// dashedIDStore answers lookups by the dashed form of an ID, as Postgres does.
// MemStore makes IDs without dashes, which the probe route cannot find.
type dashedIDStore struct {
	MemStore *state.MemStore
}

func (s *dashedIDStore) DeploymentByID(ctx context.Context, id string) (state.Deployment, error) {
	d, err := s.MemStore.DeploymentByID(ctx, strings.ReplaceAll(id, "-", ""))
	d.ID = id
	return d, err
}

func (s *dashedIDStore) InstanceByID(ctx context.Context, id string) (state.Instance, error) {
	i, err := s.MemStore.InstanceByID(ctx, strings.ReplaceAll(id, "-", ""))
	i.ID, i.DeploymentID = id, uuid.MustParse(i.DeploymentID).String()
	return i, err
}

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
			app, err := store.CreateApp(t.Context(), state.App{AccountID: (*e.Acct()).ID, Slug: "probe-admit", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
			if err != nil {
				t.Fatal(err)
			}
			deployment, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, SourceSHA256: strings.Repeat("d", 64)})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateDeploymentStatus(t.Context(), deployment.ID, state.DeployLive, ""); err != nil {
				t.Fatal(err)
			}
			instance, err := store.CreateInstance(t.Context(), app.ID, deployment.ID, string(state.StateRunning), 256, "", "")
			if err != nil {
				t.Fatal(err)
			}
			deploymentID, instanceID := uuid.MustParse(deployment.ID).String(), uuid.MustParse(instance.ID).String()
			*(*e.S()).Store() = statetest.NewMem(&dashedIDStore{MemStore: store})
			probes := 0
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				probes++
				if got := r.Header.Get(api.MCPProbeAdmitHeader); got != tc.admit {
					t.Errorf("%s = %q, want %q", api.MCPProbeAdmitHeader, got, tc.admit)
				}
				_ = json.NewEncoder(w).Encode(api.MCPInstanceProtocolProbeResponse{AppID: app.ID, DeploymentID: deploymentID, InstanceID: instanceID, HTTPStatus: http.StatusOK})
			}))
			t.Cleanup(gateway.Close)
			(*e.S()).WithGatewaydControlURL(gateway.URL)
			probe := api.MCPInstanceProtocolProbeRequest{Host: "preview.example", Endpoint: "/mcp", ProtocolVersion: api.MCPProtocolVersion, RPCRequest: json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)}
			path := "/v1/apps/" + app.Slug + "/deployments/" + deploymentID + "/instances/" + instanceID + "/mcp-probe"
			rec := e.Do(t, http.MethodPost, path, probe, map[string]string{api.MCPProbeAdmitHeader: "true"})
			if rec.Code != http.StatusOK || probes != 1 {
				t.Fatalf("probe status %d, gateway probes %d: %s", rec.Code, probes, rec.Body)
			}
		})
	}
}
