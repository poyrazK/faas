package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// ADR-20261128195037 (review rounds 5 and 6): until the operator turns on
// mixed_case_secret_keys_enabled, a new sealed key with lower-case letters is
// refused, but an existing one can still be rotated and removed, so turning
// the flag back off never blocks the cleanup.
func TestSealedKeyCaseGateRefusesOnlyNewKeys(t *testing.T) {
	f := newConfigGuardFixture(t, "sealed-key-case", true)
	runtime := *(*f.e.S()).RuntimeConfig()
	set := func(on bool) {
		t.Helper()
		value := json.RawMessage("false")
		if on {
			value = json.RawMessage("true")
		}
		if err := runtime.Apply(apidserver.RuntimeConfigMixedCaseSecretKeys, value); err != nil {
			t.Fatal(err)
		}
	}

	set(false)
	f.write(http.MethodPut, "/secrets/API_TOKEN?guard=false", api.PutAppSecretRequest{Value: "v"}, http.StatusOK)
	rec := f.e.Do(t, http.MethodPut, "/v1/apps/"+f.app.Slug+"/secrets/next_public_url?guard=false", api.PutAppSecretRequest{Value: "v"}, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeSecretInvalidKey)
	// Plain variables are not gated.
	f.write(http.MethodPut, "/env/log_level?guard=false", api.PutAppEnvRequest{Value: "debug"}, http.StatusOK)

	set(true)
	f.write(http.MethodPut, "/secrets/next_public_url?guard=false", api.PutAppSecretRequest{Value: "v1"}, http.StatusOK)

	// Back off: the existing key can still be replaced and removed.
	set(false)
	f.write(http.MethodPut, "/secrets/next_public_url?guard=false", api.PutAppSecretRequest{Value: "v2"}, http.StatusOK)
	f.write(http.MethodDelete, "/secrets/next_public_url?guard=false", nil, http.StatusNoContent)
	if f.secretExists("next_public_url") {
		t.Fatal("the lower-case key was not removed")
	}
}
