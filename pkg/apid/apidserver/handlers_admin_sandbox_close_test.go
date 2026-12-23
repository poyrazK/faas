package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func doSandboxClose(t *testing.T, e apidserver.TestEnv, targetID, body, idem string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/accounts/"+targetID+"/sandbox-sessions/close", bytes.NewBufferString(body))
	e.AddAdminSession(t, req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idem)
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

// An operator closes every sandbox session of another account, with the
// operator_closed outcome.
func TestAdminCloseAccountSandboxes(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	target, err := (*e.Store()).CreateAccount(context.Background(), "beta@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("seed target: %v", err)
	}
	fake := &fakeSandboxKeys{}
	(*e.S()).SetSandboxKeyGuardForTest(fake)

	rec := doSandboxClose(t, e, target.ID, `{"note":"beta access ended"}`, "close-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("close: status %d body %s", rec.Code, rec.Body)
	}
	var out api.AccountSandboxCloseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.AccountID != target.ID || !slices.Equal(out.Closed, []string{"00000000-0000-4000-8000-0000000000bb"}) {
		t.Fatalf("response = %+v", out)
	}
	want := []closedByKey{{"account:" + target.ID, apidserver.SandboxOutcomeOperatorClosed}}
	if got := fake.closes(); !slices.Equal(got, want) {
		t.Fatalf("closes = %+v, want %+v", got, want)
	}
}

func TestAdminCloseAccountSandboxes_Validation(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	(*e.S()).SetSandboxKeyGuardForTest(&fakeSandboxKeys{})
	for _, tc := range []struct {
		name, target, body string
		want               int
		code               string
	}{
		{"bad uuid", "not-a-uuid", `{"note":"abc"}`, http.StatusBadRequest, api.CodeValidation},
		{"short note", "00000000-0000-4000-8000-000000000001", `{"note":"x"}`, http.StatusBadRequest, api.CodeValidation},
		{"unknown account", "00000000-0000-4000-8000-000000000001", `{"note":"beta ended"}`, http.StatusNotFound, api.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doSandboxClose(t, e, tc.target, tc.body, "v-"+tc.name)
			apidserver.AssertProblem(t, rec, tc.want, tc.code)
		})
	}
}

// Without a sandbox store the route answers capacity_unavailable.
func TestAdminCloseAccountSandboxes_NotConfigured(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	(*e.S()).SetSandboxKeyGuardForTest(nil)
	rec := doSandboxClose(t, e, (*e.Acct()).ID, `{"note":"beta ended"}`, "nc-1")
	apidserver.AssertProblem(t, rec, http.StatusServiceUnavailable, api.CodeCapacity)
}

// A customer with an admin-scoped key who is not an operator cannot close
// anyone's sessions.
func TestAdminCloseAccountSandboxes_NonOperatorForbidden(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "allowed@example.com", "intruder@example.com")
	fake := &fakeSandboxKeys{}
	(*e.S()).SetSandboxKeyGuardForTest(fake)
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/accounts/"+(*e.Acct()).ID+"/sandbox-sessions/close",
		bytes.NewBufferString(`{"note":"close them"}`))
	rec := httptest.NewRecorder()
	(*e.S()).RequireOperator((*e.S()).CloseAccountSandboxesForTest)(rec, req, (*e.Acct()))
	apidserver.AssertProblem(t, rec, http.StatusForbidden, "admin_required")
	if len(fake.closes()) != 0 {
		t.Fatal("a non-operator closed sessions")
	}
}
