package journeys

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	gregaleModelsCapability = "gregale-models"
	// gregaleModelsAppTokens is the caller app's own daily limit. The probe is
	// public and these calls cost real money, so it bounds what anyone who
	// finds its URL can spend.
	gregaleModelsAppTokens = 20_000
)

// gregaleModelsJourney is the state TestGregaleModels' steps share.
type gregaleModelsJourney struct {
	gw    aiGatewayJourney
	appID string
	model map[string]any
	name  string
	// balance is what the account could spend before the first call. Other
	// Gregale model calls on the account during the run would skew the check.
	balance int64
}

// TestGregaleModels is a customer's journey with the AI models Gregale
// supplies (ADR-20261223123851): it reads the price list, connects a probe
// app without a provider key, and calls a real model through the OpenAI
// settings `gregale add ai` wrote. It checks the answer, a stream, that
// no supplier header comes through, and that the usage and the account's
// balance both move by the listed price. Each run spends well under a cent of the
// account's allowance or credit.
//
// It skips while the gregale-models capability is not released to the account
// or no chat model is on sale. The connection is the account's own, so the
// journey leaves it: deleting the app removes the app's use of it. Running
// out of credit is covered by pkg/outbound
// TestSuppliedModelSpendsAllowanceThenCredit: here it would take the
// account's whole balance.
func TestGregaleModels(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	view := object(t, tg.ok(t, time.Minute, "feature", "list").stdout)
	if hidden, _ := field(view, "hidden_capabilities").([]any); slices.Contains(hidden, any(gregaleModelsCapability)) {
		t.Skipf("capability %s is not released to this account", gregaleModelsCapability)
	}
	j := &gregaleModelsJourney{gw: aiGatewayJourney{tg: tg}}
	j.pickModel(t)
	j.gw.caller = tg.app(t, "gregale-models")
	s := newStory(t)
	s.step("credit_available", j.creditAvailable)
	s.step("deploy_caller", j.deployCaller)
	s.step("add_ai_without_a_key", j.addAI)
	s.step("redeploy_caller", j.gw.redeployCaller)
	s.step("model_answers", j.modelAnswers)
	s.check("model_streams", j.modelStreams)
	s.check("unsupported_field_refused", j.unsupportedField)
	s.check("app_limit_holds", j.appLimit)
	s.check("usage_and_balance_match_the_price", j.usageMatchesBalance)
}

// pickModel takes the cheapest chat model on sale.
func (j *gregaleModelsJourney) pickModel(t *testing.T) {
	doc := object(t, j.gw.tg.ok(t, time.Minute, "ai", "model", "list").stdout)
	items, _ := field(doc, "items").([]any)
	for _, item := range items {
		if str(item, "kind") != "chat" {
			continue
		}
		m, _ := item.(map[string]any)
		if j.model == nil || intField(t, m, "output_millicents_per_mtok") < intField(t, j.model, "output_millicents_per_mtok") {
			j.model = m
		}
	}
	if j.model == nil {
		t.Skip("no Gregale chat model is on sale")
	}
	j.name = str(j.model, "name")
}

func (j *gregaleModelsJourney) available(t *testing.T) int64 {
	t.Helper()
	return intField(t, object(t, j.gw.tg.ok(t, time.Minute, "ai", "credit", "get").stdout), "available_millicents")
}

func (j *gregaleModelsJourney) creditAvailable(t *testing.T) {
	// One cent: far more than the journey's few short calls cost.
	if j.balance = j.available(t); j.balance < 1000 {
		t.Fatalf("the account has %d millicents for Gregale models; the journey needs 1,000 (allowance or credit)", j.balance)
	}
}

func (j *gregaleModelsJourney) deployCaller(t *testing.T) {
	receipt := j.gw.tg.deployVersion(t, j.gw.caller, "v1")
	if j.gw.callerBase = strings.TrimRight(str(receipt, "app_url"), "/"); j.gw.callerBase == "" {
		j.gw.callerBase = j.gw.tg.appURL(j.gw.caller)
	}
	j.appID = str(object(t, j.gw.tg.ok(t, time.Minute, "app", "get", j.gw.caller).stdout), "id")
	if j.appID == "" {
		t.Fatal("app get reports no id")
	}
}

func (j *gregaleModelsJourney) addAI(t *testing.T) {
	doc := object(t, j.gw.tg.ok(t, 2*time.Minute, "add", "ai", "--app", j.gw.caller, "--provider", "gregale").stdout)
	j.gw.integration = str(doc, "integration_id")
	if j.gw.integration == "" || str(doc, "env.OPENAI_BASE_URL") == "" {
		t.Fatalf("add ai --provider gregale should connect the app and set OPENAI_BASE_URL: %s", compact(doc))
	}
	j.gw.tg.ok(t, time.Minute, "ai", "app-limit", j.gw.integration, "--app", j.gw.caller,
		"--daily-tokens", strconv.Itoa(gregaleModelsAppTokens))
}

func (j *gregaleModelsJourney) call(variant string, maxTokens int) (map[string]any, string) {
	query := url.Values{"model": {j.name}, "max_tokens": {strconv.Itoa(maxTokens)}}
	if variant != "" {
		query.Set("case", variant)
	}
	return j.gw.tryAICallPath("/ai?" + query.Encode())
}

// hidesSupplier fails when an answer carries a header that is not Gregale's
// or needed to read it: a supplier's own headers name its host and account.
func hidesSupplier(t *testing.T, doc map[string]any) {
	t.Helper()
	names, _ := field(doc, "header_names").([]any)
	if len(names) == 0 {
		t.Fatalf("the probe reported no response headers: %s", compact(doc))
	}
	for _, n := range names {
		name, _ := n.(string)
		for _, prefix := range []string{"openai-", "cf-", "x-ratelimit-", "x-request-id", "server", "via", "set-cookie"} {
			if strings.HasPrefix(name, prefix) {
				t.Errorf("the answer carries the supplier's %s header", name)
			}
		}
	}
}

func (j *gregaleModelsJourney) modelAnswers(t *testing.T) {
	var doc map[string]any
	eventually(t, "a Gregale model answers", 2*time.Minute, 5*time.Second, func() (bool, string) {
		var problem string
		if doc, problem = j.call("", 32); problem != "" {
			return false, problem
		}
		return str(doc, "status") == "200", compact(doc)
	})
	j.gw.usageDate = time.Now().UTC().Format(time.DateOnly)
	if intField(t, doc, "body.usage.completion_tokens") > 32 {
		t.Errorf("the supplier ignored the 32-token limit, so a call's cost is not bounded: %s", compact(doc))
	}
	hidesSupplier(t, doc)
}

func (j *gregaleModelsJourney) modelStreams(t *testing.T) {
	doc, problem := j.call("stream", 32)
	if problem != "" {
		t.Fatal(problem)
	}
	if str(doc, "status") != "200" || !strings.HasPrefix(str(doc, "content_type"), "text/event-stream") || str(doc, "stream_done") != "true" {
		t.Fatalf("a streamed call should answer server-sent events that end in [DONE]: %s", compact(doc))
	}
	hidesSupplier(t, doc)
}

// unsupportedField sends store, which would keep one customer's messages in
// the supplier account every customer shares.
func (j *gregaleModelsJourney) unsupportedField(t *testing.T) {
	doc, problem := j.call("store", 32)
	if problem != "" {
		t.Fatal(problem)
	}
	if str(doc, "status") != strconv.Itoa(http.StatusBadRequest) || !strings.Contains(compact(doc), "store") {
		t.Fatalf("a call with store should be refused by name with 400: %s", compact(doc))
	}
}

// appLimit asks for more output than the app's daily tokens leave.
func (j *gregaleModelsJourney) appLimit(t *testing.T) {
	if intField(t, j.model, "max_output_tokens") <= gregaleModelsAppTokens {
		t.Skipf("%s cannot be asked for more than the app's %d daily tokens", j.name, gregaleModelsAppTokens)
	}
	doc, problem := j.call("", gregaleModelsAppTokens+1)
	if problem != "" {
		t.Fatal(problem)
	}
	// A busy supplier and low credit answer 429 too; the reason tells them apart.
	if str(doc, "status") != strconv.Itoa(http.StatusTooManyRequests) || str(doc, "rejection") != "daily_token_limit_reservation" {
		t.Fatalf("a call past the app's own token limit should be refused with 429 daily_token_limit_reservation: %s", compact(doc))
	}
}

// appUsage is what the caller app's calls to the model used that day; calls
// the supplier failed are not counted as answered.
func (j *gregaleModelsJourney) appUsage(t *testing.T) (answered, cost, priced int64) {
	t.Helper()
	doc := object(t, j.gw.tg.ok(t, time.Minute, "ai", "usage", j.gw.integration, "--date", j.gw.usageDate).stdout)
	items, _ := field(doc, "items").([]any)
	for _, item := range items {
		if str(item, "caller") != j.appID || str(item, "model") != j.name {
			continue
		}
		answered += intField(t, item, "requests") - intField(t, item, "error_requests")
		cost += intField(t, item, "cost_millicents")
		// input_tokens counts cached ones too.
		input, cached := intField(t, item, "input_tokens"), intField(t, item, "cached_input_tokens")
		priced += (input-cached)*intField(t, j.model, "input_millicents_per_mtok") +
			cached*intField(t, j.model, "cached_input_millicents_per_mtok") +
			intField(t, item, "output_tokens")*intField(t, j.model, "output_millicents_per_mtok")
	}
	return answered, cost, priced
}

// usageMatchesBalance compares what the app's calls cost, by the price list
// and by the recorded usage, with what left the account's balance. The app is
// new, so its day is the whole journey. Whole millicents are charged and the
// remainder carries over the day, so a cheap model needs a few calls to cost
// anything.
func (j *gregaleModelsJourney) usageMatchesBalance(t *testing.T) {
	answered, cost, _ := j.appUsage(t)
	if answered < 2 {
		t.Fatalf("ai usage shows %d answered calls under the public model name, want at least 2", answered)
	}
	for calls := 0; cost == 0 && calls < 20; calls++ {
		if doc, problem := j.call("", 32); problem != "" || str(doc, "status") != "200" {
			t.Fatalf("%s %s", problem, compact(doc))
		}
		_, cost, _ = j.appUsage(t)
	}
	if cost == 0 {
		t.Fatal("22 answered calls cost nothing")
	}
	eventually(t, "usage, the price list and the balance agree", time.Minute, 3*time.Second, func() (bool, string) {
		_, cost, priced := j.appUsage(t)
		spent, listed := j.balance-j.available(t), priced/1_000_000
		return cost == listed && cost == spent, "usage says " + strconv.FormatInt(cost, 10) + " millicents, the price list " +
			strconv.FormatInt(listed, 10) + ", and the balance fell by " + strconv.FormatInt(spent, 10)
	})
}
