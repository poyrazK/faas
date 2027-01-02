package agentcontexts_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// adr: 20261218233807
func TestSuggestRoutes(t *testing.T) {
	const ai = "bbbbbbbb-0000-0000-0000-000000000009"
	s, pool := openStoreWithPool(t)
	if _, err := pool.Exec(context.Background(), `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'ai', 'openai')`, ai, acctID); err != nil {
		t.Fatal(err)
	}
	srv := server(t, &agentcontexts.Handler{Store: s})
	base := srv.URL + "/v1/agent-context-packages/shop"
	if resp, body := do(t, "POST", base+"/versions?live=true", tgz(t, map[string]string{"instructions/ui.md": "Use Dialog.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	good := `{"integration":"` + ai + `","model":"m"}`
	refused := func(body, code string, status int) {
		t.Helper()
		if resp, got := do(t, "POST", base+"/suggestions", strings.NewReader(body), nil); resp.StatusCode != status || !strings.Contains(got, code) {
			t.Errorf("%s = %d %s, want %d %s", body, resp.StatusCode, got, status, code)
		}
	}
	refused(`{`, api.CodeValidation, http.StatusBadRequest)
	refused(`{"integration":"`+ai+`"}`, "validation_error", http.StatusBadRequest)
	refused(`{"integration":"`+acctID+`","model":"m"}`, "agent_context_draft_with_unavailable", http.StatusUnprocessableEntity)
	refused(good, "agent_context_no_evidence", http.StatusUnprocessableEntity)
	if resp, body := doRun(t, "GET", base+"/versions/live/files/instructions/ui.md", "task-1", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("read: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", srv.URL+"/v1/agent-context-runs/task-1/outcome", strings.NewReader(`{"result":"failure","note":"used alert()"}`), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("outcome: %d %s", resp.StatusCode, body)
	}
	var out api.AgentContextSuggestion
	if resp, body := do(t, "POST", base+"/suggestions", strings.NewReader(`{"integration":"`+ai+`","model":"m","dry_run":true}`), &out); resp.StatusCode != http.StatusOK ||
		out.State != "estimate" || out.Estimate == nil || out.Estimate.CostMillicentsMax != nil || out.Failures != 1 {
		t.Fatalf("estimate = %d %s", resp.StatusCode, body)
	}
	// The preview never starts a request, whatever the body says.
	out = api.AgentContextSuggestion{}
	if resp, body := do(t, "POST", base+"/suggestions/preview", strings.NewReader(good), &out); resp.StatusCode != http.StatusOK || out.State != "estimate" || out.ID != "" {
		t.Fatalf("preview = %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", base+"/suggestions", strings.NewReader(good), &out); resp.StatusCode != http.StatusAccepted || out.ID == "" {
		t.Fatalf("start = %d %s", resp.StatusCode, body)
	}
	refused(good, "agent_context_suggestion_running", http.StatusConflict)
	if resp, body := do(t, "GET", base+"/suggestions/"+out.ID, nil, &out); resp.StatusCode != http.StatusOK || out.State != "running" {
		t.Fatalf("get = %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", base+"/suggestions/"+acctID, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown request = %d", resp.StatusCode)
	}
	var p api.AgentContextProposal
	if resp, body := do(t, "POST", base+"/proposals", strings.NewReader(`{"correction":"Never use alert()."}`), &p); resp.StatusCode != http.StatusCreated {
		t.Fatalf("propose = %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", base+"/proposals/"+p.ID+"/redraft", nil, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("redraft of a proposal no model drafted = %d %s", resp.StatusCode, body)
	}
}
