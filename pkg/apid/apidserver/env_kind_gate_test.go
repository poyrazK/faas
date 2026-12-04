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
)

// envOnlyKey mints a key that may write plain variables but not secrets.
func (f configGuardFixture) envOnlyKey() string {
	f.t.Helper()
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := (*f.e.Store()).CreateAPIKey(context.Background(), f.e.Acct().ID, hash, "env-only", []string{api.ScopeAppsRead, api.ScopeEnvWrite}); err != nil {
		f.t.Fatal(err)
	}
	return plaintext
}

func (f configGuardFixture) doWithKey(key, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	r := httptest.NewRequest(method, "/v1/apps/"+f.app.Slug+path, strings.NewReader(string(raw)))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	(*f.e.H()).ServeHTTP(rec, r)
	return rec
}

// ADR-20261128195037 §1.3: a caller that may write only plain variables
// cannot revoke or restore sealed values through the env routes: replacing a
// sealed key's kind and a rollback that touches sealed values take the
// secret-write gate.
func TestEnvRoutesGateSealedWrites(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-gate", true)
	target := f.write(http.MethodPut, "/secrets/STRIPE_KEY?guard=false", api.PutAppSecretRequest{Value: "sk_one"}, http.StatusOK)
	f.write(http.MethodPut, "/secrets/STRIPE_KEY?guard=false", api.PutAppSecretRequest{Value: "sk_two"}, http.StatusOK)
	key := f.envOnlyKey()

	rec := f.doWithKey(key, http.MethodPut, "/env/STRIPE_KEY?guard=false&replace_kind=true", api.PutAppEnvRequest{Value: "x"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("env-only replace of a sealed key = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if !f.secretExists("STRIPE_KEY") || f.plainExists("STRIPE_KEY") {
		t.Fatal("an env-only key changed the sealed key")
	}
	before := f.secretHash("STRIPE_KEY")
	rec = f.doWithKey(key, http.MethodPost, "/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("env-only rollback of a sealed value = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if f.secretHash("STRIPE_KEY") != before {
		t.Fatal("an env-only rollback restored a sealed value")
	}
	// Plain-only writes still work for the same key.
	if rec := f.doWithKey(key, http.MethodPut, "/env/LOG_LEVEL?guard=false", api.PutAppEnvRequest{Value: "info"}); rec.Code != http.StatusOK {
		t.Fatalf("env-only plain write = %d %s", rec.Code, rec.Body.String())
	}
}

// A batch cannot change a key's kind: setting a sealed key answers 409
// env_key_kind_conflict and writes nothing.
func TestEnvBatchRefusesSealedKey(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-batch", true)
	receipt := f.write(http.MethodPut, "/secrets/DB_URL?guard=false", api.PutAppSecretRequest{Value: "postgres://old"}, http.StatusOK)
	rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/env/batch?guard=false", api.EnvBatchRequest{
		RequestID: uuid.NewString(), ExpectedRevision: &receipt.Revision,
		Values: map[string]string{"DB_URL": "postgres://new", "OTHER": "x"},
	}, nil)
	if rec.Code != http.StatusConflict || decodeProblem(t, rec.Body.Bytes()).Code != api.CodeEnvKeyKindConflict {
		t.Fatalf("batch over a sealed key = %d %s, want 409 %s", rec.Code, rec.Body.String(), api.CodeEnvKeyKindConflict)
	}
	if f.plainExists("DB_URL") || f.plainExists("OTHER") {
		t.Fatal("the refused batch wrote plain values")
	}
}
