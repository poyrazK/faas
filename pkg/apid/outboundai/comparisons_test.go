package outboundai

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type comparisonTestStore struct {
	*state.MemStore // teststorecheck:allow implements the optional state.AIComparisonStore, which a statetest wrapper would hide
	queued          []api.AIComparisonJob
}
type comparisonHost struct {
	testHost
	storage *comparisonTestStore
}

func (h comparisonHost) Store() state.Store { return h.storage }
func (s *comparisonTestStore) ComparisonCaptures(context.Context, string, string, string, string, string, string) ([]state.AIComparisonCapture, error) {
	return nil, nil
}
func (s *comparisonTestStore) QueueComparison(_ context.Context, _, _ string, j api.AIComparisonJob) (string, error) {
	s.queued = append(s.queued, j)
	return uuid.NewString(), nil
}
func (s *comparisonTestStore) GetComparison(context.Context, string, string, string) (api.AIComparison, string, error) {
	return api.AIComparison{}, "", state.ErrNotFound
}

// ADR-20261217151500 requires independent approval of paid calls.
func TestComparisonReleaseGateAndApproval(t *testing.T) {
	svc, store, acct, _ := newTestService(t)
	c := &comparisonTestStore{MemStore: store}
	svc.Host = comparisonHost{testHost{store}, c}
	svc.ContentReadable = func(*http.Request) bool { return true }
	ctx := t.Context()
	first, second := aiIntegration(t, store, acct.ID, api.OutboundAIProviderOpenAI), aiIntegration(t, store, acct.ID, api.OutboundAIProviderOpenAI)
	route, err := store.CreateOutboundAIRoute(ctx, state.OutboundAIRoute{ID: uuid.NewString(), AccountID: acct.ID, Name: "chat",
		Targets: []state.OutboundAIRouteTarget{{IntegrationID: first, Model: "gpt-4o"}, {IntegrationID: second, Model: "gpt-4o-mini"}}})
	if err != nil {
		t.Fatal(err)
	}
	req := api.AIComparisonRequest{Target: 2, JudgeIntegrationID: first, JudgeModel: "gpt-4o", Fixtures: []string{"a simple test"}, Budget: 100000, MaxLossRate: 20}
	send := func(status int) api.AIComparison {
		t.Helper()
		body, _ := json.Marshal(req)
		w := serveRoute(svc.Compare, acct, "POST", route.ID, string(body))
		if w.Code != status {
			t.Fatalf("want %d got %d %s", status, w.Code, w.Body.String())
		}
		var result api.AIComparison
		if status < 300 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	send(404)
	checkCanary := func(status int) {
		w := serveRoute(svc.PutRouteCanary, acct, "PUT", route.ID, `{"target":2,"percent":5,"max_cost_increase_percent":20,"max_flagged_rate_increase":2}`)
		if w.Code != status {
			t.Fatalf("canary %d %s", w.Code, w.Body.String())
		}
	}
	checkCanary(400)
	svc.ComparisonsEnabled = func(a state.Account) bool { return a.ID == acct.ID }
	svc.ContentReadable = func(*http.Request) bool { return false }
	send(404)
	svc.ContentReadable = func(*http.Request) bool { return true }
	checkCanary(200)
	result := send(200)
	if result.Quote == "" || result.Candidate.Estimate <= 0 || len(c.queued) != 0 {
		t.Fatalf("preview %+v", result)
	}
	// ADR-20261223121730: the preview route estimates and never starts a run.
	preview := func(status int) {
		t.Helper()
		body, _ := json.Marshal(req)
		if w := serveRoute(svc.PreviewComparison, acct, "POST", route.ID, string(body)); w.Code != status || len(c.queued) != 0 {
			t.Fatalf("preview: want %d got %d, %d queued: %s", status, w.Code, len(c.queued), w.Body.String())
		}
	}
	preview(200)
	req.Quote = result.Quote
	preview(400)
	req.Budget++
	send(409)
	req.Budget--
	req.Fixtures[0] = "different"
	send(409)
	req.Fixtures[0] = "a simple test"
	req.Quote = ""
	req.Budget = 1
	req.Quote = send(200).Quote
	send(400)
	req.Budget = 100000
	req.Quote = result.Quote
	if run := send(202); run.ID == "" || len(c.queued) != 1 {
		t.Fatalf("run %+v", run)
	}
	svc.ComparisonsEnabled = nil
	send(404)
}
func TestComparisonCaptureSelection(t *testing.T) {
	a := state.AIComparisonCapture{ID: "a", Path: "/v1/messages", Status: 200, Request: []byte(`{"messages":[{"role":"user","content":"hi"}]}`), Response: []byte(`{"content":[{"type":"text","text":"hello"}]}`)}
	b := a
	b.ID = "b"
	job := api.AIComparisonJob{Request: api.AIComparisonRequest{CaptureIDs: []string{"b"}}, Plan: api.AIComparison{Excluded: map[string]int{}}}
	selectComparisonCaptures(&job, []state.AIComparisonCapture{a, b, {Status: 400}, {Status: 200, Truncated: true}, {Status: 200}})
	if len(job.Cases) != 1 || job.Cases[0].ID != "b" || len(job.Plan.Eligible) != 2 || len(job.Plan.Excluded) != 3 {
		t.Fatalf("%+v", job)
	}
}

// ADR-20261223123851: the customer's price list does not price Gregale's own
// models, so estimates refuse them.
func TestComparisonsAndTrialsRefuseGregaleModels(t *testing.T) {
	svc, store, acct, _ := newTestService(t)
	own, supplied := aiIntegration(t, store, acct.ID, api.OutboundAIProviderOpenAI), uuid.NewString()
	store.SeedOutboundIntegrationOffer(state.OutboundIntegrationOffer{ID: supplied, AccountID: acct.ID, Name: "gregale", OwnerKind: "customer",
		CredentialSource: "gregale", Enabled: true, AIProvider: api.OutboundAIProviderOpenAI,
		AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/v1"}})
	providers, fail := svc.comparisonProviders(t.Context(), acct.ID)
	if fail != nil || providers[own] != api.OutboundAIProviderOpenAI || providers[supplied] != "" {
		t.Fatalf("providers = %v", providers)
	}
	for id, want := range map[string]bool{own: false, supplied: true} {
		if got, err := svc.gregaleSupplied(t.Context(), acct.ID, id); err != nil || got != want {
			t.Fatalf("%s supplied = %t %v, want %t", id, got, err, want)
		}
	}
}
