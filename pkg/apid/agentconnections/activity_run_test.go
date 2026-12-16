package agentconnections_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261211105719 amendment 2 — an activity entry a keyless CI run made
// names the run with its link, and ?run keeps one run's entries.
func TestActivityNamesTheKeylessRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	key := f.key("ci-acme-api", []string{api.ScopeAgent, api.ScopeDeployWrite}, time.Hour)
	_, hash, _ := api.GenerateAgentRunToken()
	tokenID, err := f.store.InsertOIDCExchangedToken(ctx, &state.OIDCExchangedToken{AccountID: f.acct.ID, AgentKeyID: key.ID, TokenHash: hash,
		ExpiresAt: time.Now().Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:acme/api:ref:refs/heads/main",
		Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead},
		AgentRun: &state.AgentRunIdentity{Repository: "acme/api", WorkflowRef: "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main",
			Ref: "refs/heads/main", SHA: "0123456789abcdef", RunID: 4242, RunAttempt: 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{tokenID, ""} {
		if err := f.store.RecordAgentActivity(ctx, state.AgentActivity{KeyID: key.ID, AccountID: f.acct.ID, Method: "POST",
			Path: "/v1/apps/a/deploy", Status: 202, RunTokenID: run}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	get := func(query string) (*httptest.ResponseRecorder, api.AgentActivityResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/agent-connections/"+key.ID+"/activity"+query, nil)
		req = req.WithContext(authmw.WithPrincipal(req.Context(), f.acct, nil, nil))
		req.SetPathValue("id", key.ID)
		w := httptest.NewRecorder()
		agentconnections.Activity(f.deps)(w, req, f.acct)
		var out api.AgentActivityResponse
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return w, out
	}

	w, all := get("")
	if w.Code != http.StatusOK || len(all.Activity) != 2 || all.Activity[0].Run != nil {
		t.Fatalf("all = %d %+v", w.Code, all)
	}
	run := all.Activity[1].Run
	if run == nil || run.RunID != 4242 || run.RunAttempt != 2 || run.Repository != "acme/api" ||
		run.URL != "https://github.com/acme/api/actions/runs/4242/attempts/2" {
		t.Fatalf("run = %+v", run)
	}
	if w, one := get("?run=4242"); w.Code != http.StatusOK || len(one.Activity) != 1 || one.Activity[0].Run == nil {
		t.Fatalf("?run=4242 = %d %+v", w.Code, one)
	}
	for _, bad := range []string{"?run=0", "?run=-1", "?run=abc"} {
		if w, _ := get(bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", bad, w.Code)
		}
	}
}
