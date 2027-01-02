// adr: 20261218233807

package mcpmanagement

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type contextAPI struct {
	proposal  api.AgentContextProposal
	live      int
	files     map[string]string // "<version>/<path>"
	approve   bool              // promote and set live answer approval_required until set
	writes    []string
	reasons   []string
	diffAdded []string
}

const contextBase = "/v1/agent-context-packages/shop"

func (f *contextAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	estimate := r.URL.Path == contextBase+"/suggestions/preview"
	if r.Method != http.MethodGet && !estimate {
		body, _ := io.ReadAll(r.Body)
		f.reasons = append(f.reasons, r.Header.Get(api.AgentReasonHeader))
		if (strings.HasSuffix(r.URL.Path, "/promote") || strings.HasSuffix(r.URL.Path, "/live")) && !f.approve {
			p := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired, "Approval required", "ask")
			p.AgentApproval = &api.AgentApprovalPendingInfo{ID: "a1", Category: "production", ReviewURL: "https://example.com/a1"}
			api.WriteProblem(w, p)
			return
		}
		f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body))))
	}
	previous := 1
	var out any
	switch route := r.Method + " " + strings.TrimPrefix(r.URL.Path, contextBase); {
	case route == "GET /v1/account":
		out = map[string]any{"id": "acct", "email": "x@example.com"}
	case route == "GET " || route == "PUT /live":
		out = api.AgentContextPackage{Name: "shop", LiveVersion: &f.live, PreviousLiveVersion: &previous}
	case route == "GET /usage":
		out = api.AgentContextUsage{Package: "shop", Version: 2, Runs: 5}
	case route == "GET /proposals":
		out = api.AgentContextProposalList{Proposals: []api.AgentContextProposal{f.proposal}}
	case strings.HasPrefix(route, "GET /proposals/p1"), strings.HasPrefix(route, "POST /proposals"):
		out = f.proposal
	case route == "POST /v1/agent-context-needs/answer":
		out = api.AgentContextNeedAnswerResult{Answered: 1, Proposal: "p1"}
	case route == "GET /diff":
		out = api.AgentContextDiff{Package: "shop", From: 2, To: 3, Added: f.diffAdded, Changed: []string{"instructions/rules.md"}}
	case strings.HasPrefix(route, "GET /versions/"):
		version, path, _ := strings.Cut(strings.TrimPrefix(route, "GET /versions/"), "/files/")
		_, _ = io.WriteString(w, f.files[version+"/"+path])
		return
	case route == "GET /evaluations":
		out = api.AgentContextEvaluationList{Evaluations: []api.AgentContextEvaluation{{ID: "mine", CandidateVersion: 3}, {ID: "other", CandidateVersion: 9}}}
	case route == "POST /evaluations":
		out = api.AgentContextEvaluation{ID: "e1"}
	case estimate, route == "POST /suggestions", route == "GET /suggestions/s1":
		out = api.AgentContextSuggestion{ID: "s1", Failures: 7}
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func newContextFixture(t *testing.T) (*management, *contextAPI) {
	version := 3
	f := &contextAPI{live: 2, approve: true,
		proposal: api.AgentContextProposal{ID: "p1", Package: "shop", BaseVersion: 2, Version: &version, Status: api.AgentContextProposalReady, DraftWith: "i1"},
		files: map[string]string{"1/instructions/rules.md": "old rule\n", "2/instructions/rules.md": "Be brief.\n",
			"3/instructions/rules.md": "Be brief.\nNever use alert().\n"}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	_, m, err := newManagementServer(api.NewClient(srv.URL, testToken), Options{APIBase: srv.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}})
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func contextJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestContextProposalShowsItsChangeAndOnlyItsTests(t *testing.T) {
	m, f := newContextFixture(t)
	out, err := m.contextProposal(t.Context(), contextProposalArgs{Package: "shop", Proposal: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contextJSON(t, out); !strings.Contains(got, `+Never use alert().`) || !strings.Contains(got, `"mine"`) || strings.Contains(got, `"other"`) {
		t.Fatalf("proposal = %s", got)
	}

	// A long change is cut in all, and says so.
	f.diffAdded = []string{"knowledge/a.md", "knowledge/b.md"}
	f.files["3/knowledge/a.md"] = strings.Repeat("é line\n", contextReviewDiffBytes/4)
	f.files["3/knowledge/b.md"] = "b\n"
	out, err = m.contextProposal(t.Context(), contextProposalArgs{Package: "shop", Proposal: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	changes := out.(map[string]any)["changes"].([]contextFileChange)
	if len(changes) != 3 || len(changes[0].Diff) > contextReviewDiffBytes || changes[0].Note == "" || changes[1].Diff != "" || changes[1].Note == "" {
		t.Fatalf("changes = %d, first %d bytes note %q, second %q note %q", len(changes), len(changes[0].Diff), changes[0].Note, changes[1].Diff, changes[1].Note)
	}
	if len(f.writes) != 0 {
		t.Fatalf("reads wrote %v", f.writes)
	}
}

func TestContextDraftsAreWrittenAtOnce(t *testing.T) {
	m, f := newContextFixture(t)
	for _, tc := range []struct {
		args contextProposeArgs
		want string
	}{
		{contextProposeArgs{Text: "Use Dialog.", Run: "task-1"}, `POST ` + contextBase + `/proposals {"run":"task-1","correction":"Use Dialog."}`},
		{contextProposeArgs{Text: "30 days.", Topic: "refunds", Path: "knowledge/refunds.md"},
			`POST /v1/agent-context-needs/answer {"topic":"refunds","context":"shop","path":"knowledge/refunds.md","answer":"30 days."}`},
	} {
		f.writes, tc.args.Package = nil, "shop"
		if _, err := m.proposeContextChange(t.Context(), tc.args); err != nil {
			t.Fatal(err)
		}
		if len(f.writes) != 1 || f.writes[0] != tc.want {
			t.Errorf("writes %q, want %q", f.writes, tc.want)
		}
	}
	f.writes = nil
	if _, err := m.discardContextProposal(t.Context(), contextProposalArgs{Package: "shop", Proposal: "p1"}); err != nil || len(f.writes) != 1 {
		t.Errorf("discard = %v, writes %q", err, f.writes)
	}
}

// Planning spends and changes nothing. One approved plan runs once, however
// often it is retried.
func TestContextPlansThenRunsOnce(t *testing.T) {
	calls := 5
	for _, tc := range []struct {
		args   planContextChangeArgs
		review string
		want   string
	}{
		{planContextChangeArgs{Op: contextOpSuggest, Integration: "i1", Model: "m", Calls: &calls}, `"failures":7`, `POST ` + contextBase + `/suggestions {"integration":"i1","model":"m","test_calls":5}`},
		{planContextChangeArgs{Op: contextOpTest, Proposal: "p1", Integration: "i1", Model: "m"}, "Never use alert", `POST ` + contextBase + `/evaluations {"proposal":"p1","judge_integration":"i1","judge_model":"m"}`},
		{planContextChangeArgs{Op: contextOpRedraft, Proposal: "p1"}, `"p1"`, `POST ` + contextBase + `/proposals/p1/redraft`},
		{planContextChangeArgs{Op: contextOpPromote, Proposal: "p1"}, "Never use alert", `POST ` + contextBase + `/proposals/p1/promote`},
		{planContextChangeArgs{Op: contextOpPullRequest, Proposal: "p1"}, "Never use alert", `POST ` + contextBase + `/proposals/p1/pull-request`},
		{planContextChangeArgs{Op: contextOpRollback}, `"to":1`, `PUT ` + contextBase + `/live {"version":1}`},
	} {
		t.Run(tc.args.Op, func(t *testing.T) {
			m, f := newContextFixture(t)
			tc.args.Package, tc.args.Reason = "shop", "runs fail"
			plan, err := m.planContextChange(t.Context(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.writes) != 0 {
				t.Fatalf("planning wrote %v", f.writes)
			}
			saved := plan.(reviewedPlan)
			if got := contextJSON(t, saved.Review); !strings.Contains(got, tc.review) || saved.Effect == "" {
				t.Fatalf("review = %s, effect %q", got, saved.Effect)
			}
			for range 2 {
				if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: saved.ID}); err != nil {
					t.Fatal(err)
				}
			}
			if len(f.writes) != 1 || f.writes[0] != tc.want {
				t.Fatalf("writes %q, want one %q", f.writes, tc.want)
			}
		})
	}
}

// The plan outlives the wait for a person, who sees why the agent asks.
func TestContextPromoteWaitsForAPerson(t *testing.T) {
	m, f := newContextFixture(t)
	f.approve = false
	plan, err := m.planContextChange(t.Context(), planContextChangeArgs{Package: "shop", Op: contextOpPromote, Proposal: "p1", Reason: "stops alert()"})
	if err != nil {
		t.Fatal(err)
	}
	args := applyArgs{PlanID: plan.(reviewedPlan).ID}
	ctx := m.withPlanReason(t.Context(), args)
	if _, err := m.applyReviewedChange(ctx, args); err == nil || !strings.Contains(err.Error(), "ask") {
		t.Fatalf("apply before the approval = %v", err)
	}
	if len(f.writes) != 0 || len(f.reasons) != 1 || f.reasons[0] != "stops alert()" {
		t.Fatalf("writes %q, reasons %q", f.writes, f.reasons)
	}
	f.approve = true
	if _, err := m.applyReviewedChange(ctx, args); err != nil || len(f.writes) != 1 {
		t.Fatalf("apply after the approval = %v, writes %q", err, f.writes)
	}
}

func TestContextChangeRefusals(t *testing.T) {
	m, f := newContextFixture(t)
	n := 30
	for name, a := range map[string]planContextChangeArgs{
		"no reason":              {Op: contextOpRollback},
		"unknown op":             {Op: "set_live", Reason: "x"},
		"no proposal":            {Op: contextOpPromote, Reason: "x"},
		"no model":               {Op: contextOpSuggest, Integration: "i1", Reason: "x"},
		"too many calls":         {Op: contextOpSuggest, Integration: "i1", Model: "m", Calls: &n, Reason: "x"},
		"promote with a model":   {Op: contextOpPromote, Proposal: "p1", Model: "m", Reason: "x"},
		"rollback of a proposal": {Op: contextOpRollback, Proposal: "p1", Reason: "x"},
	} {
		a.Package = "shop"
		if _, err := m.planContextChange(t.Context(), a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for name, a := range map[string]contextProposeArgs{
		"no text":           {},
		"topic, no path":    {Text: "x", Topic: "refunds"},
		"topic and run":     {Text: "x", Topic: "refunds", Path: "knowledge/a.md", Run: "r"},
		"run with a space":  {Text: "x", Run: "a b"},
		"text over the cap": {Text: strings.Repeat("x", api.AgentContextAnswerMaxBytes+1)},
	} {
		a.Package = "shop"
		if _, err := m.proposeContextChange(t.Context(), a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	f.proposal.Status = api.AgentContextProposalDiscarded
	if _, err := m.planContextChange(t.Context(), planContextChangeArgs{Package: "shop", Op: contextOpPromote, Proposal: "p1", Reason: "x"}); err == nil {
		t.Error("a discarded proposal was planned")
	}

	// Somebody else changed the live version after the review.
	plan, err := m.planContextChange(t.Context(), planContextChangeArgs{Package: "shop", Op: contextOpRollback, Reason: "x"})
	if err != nil {
		t.Fatal(err)
	}
	f.live = 7
	if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: plan.(reviewedPlan).ID}); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("stale rollback = %v", err)
	}
	f.live = 2
	// A connection narrowed after the plan may not apply it either.
	m.opts.Org = "acme"
	if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: plan.(reviewedPlan).ID}); err == nil {
		t.Error("an organization's connection rolled back")
	}
	if _, err := m.proposeContextChange(t.Context(), contextProposeArgs{Package: "shop", Text: "x"}); err == nil {
		t.Error("an organization's connection drafted")
	}
	if len(f.writes) != 0 {
		t.Fatalf("writes %v", f.writes)
	}
}
