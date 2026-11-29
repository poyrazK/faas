package apidserver_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §2: re-creating a removed sealed key from history
// counts against the plan's secret limit, as setting it would.
func TestSecretUndoRespectsSecretLimit(t *testing.T) {
	f := newConfigGuardFixture(t, "undo-quota", true)
	max := api.MustLimitsFor(api.PlanPro).SecretCountMax
	for i := 1; i < max; i++ {
		f.write(http.MethodPut, fmt.Sprintf("/secrets/KEY_%d?guard=false", i), api.PutAppSecretRequest{Value: "v"}, http.StatusOK)
	}
	f.write(http.MethodPut, "/secrets/OLD?guard=false", api.PutAppSecretRequest{Value: "old"}, http.StatusOK)
	f.write(http.MethodDelete, "/secrets/OLD?guard=false", nil, http.StatusNoContent)
	f.write(http.MethodPut, "/secrets/NEW?guard=false", api.PutAppSecretRequest{Value: "new"}, http.StatusOK)

	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/secrets/OLD/undo?guard=false", nil, nil)
	if rec.Code != http.StatusForbidden || decodeProblem(t, rec.Body.Bytes()).Code != api.CodePlanLimitSecrets {
		t.Fatalf("undo over the secret limit = %d %s, want 403 %s", rec.Code, rec.Body.String(), api.CodePlanLimitSecrets)
	}
	if f.secretExists("OLD") {
		t.Fatal("undo re-created a key over the limit")
	}
}

// A revision from before one kind per key may hold a key in both kinds; the
// sealed value is what ran, so a rollback keeps it and does not re-create
// the plain copy.
func TestConfigRollbackPrefersSealedWhenRevisionHeldBothKinds(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-both", true)
	ctx := context.Background()
	store := *f.e.Store()
	f.write(http.MethodPut, "/secrets/LOG_LEVEL?guard=false", api.PutAppSecretRequest{Value: "info"}, http.StatusOK)
	// The legacy plain copy, written past the kind rule as old data was.
	if err := store.UpsertAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "LOG_LEVEL", "debug"); err != nil {
		t.Fatal(err)
	}
	target := f.write(http.MethodPut, "/env/OTHER?guard=false", api.PutAppEnvRequest{Value: "x"}, http.StatusOK)
	// The duplicate cleanup migration removes the plain copy.
	if err := store.DeleteAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "LOG_LEVEL"); err != nil {
		t.Fatal(err)
	}
	f.write(http.MethodPut, "/env/OTHER?guard=false", api.PutAppEnvRequest{Value: "y"}, http.StatusOK)
	sealed := f.secretHash("LOG_LEVEL")

	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
	}
	if f.plainExists("LOG_LEVEL") || !f.secretExists("LOG_LEVEL") || f.secretHash("LOG_LEVEL") != sealed {
		t.Fatal("the rollback did not keep the sealed LOG_LEVEL alone")
	}
}

// A revision that held a key in both kinds never revokes the key's current
// sealed value for the old plain one when the old sealed value has aged out
// of history: the current sealed value stays and the old one is reported as
// not restored.
func TestConfigRollbackKeepsCurrentSealedWhenOldIsGone(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-both-rotated", true)
	ctx := context.Background()
	store := *f.e.Store()
	f.write(http.MethodPut, "/secrets/API_KEY?guard=false", api.PutAppSecretRequest{Value: "sk_live_A"}, http.StatusOK)
	if err := store.UpsertAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "API_KEY", "changeme"); err != nil {
		t.Fatal(err)
	}
	target := f.write(http.MethodPut, "/env/OTHER?guard=false", api.PutAppEnvRequest{Value: "x"}, http.StatusOK)
	if err := store.DeleteAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "API_KEY"); err != nil {
		t.Fatal(err)
	}
	f.write(http.MethodPut, "/secrets/API_KEY?guard=false", api.PutAppSecretRequest{Value: "sk_live_B"}, http.StatusOK)
	current := f.secretHash("API_KEY")
	var versions state.SecretVersionStore = store
	if _, err := versions.PurgeAppSecretVersions(ctx, f.app.AccountID, f.app.ID, "default", "API_KEY"); err != nil {
		t.Fatal(err)
	}

	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
	}
	if f.plainExists("API_KEY") || f.secretHash("API_KEY") != current {
		t.Fatal("the rollback replaced the current sealed API_KEY with the old plain value")
	}
	out := decodeRollback(t, rec.Body.Bytes())
	if len(out.SecretsRemoved) != 0 || !slices.ContainsFunc(out.SecretsNotRestored, func(d api.ConfigSecretDifference) bool { return d.Key == "API_KEY" }) {
		t.Fatalf("rollback report = %+v, want API_KEY not restored and nothing removed", out)
	}
}

// A revision that held a key in both kinds restores the plain value when the
// sealed one can no longer be restored (its history was purged), and reports
// the sealed value as not restored.
func TestConfigRollbackRestoresPlainWhenSealedIsGone(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-both-gone", true)
	ctx := context.Background()
	store := *f.e.Store()
	f.write(http.MethodPut, "/secrets/LOG_LEVEL?guard=false", api.PutAppSecretRequest{Value: "info"}, http.StatusOK)
	if err := store.UpsertAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "LOG_LEVEL", "debug"); err != nil {
		t.Fatal(err)
	}
	target := f.write(http.MethodPut, "/env/OTHER?guard=false", api.PutAppEnvRequest{Value: "x"}, http.StatusOK)
	if err := store.DeleteAppEnvInScope(ctx, f.app.AccountID, f.app.ID, "default", "LOG_LEVEL"); err != nil {
		t.Fatal(err)
	}
	f.write(http.MethodDelete, "/secrets/LOG_LEVEL?guard=false&purge_history=true", nil, http.StatusNoContent)

	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
	}
	if !f.plainExists("LOG_LEVEL") || f.secretExists("LOG_LEVEL") {
		t.Fatal("the rollback did not restore the plain LOG_LEVEL")
	}
	if out := decodeRollback(t, rec.Body.Bytes()); !slices.ContainsFunc(out.SecretsNotRestored, func(d api.ConfigSecretDifference) bool { return d.Key == "LOG_LEVEL" }) {
		t.Fatalf("rollback report = %+v, want LOG_LEVEL not restored", out)
	}
}
