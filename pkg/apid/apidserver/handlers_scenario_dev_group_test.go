package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// `gregale dev --all` joins its group through PUT /v1/dev/test-runs/{id} with
// members only. That join belongs to developer environments, so it must work
// while scenario tests are off for the account; every other test-run use
// stays behind the scenario-tests flag.
func TestDevGroupJoinWorksWithoutScenarioTests(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv := *e.S()
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.WithCapabilityGate(nil) })
	acct := (*e.Acct()).ID
	srv.SeedPlatformFlag(capabilityFlag(t, "developer-environments"), platformflags.FromAccountList(true, false, []string{acct}))
	srv.SeedPlatformFlag(capabilityFlag(t, "scenario-tests"), platformflags.FromAccountList(true, false, nil))

	const group = "0123456789abcdef0123456789abcdef"
	rec := e.Do(t, http.MethodPut, "/v1/dev/sessions/web", api.UpsertDevSessionRequest{WorkspaceID: group}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create dev session: %d %s", rec.Code, rec.Body)
	}
	var session api.DevSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	path := "/v1/dev/test-runs/" + group
	members := []api.ScenarioTestWorkload{{Workload: "web", AppSlug: session.App.Slug}}

	if r := e.Do(t, http.MethodPut, path, api.RegisterScenarioTestRequest{WebhookMode: "capture", Members: members}, nil); !missingRoute(r) {
		t.Fatalf("capture enrollment with scenario tests off = %d %s, want the missing-route answer", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodGet, path+"/efficiency", nil, nil); !missingRoute(r) {
		t.Fatalf("test-run sub-route with scenario tests off = %d %s, want the missing-route answer", r.Code, r.Body)
	}
	// A basic `gregale test` run registers members only too, but marks itself
	// as a scenario test, so it stays behind the flag.
	if r := e.Do(t, http.MethodPut, path, api.RegisterScenarioTestRequest{ScenarioTest: true, Members: members}, nil); !missingRoute(r) {
		t.Fatalf("marked scenario test with scenario tests off = %d %s, want the missing-route answer", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodPut, path, api.RegisterScenarioTestRequest{Members: members}, nil); r.Code != http.StatusNoContent {
		t.Fatalf("dev group join with scenario tests off = %d %s, want 204", r.Code, r.Body)
	}

	srv.SeedPlatformFlag(capabilityFlag(t, "developer-environments"), platformflags.FromAccountList(true, false, nil))
	if r := e.Do(t, http.MethodPut, path, api.RegisterScenarioTestRequest{Members: members}, nil); !missingRoute(r) {
		t.Fatalf("dev group join with developer environments off = %d %s, want the missing-route answer", r.Code, r.Body)
	}
}
