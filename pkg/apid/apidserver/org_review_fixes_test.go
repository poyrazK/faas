package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// An owner-role key bound to the company organization is the organization's
// automation: it cannot turn off two-factor enforcement, change the plan or
// move the billing email, which keys could while the lax step-up let them
// through (org review 2026-12-19). The owner's own key still can.
func TestCompanyKeysCannotChangeWhoGetsInOrPays(t *testing.T) {
	srv, _, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	_, _, ownerKey, _, _ := orgPolicyFixture(t, store)
	rec := flowBearer(h, http.MethodPost, "/v1/orgs/policy-team/keys", ownerKey, `{"label":"ci"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("owner minting an org key = %d %s", rec.Code, rec.Body.String())
	}
	var minted api.APIKeyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &minted); err != nil || minted.Plaintext == "" {
		t.Fatalf("org key response %s: %v", rec.Body.String(), err)
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, "/v1/orgs/policy-team/security-policy", `{"require_mfa":false}`},
		{http.MethodPatch, "/v1/orgs/policy-team/plan", `{"plan":"scale"}`},
		{http.MethodPut, "/v1/orgs/policy-team/billing/email", `{"billing_email":"elsewhere@example.com"}`},
		{http.MethodGet, "/v1/orgs/policy-team/billing/portal", ""},
		{http.MethodPost, "/v1/orgs/policy-team/overage-cap", `{"cap_cents":100000}`},
		{http.MethodPut, "/v1/orgs/policy-team/egress-overage", `{"enabled":true}`},
	} {
		rec := flowBearer(h, tc.method, tc.path, minted.Plaintext, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeOrgKeyPersonRequired) {
			t.Fatalf("%s %s with the company key = %d %s, want 403 %s", tc.method, tc.path, rec.Code, rec.Body.String(), api.CodeOrgKeyPersonRequired)
		}
	}
	if rec := flowBearer(h, http.MethodPut, "/v1/orgs/policy-team/security-policy", ownerKey, `{"require_mfa":false}`); rec.Code != http.StatusOK {
		t.Fatalf("the owner's own key = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// An organization name is bounded and plain, since invitation mail carries
// it to any address; revoking an unknown org key is a 404, not a 500.
func TestOrgNamesAndUnknownKeyRevocation(t *testing.T) {
	srv, _, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	_, _, ownerKey, _, _ := orgPolicyFixture(t, store)
	for _, name := range []string{strings.Repeat("a", api.OrgNameMaxChars+1), "Acme https://evil.example/login", "Acme\u202Etxt.exe"} {
		body, _ := json.Marshal(map[string]string{"name": name})
		if rec := flowBearer(h, http.MethodPatch, "/v1/orgs/policy-team", ownerKey, string(body)); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("rename to %q = %d %s, want 422", name, rec.Code, rec.Body.String())
		}
	}
	if rec := flowBearer(h, http.MethodPatch, "/v1/orgs/policy-team", ownerKey, `{"name":"  Policy Team Two  "}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Policy Team Two"`) {
		t.Fatalf("valid rename = %d %s", rec.Code, rec.Body.String())
	}
	if rec := flowBearer(h, http.MethodDelete, "/v1/orgs/policy-team/keys/"+uuid.NewString(), ownerKey, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("revoking an unknown key = %d %s, want 404", rec.Code, rec.Body.String())
	}
}
