// adr: 20261128195037
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A history purge named "production" reaches the scope production is served
// from, as the writes that retained the values do. Before, an app served from
// the legacy default lane answered "nothing kept" and undo still restored the
// leaked value.
func TestSecretHistoryPurgeFollowsTheServingLane(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	ctx, store, acct := context.Background(), *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-api", WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: api.DefaultEnvScope, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:abc", Status: state.DeployLive, TrafficPercent: 100}); err != nil {
		t.Fatal(err)
	}
	base := "/v1/apps/" + app.Slug + "/secrets/LEAKED"
	for _, value := range []string{"leak_one", "fresh_two"} {
		if rec := e.Do(t, http.MethodPut, base+"?scope=production&guard=false", api.PutAppSecretRequest{Value: value}, nil); rec.Code != http.StatusOK {
			t.Fatalf("set %s = %d %s", value, rec.Code, rec.Body.String())
		}
	}
	rec := e.Do(t, http.MethodDelete, base+"/versions?scope=production", nil, nil)
	var out api.SecretHistoryPurgeResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Purged != 1 || out.Scope != api.DefaultEnvScope {
		t.Fatalf("purge = %d %s, want 1 purged in the default scope", rec.Code, rec.Body.String())
	}
	var versions state.SecretVersionStore = store
	if list, err := versions.ListAppSecretVersions(ctx, acct.ID, app.ID, api.DefaultEnvScope, "LEAKED"); err != nil || len(list) != 0 {
		t.Fatalf("default-scope versions after purge = %d, %v; want 0", len(list), err)
	}
}
