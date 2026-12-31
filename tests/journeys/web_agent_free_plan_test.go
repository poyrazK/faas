package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// webAgentFreeCallsPerDay is Free's agent allowance
// (ADR-20261223163000 slice 3, docs/ai-gateway.md "Plans").
const webAgentFreeCallsPerDay = 1000

// webAgentFreeJourney is the state TestWebAgentFreePlan's steps share.
type webAgentFreeJourney struct {
	agent *webAgentJourney
	tg    *target
	key   string // calls the API routes the CLI has no command for
	// usage is the account's day as last read.
	usage webAgentUsage
}

// webAgentUsage is one answer of an integration's usage endpoint.
type webAgentUsage struct {
	count, limit int64
	date         string
}

// TestWebAgentFreePlan is a new Free customer putting an agent on their site
// (ADR-20261223163000 slice 3): `gregale agent create` with their own
// Anthropic key, a call that reaches Claude and is counted, the limit that
// stops the agent, and what Free refuses. The account's 1,000 calls are never
// used up: the journey sets a lower limit of its own, and checks that a new
// integration does not start a new day. The key is a stand-in, so Claude
// refuses it and nothing is billed.
//
// It runs only on a Free account (the free-plan-journeys workflow's fixture)
// and skips while the allowance (ai_gateway_free_agents) is off for it. With
// GREGALE_E2E_ANTHROPIC_KEY_FILE a real model answers once.
func TestWebAgentFreePlan(t *testing.T) {
	tg := needs(t, tierFull, true)
	if plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan"); plan != "free" {
		t.Skipf("the account is on %s; this journey needs a Free account", plan)
	}
	if res := tg.run(t, time.Minute, "ai", "catalog", "anthropic"); res.problemCode() == "plan_feature_gated" {
		t.Skip("agents on Free are off for this account on this target (ai_gateway_free_agents)")
	} else if res.exit != 0 {
		t.Fatalf("ai catalog: %s", tg.redact(res.problem()))
	}
	t.Parallel()
	j := &webAgentFreeJourney{tg: tg, key: tg.token, agent: &webAgentJourney{tg: tg, dir: filepath.Join(t.TempDir(), "agent")}}
	if j.key == "" { // a run on the CLI's saved login has no key to send
		j.key = tg.scopedKey(t, "agent-free", "apps:read", "deploy:write")
	}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.agent.slug = tg.app(t, "agent-free")
	t.Cleanup(func() {
		if j.agent.integration != "" {
			tg.run(t, time.Minute, "ai", "integrations", "rm", j.agent.integration, "--yes")
		}
	})
	j.removeLeftover(t)
	s := newStory(t)
	s.step("create", j.create)
	s.step("shows_the_plan_limit", j.planLimit)
	s.step("a_call_reaches_claude_and_counts", j.callCounts)
	s.check("own_lower_limit_stops_the_agent", j.lowerLimit)
	s.check("real_model_answers", j.realAnswer)
	s.check("one_integration_only", j.oneIntegration)
	s.check("rest_of_the_gateway_refused", j.paidRefused)
	s.check("new_integration_keeps_the_day", j.sameDay)
}

// removeLeftover deletes the integration of a run that was killed: Free holds
// one, so it would block every later run. Free also holds one app, whose slot
// this run has, so no other run is using it.
func (j *webAgentFreeJourney) removeLeftover(t *testing.T) {
	items, _ := field(object(t, j.tg.ok(t, time.Minute, "ai", "integrations", "list").stdout), "items").([]any)
	for _, item := range items {
		name := strings.TrimPrefix(str(item, "name"), "agent-")
		if run, ok := slugRun(name); ok && run != j.tg.runID {
			j.tg.ok(t, time.Minute, "ai", "integrations", "rm", str(item, "id"), "--yes")
			t.Logf("removed the integration %s left by an earlier run", str(item, "name"))
		}
	}
}

// create names no caps, as a new customer would: the defaults must hold.
func (j *webAgentFreeJourney) create(t *testing.T) {
	key := "sk-ant-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	doc := object(t, j.tg.runWithEnvOK(t, []string{"E2E_ANTHROPIC_KEY=" + key}, 12*time.Minute,
		"agent", "create", j.agent.slug, "--path", j.agent.dir, "--key-env", "E2E_ANTHROPIC_KEY").stdout)
	j.agent.integration, j.agent.base = str(doc, "integration_id"), strings.TrimRight(str(doc, "url"), "/")
	if j.agent.integration == "" || j.agent.base == "" {
		t.Fatalf("agent create should report its URL and integration: %s", compact(doc))
	}
	if num(doc, "daily_cost_limit_millicents") <= 0 || num(doc, "visitor_daily_token_limit") <= 0 {
		t.Fatalf("a new agent spends the customer's own money, so it needs both caps: %s", compact(doc))
	}
}

func (j *webAgentFreeJourney) readUsage(t *testing.T, integration string) webAgentUsage {
	t.Helper()
	res := j.tg.apiCall(http.MethodGet, "/v1/outbound/integrations/"+integration+"/usage", nil, j.key)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("read the integration's usage: %s", j.tg.redact(res.String()))
	}
	doc := object(t, res.body)
	if field(doc, "daily_request_limit") == nil {
		t.Fatalf("usage on Free should name a limit: %s", compact(doc))
	}
	return webAgentUsage{count: intField(t, doc, "daily_request_count"), limit: intField(t, doc, "daily_request_limit"), date: str(doc, "usage_date")}
}

func (j *webAgentFreeJourney) planLimit(t *testing.T) {
	// The count may not be 0: earlier runs today used the same account.
	if j.usage = j.readUsage(t, j.agent.integration); j.usage.limit != webAgentFreeCallsPerDay {
		t.Fatalf("usage limit = %d, want the plan's %d calls a day", j.usage.limit, webAgentFreeCallsPerDay)
	}
}

// ask sends the agent one message and returns the code of its plain error.
func (j *webAgentFreeJourney) ask(t *testing.T) string {
	t.Helper()
	r, events := j.agent.chat(t, j.agent.base, map[string]any{"message": "Hello"})
	if r.status != http.StatusOK || len(events) != 1 || events[0].name != "error" {
		t.Fatalf("the agent should answer with one plain error: %s", r)
	}
	return str(events[0].data, "code")
}

// callCounts — a call counts only when it was sent to Claude, so the count
// going up is also the proof that Free's calls pass the gateway.
func (j *webAgentFreeJourney) callCounts(t *testing.T) {
	before := j.usage
	if code := j.ask(t); code != "unavailable" {
		t.Fatalf("a key Claude refuses should end in code unavailable, got %s", code)
	}
	j.usage = j.readUsage(t, j.agent.integration)
	if j.usage.date != before.date { // midnight UTC passed: a new day
		before.count = 0
	}
	if j.usage.count != before.count+1 || j.usage.limit != webAgentFreeCallsPerDay {
		t.Fatalf("one message should be one of the day's calls: %+v, then %+v", before, j.usage)
	}
	eventually(t, "ai usage shows the call", time.Minute, 5*time.Second, func() (bool, string) {
		doc := object(t, j.tg.ok(t, time.Minute, "ai", "usage", j.agent.integration, "--date", j.usage.date).stdout)
		var requests, failed int64
		items, _ := field(doc, "items").([]any)
		for _, item := range items {
			requests += intField(t, item, "requests")
			failed += intField(t, item, "error_requests")
		}
		return requests == 1 && failed == 1, compact(doc)
	})
}

// setLimit sets the developer's own daily limit; nil removes it.
func (j *webAgentFreeJourney) setLimit(t *testing.T, limit any) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+j.agent.integration+"/budget", map[string]any{"daily_request_limit": limit}, j.key)
	if res.err != nil || res.status >= http.StatusMultipleChoices {
		t.Fatalf("set the daily limit to %v: %s", limit, j.tg.redact(res.String()))
	}
}

// lowerLimit leaves room for one more call. The next one is refused, the
// visitor is told so, and refused calls do not count.
func (j *webAgentFreeJourney) lowerLimit(t *testing.T) {
	j.setLimit(t, 2)
	defer j.setLimit(t, nil)
	start := j.readUsage(t, j.agent.integration)
	if start.date != j.usage.date {
		t.Skip("midnight UTC passed during the run, so the day's calls started again")
	}
	if start.count != 1 || start.limit != 2 {
		t.Fatalf("usage should show the customer's own limit once it is closer: %+v", start)
	}
	if code := j.ask(t); code != "unavailable" {
		t.Fatalf("the second call is within the limit, got code %s", code)
	}
	if code := j.ask(t); code != "limit_reached" {
		t.Fatalf("the third call is over the limit of 2 and should say so, got code %s", code)
	}
	if end := j.readUsage(t, j.agent.integration); end.date == start.date && (end.count != 2 || end.limit != 2) {
		t.Fatalf("a refused call should not count: %+v", end)
	}
}

// realAnswer stores a real key and gets one answer, which Anthropic bills.
func (j *webAgentFreeJourney) realAnswer(t *testing.T) {
	path := os.Getenv("GREGALE_E2E_ANTHROPIC_KEY_FILE")
	if path == "" {
		t.Skip("set GREGALE_E2E_ANTHROPIC_KEY_FILE to a file holding an Anthropic API key")
	}
	raw, err := os.ReadFile(path)
	key := strings.TrimSpace(string(raw))
	if err != nil || key == "" {
		t.Fatalf("GREGALE_E2E_ANTHROPIC_KEY_FILE should name a readable file holding the key: %v", err)
	}
	j.tg.addSensitive(key)
	res := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+j.agent.integration+"/credential", map[string]any{"authorization": "Bearer " + key}, j.key)
	if res.err != nil || res.status >= http.StatusMultipleChoices {
		t.Fatalf("store the real key: %s", j.tg.redact(res.String()))
	}
	eventually(t, "the agent answers", 2*time.Minute, 10*time.Second, func() (bool, string) {
		r, events := j.agent.chat(t, j.agent.base, map[string]any{"message": "Say hello in one word."})
		return len(events) > 1 && events[len(events)-1].name == "done", j.tg.redact(r.String())
	})
}

func (j *webAgentFreeJourney) createIntegration(name, origin, provider string) httpResult {
	return j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name": name, "origin": origin, "ai_provider": provider,
		"allowed_methods": []string{"POST"}, "allowed_path_prefixes": []string{"/v1/messages"},
	}, j.key)
}

// refusedCall fails the test unless the API refused with the status and code. An
// integration made anyway is deleted, so it does not take the plan's slot.
func (j *webAgentFreeJourney) refusedCall(t *testing.T, what string, res httpResult, status int, code string) {
	t.Helper()
	if res.err == nil && res.status == http.StatusCreated {
		if id := str(object(t, res.body), "id"); id != "" {
			j.tg.run(t, time.Minute, "ai", "integrations", "rm", id, "--yes")
		}
	}
	if res.err != nil || res.status != status || problemCode(res.body) != code {
		t.Errorf("%s on Free: want %d %s, got %s", what, status, code, j.tg.redact(res.String()))
	}
}

func (j *webAgentFreeJourney) oneIntegration(t *testing.T) {
	second := j.agent.slug + "-second"
	j.refusedCall(t, "a second AI integration", j.createIntegration(second, "https://api.anthropic.com", "anthropic"),
		http.StatusTooManyRequests, "outbound_integration_limit")
	j.refusedCall(t, "another provider", j.createIntegration(second, "https://api.openai.com", "openai"),
		http.StatusPaymentRequired, "plan_feature_gated")
}

func (j *webAgentFreeJourney) paidRefused(t *testing.T) {
	for what, path := range map[string]string{
		"AI routes":       "/v1/outbound/ai-routes",
		"managed prompts": "/v1/outbound/ai-prompts",
	} {
		j.refusedCall(t, what, j.tg.apiCall(http.MethodGet, path, nil, j.key), http.StatusPaymentRequired, "plan_feature_gated")
	}
}

// sameDay deletes the integration and makes a new one: the day's calls belong
// to the account.
func (j *webAgentFreeJourney) sameDay(t *testing.T) {
	before := j.readUsage(t, j.agent.integration)
	j.tg.ok(t, time.Minute, "ai", "integrations", "rm", j.agent.integration, "--yes")
	j.agent.integration = ""
	res := j.createIntegration(j.agent.slug, "https://api.anthropic.com", "anthropic")
	if res.err != nil || res.status != http.StatusCreated {
		t.Fatalf("create an integration after deleting the first: %s", j.tg.redact(res.String()))
	}
	j.agent.integration = str(object(t, res.body), "id")
	after := j.readUsage(t, j.agent.integration)
	if after.date == before.date && (after.count != before.count || after.limit != webAgentFreeCallsPerDay) {
		t.Fatalf("a new integration should keep the account's day: %+v before, %+v after", before, after)
	}
}
