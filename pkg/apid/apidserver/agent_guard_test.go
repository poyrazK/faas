// adr: 20261213183141
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// A person sets an agent connection's limits and the agent reads them; the
// agent cannot change them. Past its write rate an agent's writes answer
// 429 agent_write_rate_limited; after the failure threshold of failed writes
// they answer 429 agent_paused while its reads still work, until a person
// resumes it.
func TestHandlers_AgentGuardrails(t *testing.T) {
	srv, store := apidserver.NewCliAuthTestServer(t)
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "guard-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	mint := func(label string, scopes ...string) (string, string) {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		key, err := store.CreateAPIKey(ctx, acct.ID, hash, label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return plaintext, key.ID
	}
	agent, agentID := mint("guarded-agent", api.ScopeAgent, api.ScopeAppsRead)
	owner, _ := mint("owner-admin", api.ScopeAdmin)
	call := func(key, method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		srv.ServeHTTP(rec, r)
		return rec
	}
	limits := func(rec *httptest.ResponseRecorder) api.AgentConnectionLimitsResponse {
		t.Helper()
		var out api.AgentConnectionLimitsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("limits = %d %s", rec.Code, rec.Body)
		}
		return out
	}
	code := func(rec *httptest.ResponseRecorder) string {
		var p api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return p.Code
	}
	path := "/v1/agent-connections/" + agentID + "/limits"

	got := limits(call(owner, http.MethodGet, path, ""))
	if got.Sandboxes.Value != 15 || got.WritesPerMinute.Value != 120 || got.WritesPerMinute.Own != nil || got.Pause != nil {
		t.Fatalf("defaults = %+v", got)
	}
	if rec := call(owner, http.MethodPut, path, `{"writes_per_minute": 100000}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("over the ceiling = %d %s", rec.Code, rec.Body)
	}
	got = limits(call(owner, http.MethodPut, path, `{"writes_per_minute": 3, "sandboxes": 2}`))
	if got.WritesPerMinute.Value != 3 || got.Sandboxes.Value != 2 || got.RunSandboxes.Value != 2 {
		t.Fatalf("after set = %+v", got)
	}
	got = limits(call(owner, http.MethodPut, path, `{"sandboxes": null}`))
	if got.Sandboxes.Value != 15 || got.Sandboxes.Own != nil || got.WritesPerMinute.Value != 3 {
		t.Fatalf("after null = %+v; want sandboxes default, writes kept", got)
	}
	if rec := call(agent, http.MethodPut, path, `{"writes_per_minute": 600}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent changing its limits = %d %s", rec.Code, rec.Body)
	}
	if self := limits(call(agent, http.MethodGet, "/v1/agent-connections/self/limits", "")); self.WritesPerMinute.Value != 3 {
		t.Fatalf("self = %+v", self)
	}

	// The agent's refused PUT above took one of its 3 writes.
	for i := range 2 {
		if rec := call(agent, http.MethodPut, "/v1/agent-connections/self", `{}`); code(rec) == api.CodeAgentWriteRateLimited {
			t.Fatalf("write %d rate limited early", i)
		}
	}
	rec := call(agent, http.MethodPut, "/v1/agent-connections/self", `{}`)
	if rec.Code != http.StatusTooManyRequests || code(rec) != api.CodeAgentWriteRateLimited || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("write past the rate = %d %s", rec.Code, rec.Body)
	}

	// The failure breaker: raise the rate so only failures count.
	limits(call(owner, http.MethodPut, path, `{"writes_per_minute": 600}`))
	for i := range api.AgentFailureBreakerThreshold {
		if rec := call(agent, http.MethodPut, "/v1/agent-connections/self", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("failing write %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	rec = call(agent, http.MethodPut, "/v1/agent-connections/self", `{}`)
	if rec.Code != http.StatusTooManyRequests || code(rec) != api.CodeAgentPaused {
		t.Fatalf("write while paused = %d %s", rec.Code, rec.Body)
	}
	self := limits(call(agent, http.MethodGet, "/v1/agent-connections/self/limits", ""))
	if self.Pause == nil || self.Pause.Failures != api.AgentFailureBreakerThreshold || self.Pause.LastStatus != http.StatusForbidden {
		t.Fatalf("pause while paused = %+v", self.Pause)
	}
	if got := limits(call(owner, http.MethodPut, path, `{"resume": true}`)); got.Pause != nil || got.WritesPerMinute.Value != 600 {
		t.Fatalf("after resume = %+v", got)
	}
	if rec := call(agent, http.MethodPut, "/v1/agent-connections/self", `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("write after resume = %d %s; want the handler's own 403", rec.Code, rec.Body)
	}
	if got := limits(call(owner, http.MethodPut, path, `{"default": true}`)); got.WritesPerMinute.Own != nil {
		t.Fatalf("after default = %+v", got)
	}
}
