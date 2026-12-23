package agentsessions

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentDeployment struct {
	deployedWorkflow
	id string
}

func (d agentDeployment) LiveDeploymentForScope(context.Context, string, string) (state.Deployment, error) {
	return state.Deployment{ID: d.id, Workflows: json.RawMessage(`[{"name":"ordinary","code":{"path":"/run"}},{"name":"repair","code":{"run":"repair"}},{"name":"review","code":{"run":"review","agent_session":true}},{"name":"dag","steps":[]}]`)}, nil
}
func browse(h Handler, s Scope, q string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/?"+q, nil)
	req.SetPathValue("name", s.Workflow)
	w := httptest.NewRecorder()
	h.Serve(w, req, state.Account{ID: s.Account, Plan: api.PlanPro}, state.App{ID: s.App})
	return w
}
func TestDiscoverAgents(t *testing.T) {
	h, s, _, run := fixture(t)
	var dep string
	if err := h.Sessions.Pool.QueryRow(t.Context(), "SELECT deployment_id FROM workflow_runs WHERE id=$1", run).Scan(&dep); err != nil {
		t.Fatal(err)
	}
	h.Workflows = agentDeployment{id: dep}
	s.Workflow = ""
	verify := func(expected ...string) {
		var c catalog
		check(t, browse(h, s, ""), 200, &c)
		if !slices.Equal(c.Items, expected) {
			t.Fatal(c, expected)
		}
	}
	verify("review")
	step(t, h, run, 0, "session.verify", json.RawMessage("3"))
	verify("repair", "review")
	h.Workflows = agentDeployment{id: uuid.NewString()}
	verify("review")
}
func TestSearchSessionHistory(t *testing.T) {
	h, s, id, run := fixture(t)
	var empty Session
	check(t, call(h, s, "POST", "", "second", "{}"), 201, &empty)
	var page historyPage
	check(t, browse(h, s, "limit=1"), 200, &page)
	if len(page.Items) != 1 || page.Items[0].ID != empty.ID || page.Next != empty.ID {
		t.Fatal(page)
	}
	check(t, browse(h, s, "after="+page.Next), 200, &page)
	if len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].State != "running" {
		t.Fatal(page)
	}
	raw := map[string]any{"sessionId": id, "text": "private response", "stopReason": "stop", "used": Usage{Tokens: 5}}
	if _, err := h.Sessions.Pool.Exec(t.Context(), "UPDATE workflow_runs SET status='succeeded',output=$2 WHERE id=$1", run, raw); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"q=FIX", "q=" + id} {
		w := browse(h, s, q)
		check(t, w, 200, &page)
		if len(page.Items) != 1 || page.Items[0].State != "ready" || page.Items[0].Title != "fix" || page.Items[0].Count != 1 || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Body)
		}
	}
	for _, foreign := range []Scope{{uuid.NewString(), s.App, s.Workflow}, {s.Account, uuid.NewString(), s.Workflow}, {s.Account, s.App, "other"}} {
		check(t, browse(h, foreign, "q=fix"), 200, &page)
		if len(page.Items) != 0 {
			t.Fatal(page)
		}
	}
	for _, bad := range []string{"limit=51", "limit=0", "after=bad", "q=" + strings.Repeat("a", 129)} {
		check(t, browse(h, s, bad), 400, nil)
	}
	check(t, browse(h, s, "q=%25"), 200, &page)
	if len(page.Items) != 0 {
		t.Fatal(page)
	}
}
