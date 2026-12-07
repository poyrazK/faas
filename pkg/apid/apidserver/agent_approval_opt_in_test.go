// adr: 20261104140058
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Approvals are opt-in (ADR-20261104140058 amendment 2026-12-06): an agent
// that chose nothing asks only before billing changes. A person widens that
// for the account or one connection, and resets either; the agent cannot.
func TestHandlers_AgentApprovalsAreOptIn(t *testing.T) {
	srv, store := apidserver.NewCliAuthTestServer(t)
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "opt-in@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"one-svc", "two-svc", "three-svc"} {
		if _, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: slug, Type: state.AppTypeApp}); err != nil {
			t.Fatal(err)
		}
	}
	mint := func(label string, scopes ...string) (string, state.APIKey) {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		key, err := store.CreateAPIKey(ctx, acct.ID, hash, label, scopes)
		if err != nil {
			t.Fatalf("CreateAPIKey %s: %v", label, err)
		}
		return plaintext, key
	}
	agent, agentKey := mint("opt-in-agent", api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite)
	owner, _ := mint("opt-in-admin", api.ScopeAdmin)
	call := func(key, method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		srv.ServeHTTP(rec, r)
		return rec
	}
	settings := func(rec *httptest.ResponseRecorder) api.AgentApprovalSettingsResponse {
		t.Helper()
		var out api.AgentApprovalSettingsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("approval settings = %d %s", rec.Code, rec.Body)
		}
		return out
	}
	asks := func(rec *httptest.ResponseRecorder) bool {
		return rec.Code == http.StatusPreconditionRequired && strings.Contains(rec.Body.String(), "approval_required")
	}
	connection := "/v1/agent-connections/" + agentKey.ID + "/approvals"

	// The default: billing only, so a delete goes straight through.
	if got := settings(call(owner, http.MethodGet, "/v1/account/agent-approvals", "")); got.Source != api.AgentApprovalSourceDefault || strings.Join(got.ApprovalCategories, ",") != "billing" {
		t.Fatalf("account default = %+v; want billing from the platform default", got)
	}
	if got := settings(call(agent, http.MethodGet, connection, "")); got.Source != api.AgentApprovalSourceDefault || strings.Join(got.ApprovalCategories, ",") != "billing" {
		t.Fatalf("the agent's own read = %+v", got)
	}
	if rec := call(agent, http.MethodDelete, "/v1/apps/one-svc", ""); asks(rec) || rec.Code >= 300 {
		t.Fatalf("default delete = %d %s; want it to run", rec.Code, rec.Body)
	}

	// The agent cannot widen or narrow what it asks for.
	if rec := call(agent, http.MethodPut, connection, `{"approval_categories":["none"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent PUT own approvals = %d %s; want 403", rec.Code, rec.Body)
	}
	if rec := call(agent, http.MethodPut, "/v1/account/agent-approvals", `{"approval_categories":["none"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent PUT account approvals = %d %s; want 403", rec.Code, rec.Body)
	}
	if rec := call(owner, http.MethodPut, "/v1/account/agent-approvals", `{"approval_categories":["everything"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown category = %d %s; want 400", rec.Code, rec.Body)
	}

	// The account opts in: existing connections follow it.
	if got := settings(call(owner, http.MethodPut, "/v1/account/agent-approvals", `{"approval_categories":["delete","billing"]}`)); got.Source != api.AgentApprovalSourceAccount || strings.Join(got.ApprovalCategories, ",") != "delete,billing" {
		t.Fatalf("account PUT = %+v", got)
	}
	if rec := call(agent, http.MethodDelete, "/v1/apps/two-svc", ""); !asks(rec) {
		t.Fatalf("delete after the account opted in = %d %s; want 428", rec.Code, rec.Body)
	}

	// One connection opts out; its reset follows the account again.
	if got := settings(call(owner, http.MethodPut, connection, `{"approval_categories":["none"]}`)); got.Source != api.AgentApprovalSourceConnection || len(got.ApprovalCategories) != 0 {
		t.Fatalf("connection PUT none = %+v", got)
	}
	if rec := call(agent, http.MethodDelete, "/v1/apps/two-svc", ""); asks(rec) || rec.Code >= 300 {
		t.Fatalf("delete after the connection opted out = %d %s; want it to run", rec.Code, rec.Body)
	}
	if got := settings(call(owner, http.MethodDelete, connection, "")); got.Source != api.AgentApprovalSourceAccount {
		t.Fatalf("connection reset = %+v; want the account default", got)
	}
	if rec := call(agent, http.MethodDelete, "/v1/apps/three-svc", ""); !asks(rec) {
		t.Fatalf("delete after the connection reset = %d %s; want 428", rec.Code, rec.Body)
	}

	// The account resets to the platform default.
	if got := settings(call(owner, http.MethodDelete, "/v1/account/agent-approvals", "")); got.Source != api.AgentApprovalSourceDefault {
		t.Fatalf("account reset = %+v", got)
	}
	if rec := call(agent, http.MethodDelete, "/v1/apps/three-svc", ""); asks(rec) || rec.Code >= 300 {
		t.Fatalf("delete after the account reset = %d %s; want it to run", rec.Code, rec.Body)
	}
}
