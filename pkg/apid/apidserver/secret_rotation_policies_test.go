// adr: 20261205144951
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Rotation policies name their targets by slug, stay in the owner's
// namespace, and list back with slugs and the owner default.
func TestSecretRotationPolicies(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	if _, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "rotation-project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "rotation-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateAccount(ctx, "rotation-stranger@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: other.ID, Slug: "stranger-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "stripe-live"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d %s", rec.Code, rec.Body)
	}
	const path = "/v1/secret-rotation-policies"
	for _, tc := range []struct {
		name string
		req  api.SetSecretRotationPolicyRequest
		want int
	}{
		{"app", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{App: "rotation-app", Key: "STRIPE_KEY"}, EveryDays: 90}, http.StatusOK},
		{"group", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{Group: "stripe-live", Key: "STRIPE_KEY"}, EveryDays: 30}, http.StatusOK},
		{"environment", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{Project: "rotation-project", Environment: "production", Key: "DB_PASSWORD"}, EveryDays: 60}, http.StatusOK},
		{"default", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{Default: true}, EveryDays: 180}, http.StatusOK},
		{"someone else's app", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{App: "stranger-app", Key: "X"}, EveryDays: 90}, http.StatusNotFound},
		{"missing group", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{Group: "nope", Key: "X"}, EveryDays: 90}, http.StatusNotFound},
		{"two targets", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{App: "rotation-app", Group: "stripe-live", Key: "X"}, EveryDays: 90}, http.StatusBadRequest},
		{"no key", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{App: "rotation-app"}, EveryDays: 90}, http.StatusBadRequest},
		{"default with key", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{Default: true, Key: "X"}, EveryDays: 90}, http.StatusBadRequest},
		{"zero days", api.SetSecretRotationPolicyRequest{SecretRotationTarget: api.SecretRotationTarget{App: "rotation-app", Key: "X"}}, http.StatusBadRequest},
	} {
		if rec := e.Do(t, http.MethodPut, path, tc.req, nil); rec.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body, tc.want)
		}
	}

	rec := e.Do(t, http.MethodGet, path, nil, nil)
	var list api.SecretRotationPoliciesResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if list.DefaultDays != 180 || len(list.Policies) != 4 || list.Limit != api.SecretRotationPolicyCountMax {
		t.Fatalf("list = %+v", list)
	}
	byKind := map[string]api.SecretRotationPolicy{}
	for _, p := range list.Policies {
		byKind[p.Kind] = p
	}
	if p := byKind[api.SecretRotationKindApp]; p.App != "rotation-app" || p.Scope != api.DefaultEnvScope || p.Key != "STRIPE_KEY" || p.EveryDays != 90 {
		t.Errorf("app policy = %+v", p)
	}
	if p := byKind[api.SecretRotationKindGroup]; p.Group != "stripe-live" || p.EveryDays != 30 {
		t.Errorf("group policy = %+v", p)
	}
	if p := byKind[api.SecretRotationKindProjectEnvironment]; p.Project != "rotation-project" || p.Environment != "production" || p.Key != "DB_PASSWORD" {
		t.Errorf("environment policy = %+v", p)
	}

	clear := api.SecretRotationTarget{Group: "stripe-live", Key: "STRIPE_KEY"}
	if rec := e.Do(t, http.MethodDelete, path+"?"+clear.Query().Encode(), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("clear = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, path+"?"+clear.Query().Encode(), nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("clear again = %d %s, want 404", rec.Code, rec.Body)
	}
}
