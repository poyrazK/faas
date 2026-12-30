package journeys

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// aiComparisonsJourney is the state TestAIModelComparisons' steps share.
type aiComparisonsJourney struct {
	tg           *target
	key          string
	stack        *aiStack // the integrations and the route, removed on cleanup
	baseline     string
	candidate    string
	route        string
	quote        string
	comparison   string
	canaryActive bool
	losingRoute  string
	losingRun    string
}

// aiComparisonFixtures are the text cases the comparison runs: each one is
// a baseline, a candidate and a judge call against the stand-in.
var aiComparisonFixtures = []string{"Say hello to a new customer.", "Thank a customer for their order."}

// TestAIModelComparisons is a customer's model comparison journey (ADR
// 20261217151500, dark behind ai_gateway_model_comparisons): two AI
// integrations on the run's shared probe (an OpenAI-compatible stand-in) are
// priced and put on one route; with `gregale ai routes compare` the customer
// previews a comparison of the route's second target against its first on
// two text fixtures, approves the quote and reads the worker's verdict, then
// starts a 5% canary from the passing comparison (`ai routes canary
// --comparison`) and stops it. The stand-in answers the judge with a
// tie, so the comparison passes without a real model or provider key. A
// second route's candidate gives answers the stand-in's judge rejects: its
// comparison fails and cannot start a canary.
// Like TestAIManagedPrompts, it does not skip while comparisons are off for
// the account: `comparisons_enabled` fails and the steps after it report
// blocked.
func TestAIModelComparisons(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiComparisonsJourney{tg: tg}
	j.key = tg.scopedKey(t, "compare")
	j.stack = &aiStack{tg: tg, key: j.key}
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("comparisons_enabled", j.enabled)
	s.step("create_integrations", j.createIntegrations)
	s.step("create_route", j.createRoute)
	s.step("preview_quote", j.preview)
	s.check("changed_quote_refused", j.changedQuote)
	s.step("approve_comparison", j.approve)
	s.step("comparison_passes", j.waitForVerdict)
	s.step("canary_from_comparison", j.startCanary)
	s.check("comparison_used_once", j.comparisonUsedOnce)
	s.step("stop_canary", j.stopCanary)
	s.step("worse_model_fails_comparison", j.losingComparison)
	s.check("failing_comparison_starts_no_canary", j.losingCanaryRefused)
}

func (j *aiComparisonsJourney) cleanup(t *testing.T) {
	if j.canaryActive {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key)
	}
	if j.losingRoute != "" {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+j.losingRoute+"/canary", nil, j.key)
	}
	j.stack.cleanup(t)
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

// createIntegrations makes the route's two targets: priced OpenAI
// integrations on the stand-in.
func (j *aiComparisonsJourney) createIntegrations(t *testing.T) {
	j.baseline = j.stack.integration(t, "cmp-base")
	j.candidate = j.stack.integration(t, "cmp-next")
}

func (j *aiComparisonsJourney) createRoute(t *testing.T) {
	j.route = j.stack.route(t, "cmp", j.baseline, j.candidate)
}

// compareArgs compares the route's second target against its first, judged
// on the first integration, within a USD 0.50 test budget.
func (j *aiComparisonsJourney) compareArgs(route, lossRate string, more ...string) []string {
	args := []string{"ai", "routes", "compare", route, "--position", "2", "--judge", j.baseline + ":" + j.stack.model(),
		"--budget", "0.50", "--max-loss-rate", lossRate}
	for _, text := range aiComparisonFixtures {
		args = append(args, "--fixture", text)
	}
	return append(args, more...)
}

// preview asks for an estimate without approving it: nothing runs or is
// charged.
func (j *aiComparisonsJourney) preview(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, j.compareArgs(j.route, "20")...).stdout)
	j.quote = str(doc, "quote")
	if j.quote == "" || str(doc, "id") != "" || str(doc, "candidate.estimate_millicents") == "0" {
		t.Fatalf("a preview should quote an estimate and queue nothing: %s", compact(doc))
	}
}

// changedQuote approves the quote for a different request: the approval
// covers exactly what was estimated.
func (j *aiComparisonsJourney) changedQuote(t *testing.T) {
	res := j.tg.run(t, time.Minute, j.compareArgs(j.route, "30", "--approve", j.quote, "--no-wait")...)
	if res.exit == 0 || res.problemCode() != "conflict" {
		t.Fatalf("a quote for another request should be refused as a conflict (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
}

func (j *aiComparisonsJourney) approve(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, j.compareArgs(j.route, "20", "--approve", j.quote, "--no-wait")...).stdout)
	j.comparison = str(doc, "id")
	if j.comparison == "" || str(doc, "state") != "pending" {
		t.Fatalf("an approved quote should queue a pending run: %s", compact(doc))
	}
}

// finished reads the run until the worker finishes, and returns the run and
// the exit code of the `show` that saw it. A run that finished without
// passing makes `show` exit 1, so its output is read whatever the exit code.
func (j *aiComparisonsJourney) finished(t *testing.T, route, comparison string) (map[string]any, int) {
	t.Helper()
	var doc map[string]any
	var exit int
	eventually(t, "comparison finished", 5*time.Minute, 5*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "ai", "routes", "compare", route, "show", comparison)
		doc, exit = nil, res.exit
		if json.Unmarshal(res.stdout, &doc) != nil {
			return false, j.tg.redact(res.problem())
		}
		state := str(doc, "state")
		return state == "done" || state == "failed", compact(doc)
	})
	return doc, exit
}

// waitForVerdict expects both fixtures scored, no losses, a pass, and the
// run's spend.
func (j *aiComparisonsJourney) waitForVerdict(t *testing.T) {
	doc, _ := j.finished(t, j.route, j.comparison)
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
	doc := object(t, j.tg.ok(t, time.Minute, "ai", "routes", "canary", j.route, "--position", "2", "--comparison", j.comparison).stdout)
	j.canaryActive = true
	if str(doc, "percent") != "5" {
		t.Fatalf("a canary from a comparison takes 5%% of calls: %s", compact(doc))
	}
	status := object(t, j.tg.ok(t, time.Minute, "ai", "routes", "canary", j.route, "status").stdout)
	if str(status, "canary.state") != "active" {
		t.Fatalf("the canary should be active: %s", compact(status))
	}
}

// comparisonUsedOnce restarts the canary with the same comparison while it
// runs: a comparison never replaces an active canary.
func (j *aiComparisonsJourney) comparisonUsedOnce(t *testing.T) {
	res := j.tg.run(t, time.Minute, "ai", "routes", "canary", j.route, "--position", "2", "--comparison", j.comparison)
	if res.exit == 0 || res.problemCode() != "conflict" {
		t.Fatalf("a second canary from the same comparison should be refused as a conflict (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
}

func (j *aiComparisonsJourney) stopCanary(t *testing.T) {
	j.tg.ok(t, time.Minute, "ai", "routes", "canary", j.route, "stop")
	j.canaryActive = false
	r := j.tg.apiCall(http.MethodGet, "/v1/outbound/ai-routes/"+j.route+"/canary", nil, j.key)
	if r.status == http.StatusOK && str(jsonBody(t, r), "canary.state") == "active" {
		t.Fatalf("the canary should no longer be active: %s", r)
	}
}

// losingComparison compares a candidate whose every answer loses: the run
// finishes with a fail verdict, and `show` exits 1 so a CI job stops there.
func (j *aiComparisonsJourney) losingComparison(t *testing.T) {
	j.losingRoute = j.stack.routeTo(t, "cmp-worse", j.baseline+":"+aiProbeModel, j.candidate+":"+aiWorseModel)
	quote := str(object(t, j.tg.ok(t, time.Minute, j.compareArgs(j.losingRoute, "20")...).stdout), "quote")
	j.losingRun = str(object(t, j.tg.ok(t, time.Minute, j.compareArgs(j.losingRoute, "20", "--approve", quote, "--no-wait")...).stdout), "id")
	if j.losingRun == "" {
		t.Fatal("an approved quote should queue a run with an ID")
	}
	doc, exit := j.finished(t, j.losingRoute, j.losingRun)
	if str(doc, "state") != "done" || str(doc, "verdict") != "fail" || str(doc, "scored") != "2" || str(doc, "losses") != "2" {
		t.Fatalf("two lost cases should fail the comparison: %s", compact(doc))
	}
	if exit != 1 {
		t.Errorf("show of a failed comparison should exit 1, got %d", exit)
	}
}

// losingCanaryRefused starts a canary from the failed comparison.
func (j *aiComparisonsJourney) losingCanaryRefused(t *testing.T) {
	res := j.tg.run(t, time.Minute, "ai", "routes", "canary", j.losingRoute, "--position", "2", "--comparison", j.losingRun)
	refused(t, j.tg, res, "conflict", "a canary from a failed comparison")
}
