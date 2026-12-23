// adr: 20261218142233 amendment 3 — a tool's owner lists its calls by
// caller and state, page by page, with totals on the first page; an agent's
// grant names its terms in the URL the approver sees.
package sandboxes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxToolCalls answers the newest call first and records the query.
func (s *toolStore) SandboxToolCalls(_ context.Context, q agentstore.SandboxToolCallQuery) ([]agentstore.SandboxToolCallRecord, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	s.history = q
	var out []agentstore.SandboxToolCallRecord
	for i := len(s.calls) - 1; i >= 0 && len(out) < q.Limit; i-- {
		out = append(out, agentstore.SandboxToolCallRecord{SandboxToolCall: *s.calls[i]})
	}
	return out, nil
}

func (s *toolStore) SandboxToolCallTotals(context.Context, agentstore.SandboxToolCallQuery) (agentstore.SandboxToolCallTotals, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	return agentstore.SandboxToolCallTotals{Calls: int64(len(s.calls))}, nil
}

func listToolCalls(t *testing.T, f *fixture, name, query string) (int, api.ListSandboxToolCallsResponse) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/"+name+"/calls?"+query, nil)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	f.h.ListToolCalls(w, r, pro())
	var out api.ListSandboxToolCallsResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestToolOwnerListsCallsPageByPage(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	const first, second = "00000000-0000-4000-8000-0000000000c1", "00000000-0000-4000-8000-0000000000c2"
	ts.calls = []*agentstore.SandboxToolCall{{ID: first, N: 1, State: api.SandboxToolCallSucceeded},
		{ID: second, N: 1, State: api.SandboxToolCallFailed, ErrorCode: api.SandboxToolCallErrTool}}
	code, page := listToolCalls(t, f, "analyze-report", "limit=1&caller=B@Example.com")
	if code != http.StatusOK || len(page.Calls) != 1 || page.Calls[0].ID != second || page.NextCursor != second ||
		page.Calls[0].Error == nil || page.Calls[0].Caller.Kind != api.SandboxToolCallerOwner {
		t.Fatalf("first page = %d %+v", code, page)
	}
	if page.Totals == nil || page.Totals.Calls != 2 || page.Totals.RetentionDays != api.SandboxToolCallRetentionDays {
		t.Fatalf("totals = %+v", page.Totals)
	}
	if q := ts.history; q.Caller != "b@example.com" || q.Own || q.AccountID != account || q.ToolID != "t-1" {
		t.Fatalf("query = %+v", q)
	}
	if _, page = listToolCalls(t, f, "analyze-report", "caller=me&state=failed&cursor="+second); page.Totals != nil || page.NextCursor != "" ||
		!ts.history.Own || ts.history.Caller != "" || ts.history.State != "failed" || ts.history.Before != second {
		t.Fatalf("later page = %+v for %+v", page, ts.history)
	}
	for _, bad := range []string{"state=done", "limit=0", "limit=201", "cursor=c-1", "caller=a%20b"} {
		if code, _ := listToolCalls(t, f, "analyze-report", bad); code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want a validation problem", bad, code)
		}
	}
	if code, _ := listToolCalls(t, f, "owner.analyze-report", ""); code == http.StatusOK {
		t.Error("a grantee listed the owner's history")
	}
}

// An agent key's grant is refused unless its URL names the body's terms: a
// person approves the URL.
func TestAgentGrantNamesItsTermsInTheURL(t *testing.T) {
	f, _ := grantedTool(t, `{"grantee":"b@example.com","calls_per_day":5}`)
	body := api.GrantSandboxToolRequest{Grantee: "b@example.com", CallsPerDay: 5}
	raw, _ := json.Marshal(body)
	agent := &state.APIKey{ID: "k-1", AccountID: account, Scopes: []string{api.ScopeAgent}}
	if !middleware.ProjectLimitable(*agent) {
		t.Fatal("the fixture's key is not an agent's")
	}
	grant := func(key *state.APIKey, query string) int {
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-tools/analyze-report/grants?"+query, bytes.NewReader(raw))
		r.SetPathValue("name", "analyze-report")
		r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil))
		w := httptest.NewRecorder()
		f.h.GrantTool(w, r, pro())
		return w.Code
	}
	if code := grant(agent, body.Terms().Encode()); code != http.StatusCreated {
		t.Fatalf("an agent's grant with its terms = %d", code)
	}
	if code := grant(nil, ""); code != http.StatusCreated {
		t.Fatalf("a person's grant without terms = %d", code)
	}
	other := url.Values{"grantee": {"b@example.com"}, "calls_per_day": {"1"}}.Encode()
	for name, code := range map[string]int{"agent without terms": grant(agent, ""), "agent with other terms": grant(agent, other),
		"person with other terms": grant(nil, other)} {
		if code == http.StatusCreated {
			t.Errorf("%s was granted", name)
		}
	}
}
