// adr: 20261218082208
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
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
	// The all-scopes list names the source only in the scope the sync writes.
	if rec := e.Do(t, http.MethodPut, base+"SYNCED?scope=staging&guard=false", api.PutAppSecretRequest{Value: "other"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("the same key in another scope = %d %s", rec.Code, rec.Body.String())
	}
	rec := e.Do(t, http.MethodGet, "/v1/apps/"+app.Slug+"/secrets?scope=__all__", nil, nil)
	var all api.AppSecretListResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &all) != nil {
		t.Fatalf("list all = %d %s", rec.Code, rec.Body.String())
	}
	syncedIn := map[string]string{}
	for scope, rows := range all.SecretsByScope {
		for _, row := range rows {
			if row.SyncedBy != "" {
				syncedIn[scope+"/"+row.Key] = row.SyncedBy
			}
		}
	}
	if len(syncedIn) != 1 || syncedIn["default/SYNCED"] != "doppler:shop/prd" {
		t.Fatalf("all-scopes synced_by = %v; want only default/SYNCED", syncedIn)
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

// A key a sync owns in a project environment or a secret group refuses the
// target's own set, rotate, delete and undo with 409 secret_key_synced; the
// sync's view names the target by slug.
func TestSyncedSharedKeysRefuseHandEdits(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	ctx, store, acct := context.Background(), *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "payments"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d %s", rec.Code, rec.Body.String())
	}
	group, err := store.GetSecretGroup(ctx, acct.ID, "payments")
	if err != nil {
		t.Fatal(err)
	}
	envBase := "/v1/projects/shop/environments/production/secrets/"
	groupBase := "/v1/secret-groups/payments/values/"
	for _, path := range []string{envBase + "SYNCED", envBase + "MINE", groupBase + "SYNCED", groupBase + "MINE"} {
		if rec := e.Do(t, http.MethodPut, path, api.SetSecretGroupValueRequest{Value: "v1"}, nil); rec.Code != http.StatusOK {
			t.Fatalf("set %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	targets := []state.SecretSync{
		{TargetKind: state.SecretSyncTargetProjectEnvironment, ProjectEnvironmentID: env.ID},
		{TargetKind: state.SecretSyncTargetSecretGroup, SecretGroupID: group.ID},
	}
	ids := make([]string, len(targets))
	for i, target := range targets {
		target.AccountID, target.Provider, target.SourceRef = acct.ID, state.SecretSyncProviderDoppler, "doppler:shop/prd"
		target.OnlyKeys, target.TokenSealed, target.IntervalSeconds = []string{}, []byte("sealed"), 300
		sync, err := store.CreateSecretSync(ctx, target, 10)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ClaimSecretSyncKeys(ctx, sync.ID, sync.Target(), []string{"SYNCED"}); err != nil {
			t.Fatal(err)
		}
		ids[i] = sync.ID
	}

	refused := []struct{ method, path, sync string }{
		{http.MethodPut, envBase + "SYNCED", ids[0]},
		{http.MethodPost, envBase + "SYNCED/rotate", ids[0]},
		{http.MethodDelete, envBase + "SYNCED", ids[0]},
		{http.MethodPut, groupBase + "SYNCED", ids[1]},
		{http.MethodPost, groupBase + "SYNCED/rotate", ids[1]},
		{http.MethodDelete, groupBase + "SYNCED", ids[1]},
		{http.MethodPost, groupBase + "SYNCED/undo", ids[1]},
	}
	for _, c := range refused {
		rec := e.Do(t, c.method, c.path, api.SetSecretGroupValueRequest{Value: "by-hand"}, nil)
		var prob api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if rec.Code != http.StatusConflict || prob.Code != api.CodeSecretKeySynced || !strings.Contains(prob.Detail, c.sync) {
			t.Fatalf("%s %s = %d %s, want 409 secret_key_synced naming %s", c.method, c.path, rec.Code, rec.Body.String(), c.sync)
		}
	}
	for _, path := range []string{envBase + "MINE", groupBase + "MINE"} {
		if rec := e.Do(t, http.MethodPut, path, api.SetSecretGroupValueRequest{Value: "v2"}, nil); rec.Code != http.StatusOK {
			t.Fatalf("an unsynced key %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// The lists name each synced key's source; a key set by hand has none.
	var envList api.ProjectEnvironmentSharedSecretsResponse
	if rec := e.Do(t, http.MethodGet, "/v1/projects/shop/environments/production/secrets", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &envList) != nil {
		t.Fatalf("env list = %d %s", rec.Code, rec.Body.String())
	}
	var groupGet api.SecretGroupResponse
	if rec := e.Do(t, http.MethodGet, "/v1/secret-groups/payments", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &groupGet) != nil {
		t.Fatalf("group get = %d %s", rec.Code, rec.Body.String())
	}
	syncedBy := map[string]string{}
	for _, s := range envList.Secrets {
		syncedBy["env:"+s.Key] = s.SyncedBy
	}
	for _, v := range groupGet.Values {
		syncedBy["group:"+v.Key] = v.SyncedBy
	}
	if want := map[string]string{"env:SYNCED": "doppler:shop/prd", "env:MINE": "", "group:SYNCED": "doppler:shop/prd", "group:MINE": ""}; !reflect.DeepEqual(syncedBy, want) {
		t.Fatalf("synced_by = %v, want %v", syncedBy, want)
	}

	want := []api.SecretSyncTarget{
		{Kind: api.SecretSyncTargetProjectEnvironment, Project: "shop", Environment: "production"},
		{Kind: api.SecretSyncTargetSecretGroup, Group: "payments"},
	}
	for i, id := range ids {
		rec := e.Do(t, http.MethodGet, "/v1/secret-syncs/"+id, nil, nil)
		var out api.SecretSyncResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Sync == nil || out.Sync.Target != want[i] {
			t.Fatalf("get %s = %d %s, want target %+v", id, rec.Code, rec.Body.String(), want[i])
		}
	}
}
