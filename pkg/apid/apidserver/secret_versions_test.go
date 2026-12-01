package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f configGuardFixture) secretHash(key string) string {
	f.t.Helper()
	s, err := (*f.e.Store()).GetAppSecretInScope(context.Background(), f.app.AccountID, f.app.ID, "default", key)
	if err != nil {
		f.t.Fatalf("read %s: %v", key, err)
	}
	if s.ValueHash == "" {
		f.t.Fatalf("%s has no value hash", key)
	}
	return s.ValueHash
}

func decodeRollback(t *testing.T, body []byte) api.ConfigRollbackResponse {
	t.Helper()
	var out api.ConfigRollbackResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// ADR-20261128195037 §2: a rollback restores a secret from its retained
// sealed version, including one removed since the revision.
func TestConfigRollbackRestoresRetainedSecrets(t *testing.T) {
	f := newConfigGuardFixture(t, "cfg-secret-rollback", true)
	f.write(http.MethodPut, "/secrets/TOKEN?guard=false", api.PutAppSecretRequest{Value: "tok_one"}, http.StatusOK)
	target := f.write(http.MethodPut, "/secrets/OLD?guard=false", api.PutAppSecretRequest{Value: "old_one"}, http.StatusOK)
	first := f.secretHash("TOKEN")
	f.write(http.MethodPut, "/secrets/TOKEN?guard=false", api.PutAppSecretRequest{Value: "tok_two"}, http.StatusOK)
	f.write(http.MethodDelete, "/secrets/OLD?guard=false", nil, http.StatusNoContent)
	if f.secretHash("TOKEN") == first {
		t.Fatal("TOKEN did not change")
	}

	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
	}
	out := decodeRollback(t, rec.Body.Bytes())
	if len(out.SecretsRestored) != 2 || out.SecretsRestored[0] != "OLD" || out.SecretsRestored[1] != "TOKEN" {
		t.Fatalf("restored = %v, want [OLD TOKEN]; not restored = %+v", out.SecretsRestored, out.SecretsNotRestored)
	}
	if len(out.SecretsNotRestored) != 0 {
		t.Fatalf("not restored = %+v, want none", out.SecretsNotRestored)
	}
	if got := f.secretHash("TOKEN"); got != first {
		t.Fatalf("TOKEN hash = %s after rollback, want the revision's %s", got, first)
	}
	if !f.secretExists("OLD") {
		t.Fatal("OLD was not re-created")
	}
}

// `env rotate --undo` restores the previous value; with no earlier value it
// answers 404 secret_version_not_retained.
func TestSecretUndoRestoresThePreviousValue(t *testing.T) {
	f := newConfigGuardFixture(t, "cfg-secret-undo", true)
	f.write(http.MethodPut, "/secrets/API_KEY?guard=false", api.PutAppSecretRequest{Value: "key_one"}, http.StatusOK)
	first := f.secretHash("API_KEY")

	none := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/secrets/API_KEY/undo", nil, nil)
	if none.Code != http.StatusNotFound {
		t.Fatalf("undo without history = %d %s, want 404", none.Code, none.Body.String())
	}

	f.write(http.MethodPut, "/secrets/API_KEY?guard=false", api.PutAppSecretRequest{Value: "key_two"}, http.StatusOK)
	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/secrets/API_KEY/undo?guard=false", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("undo = %d %s", rec.Code, rec.Body.String())
	}
	out := decodeRollback(t, rec.Body.Bytes())
	if len(out.SecretsRestored) != 1 || out.SecretsRestored[0] != "API_KEY" || out.RestoredRevision < 1 {
		t.Fatalf("undo = %+v", out)
	}
	if got := f.secretHash("API_KEY"); got != first {
		t.Fatalf("API_KEY hash = %s after undo, want %s", got, first)
	}
}

// purge_history=true removes every retained value, so neither undo nor a
// rollback can bring a leaked value back.
func TestSecretDeletePurgesHistory(t *testing.T) {
	f := newConfigGuardFixture(t, "cfg-secret-purge", true)
	f.write(http.MethodPut, "/secrets/LEAKED?guard=false", api.PutAppSecretRequest{Value: "leak_one"}, http.StatusOK)
	f.write(http.MethodPut, "/secrets/LEAKED?guard=false", api.PutAppSecretRequest{Value: "leak_two"}, http.StatusOK)
	var versions state.SecretVersionStore = *f.e.Store()
	list, err := versions.ListAppSecretVersions(context.Background(), f.app.AccountID, f.app.ID, "default", "LEAKED")
	if err != nil || len(list) != 1 {
		t.Fatalf("versions before purge = %d, %v; want 1", len(list), err)
	}
	f.write(http.MethodDelete, "/secrets/LEAKED?guard=false&purge_history=true", nil, http.StatusNoContent)
	list, err = versions.ListAppSecretVersions(context.Background(), f.app.AccountID, f.app.ID, "default", "LEAKED")
	if err != nil || len(list) != 0 {
		t.Fatalf("versions after purge = %d, %v; want 0", len(list), err)
	}
}
