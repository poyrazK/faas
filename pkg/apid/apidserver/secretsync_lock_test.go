// adr: 20261218082208
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A key a sync owns changes only in the provider: set, rotate and delete
// answer 409 secret_key_synced naming the sync, the list marks the key, and
// after a detach the key is an ordinary secret again (ADR-20261218082208 §4).
func TestSyncedSecretKeysRefuseHandEdits(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	ctx, store, acct := context.Background(), *e.Store(), *e.Acct()
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	base := "/v1/apps/" + app.Slug + "/secrets/"
	for _, key := range []string{"SYNCED", "MINE"} {
		if rec := e.Do(t, http.MethodPut, base+key+"?guard=false", api.PutAppSecretRequest{Value: "v1"}, nil); rec.Code != http.StatusOK {
			t.Fatalf("set %s = %d %s", key, rec.Code, rec.Body.String())
		}
	}
	sync, err := store.CreateSecretSync(ctx, state.SecretSync{AccountID: acct.ID, Provider: state.SecretSyncProviderDoppler,
		SourceRef: "doppler:shop/prd", TargetKind: state.SecretSyncTargetApp, AppID: app.ID, Scope: api.DefaultEnvScope,
		OnlyKeys: []string{}, TokenSealed: []byte("sealed"), IntervalSeconds: 300}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ClaimSecretSyncKeys(ctx, sync.ID, sync.Target(), []string{"SYNCED"}); err != nil {
		t.Fatal(err)
	}

	refused := []struct{ method, path string }{
		{http.MethodPut, base + "SYNCED?guard=false"},
		{http.MethodPost, base + "SYNCED/rotate"},
		{http.MethodDelete, base + "SYNCED"},
	}
	for _, c := range refused {
		rec := e.Do(t, c.method, c.path, api.PutAppSecretRequest{Value: "by-hand"}, nil)
		var prob api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if rec.Code != http.StatusConflict || prob.Code != api.CodeSecretKeySynced ||
			!strings.Contains(prob.Detail, sync.ID) || !strings.Contains(prob.Detail, "doppler:shop/prd") ||
			!strings.Contains(prob.Fix, "env sync detach "+sync.ID+" --key SYNCED") {
			t.Fatalf("%s %s = %d %s, want 409 secret_key_synced naming the sync", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if rec := e.Do(t, http.MethodPut, base+"MINE?guard=false", api.PutAppSecretRequest{Value: "v2"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("an unsynced key = %d %s", rec.Code, rec.Body.String())
	}

	list := listSecretsForSync(t, e, app.Slug)
	if list["SYNCED"] != "doppler:shop/prd" || list["MINE"] != "" {
		t.Fatalf("synced_by = %v", list)
	}

	if err := store.ReleaseSecretSyncKeys(ctx, sync.ID, []string{"SYNCED"}); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPut, base+"SYNCED?guard=false", api.PutAppSecretRequest{Value: "by-hand"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("a detached key = %d %s", rec.Code, rec.Body.String())
	}
	if list := listSecretsForSync(t, e, app.Slug); list["SYNCED"] != "" {
		t.Fatalf("a detached key still shows synced_by %q", list["SYNCED"])
	}
}

func listSecretsForSync(t *testing.T, e apidserver.TestEnv, slug string) map[string]string {
	t.Helper()
	rec := e.Do(t, http.MethodGet, "/v1/apps/"+slug+"/secrets", nil, nil)
	var out api.AppSecretListResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	synced := map[string]string{}
	for _, s := range out.Secrets {
		synced[s.Key] = s.SyncedBy
	}
	return synced
}
