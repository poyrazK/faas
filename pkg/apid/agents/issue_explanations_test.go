// adr: 20261223090000
package agents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	openaiIntegration    = "aaaaaaaa-0000-4000-8000-000000000001"
	anthropicIntegration = "bbbbbbbb-0000-4000-8000-000000000002"
)

// explainStore is fakeStore with integrations, the explainer agent's stored
// versions and one run.
type explainStore struct {
	fakeStore
	integrations []agentstore.ModelIntegration
	versions     []agentstore.VersionSpec
	name         string
	run          agentstore.IssueRun
	noCheckout   bool
	admissions   []agentstore.Admission
}

func (f *explainStore) ModelIntegrations(context.Context, string, int) ([]agentstore.ModelIntegration, error) {
	return f.integrations, nil
}

func (f *explainStore) IssueRuns(context.Context, string, string, []string, string, int) ([]agentstore.IssueRun, error) {
	return []agentstore.IssueRun{f.run}, nil
}

func (f *explainStore) Agent(_ context.Context, _, name string) (agentstore.Agent, agentstore.Version, error) {
	if len(f.versions) == 0 {
		return agentstore.Agent{}, agentstore.Version{}, agentstore.ErrNotFound
	}
	n := len(f.versions)
	return agentstore.Agent{Name: name}, agentstore.Version{Version: n, VersionSpec: f.versions[n-1]}, nil
}

func (f *explainStore) CreateAgent(_ context.Context, _, name, _ string, spec agentstore.VersionSpec, _ int) (agentstore.Agent, agentstore.Version, error) {
	f.name, f.versions = name, append(f.versions, spec)
	return agentstore.Agent{Name: name}, agentstore.Version{Version: 1, VersionSpec: spec}, nil
}

func (f *explainStore) AddVersion(_ context.Context, _, name string, spec agentstore.VersionSpec, _ int) (agentstore.Agent, agentstore.Version, error) {
	f.versions = append(f.versions, spec)
	return agentstore.Agent{Name: name}, agentstore.Version{Version: len(f.versions), VersionSpec: spec}, nil
}

func (f *explainStore) AdmitRun(_ context.Context, a agentstore.Admission) (agentstore.Run, bool, error) {
	f.admissions = append(f.admissions, a)
	if a.Checkout != nil && f.noCheckout {
		return agentstore.Run{}, false, agentstore.ErrCheckoutUnavailable
	}
	return agentstore.Run{ID: runID}, f.existing, nil
}

func issueUnderTest() agents.IssueToExplain {
	return agents.IssueToExplain{AppID: "app", Repository: "acme/shop", Commit: strings.Repeat("a", 40), InstallationID: 7,
		Input: issues.ExplanationInput{Evidence: issues.Evidence{ID: "issue", Title: "boom", Latest: &issues.EvidenceOccurrence{DeploymentID: "d1"}}}}
}

func explain(t *testing.T, store *explainStore, body api.CreateIssueExplanationRequest) *httptest.ResponseRecorder {
	t.Helper()
	if store.run.RunID == "" {
		store.run = agentstore.IssueRun{RunID: runID, IssueID: "issue", State: agentstore.StateQueued, QueuedAt: time.Now()}
	}
	h := newHandler(&store.fakeStore)
	h.Store = store
	w := httptest.NewRecorder()
	h.ExplainIssue(w, httptest.NewRequest(http.MethodPost, "/", nil), state.Account{ID: "acct", Plan: api.PlanPro}, body, issueUnderTest())
	return w
}

func TestExplainIssueAdmitsAToollessUntrustedRun(t *testing.T) {
	store := &explainStore{integrations: []agentstore.ModelIntegration{{ID: anthropicIntegration, Name: "claude", Provider: api.AgentModelAnthropic}}}
	if w := explain(t, store, api.CreateIssueExplanationRequest{}); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	spec, a := store.versions[0], store.admissions[0]
	if store.name != "gregale-issue-explainer-bbbbbbbb" || spec.Harness.Preset != "opencode" || spec.CapabilityPolicy != nil ||
		len(spec.Deliveries) != 0 || spec.AIBudgetMillicents != api.IssueExplanationAIBudgetMillicents || strings.Contains(spec.PromptTemplate, "{{") {
		t.Fatalf("agent %s %+v", store.name, spec)
	}
	if !a.InputUntrusted || a.Version != 1 || a.Prompt != nil || a.Checkout == nil || a.Checkout.InstallationID != 7 ||
		a.Issue.IssueID != "issue" || a.Issue.DeploymentID != "d1" || a.Issue.PerDay != api.IssueExplanationsPerDay[api.PlanPro.PlanIndex()] {
		t.Fatalf("admission %+v", a)
	}
	var input issues.ExplanationInput
	if err := json.Unmarshal(a.Inputs, &input); err != nil || input.Title != "boom" || input.SourceCommit != a.Checkout.Commit {
		t.Fatalf("input %s %v", a.Inputs, err)
	}
}

func TestExplainIssueReusesItsAgentAndReplacesAnEditedOne(t *testing.T) {
	store := &explainStore{integrations: []agentstore.ModelIntegration{{ID: openaiIntegration, Provider: api.AgentModelOpenAI}}}
	explain(t, store, api.CreateIssueExplanationRequest{})
	explain(t, store, api.CreateIssueExplanationRequest{})
	if len(store.versions) != 1 {
		t.Fatalf("%d versions after two requests", len(store.versions))
	}
	edited := store.versions[0]
	edited.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_sandbox", Mode: "allow"}}}
	store.versions = append(store.versions, edited)
	explain(t, store, api.CreateIssueExplanationRequest{})
	store.versions[2].Fanout = &api.AgentFanout{Count: 3}
	explain(t, store, api.CreateIssueExplanationRequest{})
	if last := store.admissions[3]; last.Version != 4 || last.Fanout == nil || last.Fanout.Count != 1 || store.versions[3].Fanout != nil {
		t.Fatalf("ran version %d as %+v", last.Version, last.Fanout)
	}
	if last := store.admissions[2]; last.Version != 3 || store.versions[2].CapabilityPolicy != nil {
		t.Fatalf("ran version %d with %+v", last.Version, store.versions[last.Version-1].CapabilityPolicy)
	}
}

func TestExplainIssueSource(t *testing.T) {
	list := []agentstore.ModelIntegration{{ID: openaiIntegration, Provider: api.AgentModelOpenAI}}
	off := false
	store := &explainStore{integrations: list}
	explain(t, store, api.CreateIssueExplanationRequest{Source: &off})
	gone := &explainStore{integrations: list, noCheckout: true}
	w := explain(t, gone, api.CreateIssueExplanationRequest{})
	for name, a := range map[string]agentstore.Admission{"declined": store.admissions[0], "installation gone": gone.admissions[len(gone.admissions)-1]} {
		if a.Checkout != nil || strings.Contains(string(a.Inputs), "source_commit") {
			t.Errorf("%s: checkout %+v input %s", name, a.Checkout, a.Inputs)
		}
	}
	if w.Code != http.StatusAccepted || len(gone.admissions) != 2 {
		t.Fatalf("%d after %d admissions", w.Code, len(gone.admissions))
	}
}

func TestExplainIssueIntegrationChoice(t *testing.T) {
	both := []agentstore.ModelIntegration{{ID: openaiIntegration, Name: "gpt", Provider: api.AgentModelOpenAI}, {ID: anthropicIntegration, Name: "claude", Provider: api.AgentModelAnthropic}}
	for name, tc := range map[string]struct {
		list []agentstore.ModelIntegration
		id   string
		want int
		text string
	}{
		"none":    {nil, "", http.StatusUnprocessableEntity, "with your own key"},
		"several": {both, "", http.StatusUnprocessableEntity, "gpt"},
		"unknown": {both, runID, http.StatusUnprocessableEntity, "not one of"},
		"named":   {both, anthropicIntegration, http.StatusAccepted, ""},
	} {
		w := explain(t, &explainStore{integrations: tc.list}, api.CreateIssueExplanationRequest{IntegrationID: tc.id})
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.text) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	running := &explainStore{integrations: both[:1]}
	running.existing = true
	if w := explain(t, running, api.CreateIssueExplanationRequest{}); w.Code != http.StatusOK || len(running.audits) != 0 {
		t.Errorf("already running: %d, audits %v", w.Code, running.audits)
	}
}

func TestIssueExplanationStates(t *testing.T) {
	good := json.RawMessage(`{"summary":"s","cause":"c","confidence":"low","evidence":[{"detail":"x"}]}`)
	for name, tc := range map[string]struct {
		run        agentstore.IssueRun
		state, why string
	}{
		"starting":  {agentstore.IssueRun{State: agentstore.StateStarting}, api.IssueExplanationRunning, ""},
		"succeeded": {agentstore.IssueRun{State: agentstore.StateSucceeded, Result: good}, api.IssueExplanationSucceeded, ""},
		"unusable":  {agentstore.IssueRun{State: agentstore.StateSucceeded}, api.IssueExplanationFailed, "answer_unusable"},
		"timed out": {agentstore.IssueRun{State: agentstore.StateTimedOut}, api.IssueExplanationFailed, agentstore.StateTimedOut},
		"cancelled": {agentstore.IssueRun{State: agentstore.StateCancelled}, api.IssueExplanationCancelled, ""},
	} {
		store := &explainStore{run: tc.run}
		h := newHandler(&store.fakeStore)
		h.Store = store
		w := httptest.NewRecorder()
		h.GetIssueExplanation(w, httptest.NewRequest(http.MethodGet, "/", nil), state.Account{ID: "acct", Plan: api.PlanPro}, "app", []string{"issue"}, runID)
		var got api.IssueExplanation
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		code := ""
		if got.Failure != nil {
			code = got.Failure.Code
		}
		if got.State != tc.state || code != tc.why || (got.Answer != nil) != (tc.state == api.IssueExplanationSucceeded) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
