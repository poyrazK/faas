package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// mcp: key scopes follow the subject the edge releases MCP policies for
// (account and plan). Checked by account alone, a release by plan showed the
// MCP commands while every mcp: scope was refused.
func TestConsumerKeyMCPScopeFollowsPlanRelease(t *testing.T) {
	allow := true
	for _, tc := range []struct {
		name     string
		rules    []platformflags.Rule
		wantCode int
	}{
		{name: "released for the plan", rules: []platformflags.Rule{{ID: "paid", Plans: []string{string(api.PlanHobby)}, Value: &allow}}, wantCode: http.StatusCreated},
		{name: "released for another plan", rules: []platformflags.Rule{{ID: "scale", Plans: []string{string(api.PlanScale)}, Value: &allow}}, wantCode: http.StatusUnprocessableEntity},
		{name: "not released", wantCode: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanHobby)
			apidserver.MustSeedApp(t, e, "mcp-app")
			(*e.S()).SeedPlatformFlag(platformflags.MCPGatewayAuth, platformflags.Definition{Enabled: true, Rules: tc.rules})

			created := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/consumers", api.CreateAPIConsumerRequest{ExternalRef: "c-1", Name: "C1"}, nil)
			if created.Code != http.StatusCreated {
				t.Fatalf("create consumer: code=%d body=%s", created.Code, created.Body.String())
			}
			var consumer api.APIConsumerResponse
			if err := json.Unmarshal(created.Body.Bytes(), &consumer); err != nil {
				t.Fatal(err)
			}
			got := e.Do(t, http.MethodPost, "/v1/apps/mcp-app/consumers/"+consumer.ID+"/keys", api.CreateConsumerKeyRequest{
				Name: "mcp", Scopes: []string{"mcp:search"},
			}, nil)
			if got.Code != tc.wantCode {
				t.Fatalf("create mcp key: code=%d, want %d; body=%s", got.Code, tc.wantCode, got.Body.String())
			}
		})
	}
}
