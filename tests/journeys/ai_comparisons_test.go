package journeys

import (
	"net/http"
	"testing"
	"time"
)

// aiComparisonsJourney is the state TestAIModelComparisons' steps share.
type aiComparisonsJourney struct {
	tg           *target
	key          string
	provider     string // the shared probe's base URL, both integrations' origin
	baseline     string
	candidate    string
	integrations []string // every integration made, for cleanup
	route        string
	quote        string
	comparison   string
	canaryActive bool
}

// aiComparisonFixtures are the text cases the comparison runs: each one is
// a baseline, a candidate and a judge call against the stand-in.
var aiComparisonFixtures = []string{"Say hello to a new customer.", "Thank a customer for their order."}

// TestAIModelComparisons is a customer's model comparison journey (ADR
// 20261217151500, dark behind ai_gateway_model_comparisons): two AI
// integrations on the run's shared probe (an OpenAI-compatible stand-in) are
// priced and put on one route; the customer previews a comparison of the
// route's second target against its first on two text fixtures, approves
// the quote, waits for the worker's verdict, starts a 5% canary from the
// passing comparison and stops it. The stand-in answers the judge with a
// tie, so the comparison passes without a real model or provider key.
// Like TestAIManagedPrompts, it does not skip while comparisons are off for
// the account: `comparisons_enabled` fails and the steps after it report
// blocked.
func TestAIModelComparisons(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiComparisonsJourney{tg: tg}
	j.key = tg.scopedKey(t, "compare")
	t.Cleanup(j.cleanup)
	s := newStory(t)
	s.step("comparisons_enabled", j.enabled)
	s.step("create_integrations", j.createIntegrations)
	s.step("price_targets", j.price)
	s.step("create_route", j.createRoute)
	s.step("preview_quote", j.preview)
	s.check("changed_quote_refused", j.changedQuote)
	s.step("approve_comparison", j.approve)
	s.step("comparison_passes", j.waitForVerdict)
	s.step("canary_from_comparison", j.startCanary)
	s.check("comparison_used_once", j.comparisonUsedOnce)
	s.step("stop_canary", j.stopCanary)
}

func (j *aiComparisonsJourney) cleanup() {
	if j.canaryActive {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key)
	}
	if j.route != "" {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+j.route, nil, j.key)
	}
	for _, id := range j.integrations {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/integrations/"+id, nil, j.key)
	}
}

// enabled reads the route list's comparison_enabled, which apid sets only
// when the flag allows the account and the key may read AI content.
func (j *aiComparisonsJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway")
	r := j.tg.apiCall(http.MethodGet, "/v1/outbound/ai-routes", nil, j.key)
	if r.status != http.StatusOK {
		t.Fatalf("GET /v1/outbound/ai-routes: %s", r)
	}
	if str(jsonBody(t, r), "comparison_enabled") != "true" {
		t.Fatalf("model comparisons are off for this account (ai_gateway_model_comparisons): %s", r)
	}
}

// createIntegrations makes the route's two targets: OpenAI integrations on
// the stand-in, each with a throwaway key the stand-in accepts.
func (j *aiComparisonsJourney) createIntegrations(t *testing.T) {
	_, j.provider = j.tg.sharedProbe(t)
	j.baseline = j.createIntegration(t, "cmp-base")
	j.candidate = j.createIntegration(t, "cmp-next")
}

func (j *aiComparisonsJourney) createIntegration(t *testing.T, name string) string {
	t.Helper()
	r := j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name":                  j.tg.slug(name),
		"origin":                j.provider,
		"allowed_methods":       []string{"POST"},
		"allowed_path_prefixes": []string{"/v1/chat/completions"},
	}, j.key)
	if r.status != http.StatusCreated {
		t.Fatalf("POST /v1/outbound/integrations: %s", r)
	}
	id := str(jsonBody(t, r), "id")
	if id == "" {
		t.Fatalf("POST /v1/outbound/integrations returned no id: %s", r)
	}
	// Recorded before the calls that can still fail, so cleanup removes it.
	j.integrations = append(j.integrations, id)
	if r := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/ai",
		map[string]any{"ai_provider": "openai"}, j.key); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("PUT ai policy: %s", r)
	}
	key := "sk-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	if r := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/credential",
		map[string]any{"authorization": "Bearer " + key}, j.key); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("PUT credential: %s", r)
	}
	return id
}

// price sets the stand-in's model at USD 10 in and 20 out per million
// tokens on both integrations: a comparison may only run on priced models.
func (j *aiComparisonsJourney) price(t *testing.T) {
	for _, id := range []string{j.baseline, j.candidate} {
		j.tg.ok(t, time.Minute, "ai", "prices", "set", id, "--price", "model=gpt-e2e-probe,input=10,output=20")
	}
}

func (j *aiComparisonsJourney) createRoute(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "ai", "routes", "create", "--name", j.tg.slug("cmp"), "--format", "openai",
		"--target", j.baseline+":gpt-e2e-probe", "--target", j.candidate+":gpt-e2e-probe").stdout)
	j.route = str(doc, "id")
	if j.route == "" {
		t.Fatalf("ai routes create printed no route id: %s", compact(doc))
	}
}

// comparisonRequest compares the route's second target against its first,
// judged on the first integration, within a USD 0.50 test budget.
func (j *aiComparisonsJourney) comparisonRequest(quote string) map[string]any {
	return map[string]any{
		"target": 2, "judge_integration_id": j.baseline, "judge_model": "gpt-e2e-probe",
		"fixtures": aiComparisonFixtures, "budget_millicents": 50_000, "max_loss_rate": 20, "quote": quote,
	}
}

func (j *aiComparisonsJourney) compare(body map[string]any) httpResult {
	return j.tg.apiCall(http.MethodPost, "/v1/outbound/ai-routes/"+j.route+"/comparisons", body, j.key)
}

// preview asks for an estimate without a quote: nothing runs or is charged.
func (j *aiComparisonsJourney) preview(t *testing.T) {
	r := j.compare(j.comparisonRequest(""))
	if r.status != http.StatusOK {
		t.Fatalf("comparison preview: %s", r)
	}
	doc := jsonBody(t, r)
	j.quote = str(doc, "quote")
	if j.quote == "" || str(doc, "id") != "" || str(doc, "candidate.estimate_millicents") == "0" {
		t.Fatalf("a preview should quote an estimate and queue nothing: %s", compact(doc))
	}
}

// changedQuote approves the quote for a different request: the approval
// covers exactly what was estimated.
func (j *aiComparisonsJourney) changedQuote(t *testing.T) {
	body := j.comparisonRequest(j.quote)
	body["max_loss_rate"] = 30
	if r := j.compare(body); r.status != http.StatusConflict {
		t.Fatalf("a quote for another request should be refused with 409: %s", r)
	}
}

func (j *aiComparisonsJourney) approve(t *testing.T) {
	r := j.compare(j.comparisonRequest(j.quote))
	if r.status != http.StatusAccepted {
		t.Fatalf("approved comparison: %s", r)
	}
	doc := jsonBody(t, r)
	j.comparison = str(doc, "id")
	if j.comparison == "" || str(doc, "state") != "pending" {
		t.Fatalf("an approved quote should queue a pending run: %s", compact(doc))
	}
}

// waitForVerdict polls until the worker finishes: both fixtures scored,
// no losses, a pass, and the spend within the test budget.
func (j *aiComparisonsJourney) waitForVerdict(t *testing.T) {
	var doc map[string]any
	eventually(t, "comparison finished", 5*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, "/v1/outbound/ai-routes/"+j.route+"/comparisons/"+j.comparison, nil, j.key)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc = jsonBody(t, r)
		state := str(doc, "state")
		return state == "done" || state == "failed", compact(doc)
	})
	if str(doc, "verdict") != "pass" || str(doc, "scored") != "2" || str(doc, "losses") != "0" {
		t.Fatalf("two tied cases should pass: %s", compact(doc))
	}
	if spent := str(doc, "spent_millicents"); spent == "0" || spent == "" {
		t.Fatalf("the run should report what it spent: %s", compact(doc))
	}
}

// startCanary sends 5% of the route to the compared target on the strength
// of the passing comparison.
func (j *aiComparisonsJourney) startCanary(t *testing.T) {
	r := j.tg.apiCall(http.MethodPut, "/v1/outbound/ai-routes/"+j.route+"/canary",
		map[string]any{"comparison_id": j.comparison, "target": 2, "percent": 5}, j.key)
	if r.status != http.StatusOK {
		t.Fatalf("canary from comparison: %s", r)
	}
	j.canaryActive = true
	r = j.tg.apiCall(http.MethodGet, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key)
	if r.status != http.StatusOK || str(jsonBody(t, r), "canary.state") != "active" {
		t.Fatalf("the canary should be active: %s", r)
	}
}

// comparisonUsedOnce restarts the canary with the same comparison while it
// runs: a comparison never replaces an active canary.
func (j *aiComparisonsJourney) comparisonUsedOnce(t *testing.T) {
	r := j.tg.apiCall(http.MethodPut, "/v1/outbound/ai-routes/"+j.route+"/canary",
		map[string]any{"comparison_id": j.comparison, "target": 2, "percent": 5}, j.key)
	if r.status != http.StatusConflict {
		t.Fatalf("a second canary from the same comparison should be refused with 409: %s", r)
	}
}

func (j *aiComparisonsJourney) stopCanary(t *testing.T) {
	if r := j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("stop canary: %s", r)
	}
	j.canaryActive = false
	r := j.tg.apiCall(http.MethodGet, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key)
	if r.status == http.StatusOK && str(jsonBody(t, r), "canary.state") == "active" {
		t.Fatalf("the canary should no longer be active: %s", r)
	}
}
