package journeys

import (
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"
)

// flagsAICallCost is one probe call's cost at the price variantAISpend sets:
// USD 10 in and 20 out per million tokens, 12 in and 30 out, 72 millicents.
const flagsAICallCost = 72

// flagsAICalls is how many AI calls each customer of a variant makes: the new
// variant's customers make twice control's, so its mean AI cost per exposed
// customer is exactly double, whatever the split.
var flagsAICalls = map[string]int{"legacy": 1, "new": 2}

// variantAISpend is the experiment spend check (ADR-20261215190241): the
// project's app gets an AI integration (`gregale add ai`, the run's shared
// probe as an OpenAI-compatible provider, the model priced), every exposed
// customer calls the gateway through the app naming itself as the customer,
// new-variant customers twice as often as control's, and the experiment's
// results report each variant's AI calls, tokens and cost per exposed
// customer, control first, with the new variant's mean at +100% against
// control. It runs while the experiment does: only a running experiment's
// spend is folded. It skips when the AI gateway is off for the account or
// the API predates experiment spend.
func (j *flagsJourney) variantAISpend(t *testing.T) {
	tg := j.tg
	featureEnabled(t, tg, "ai-gateway")
	if _, ok := object(t, tg.ok(t, time.Minute, "--json", "flag", "experiment", "result", "get", "checkout-exp", "--project", j.project).stdout)["spend"]; !ok {
		t.Skip("experiment results have no spend: the API predates ADR-20261215190241")
	}
	// The app is its own provider stand-in: the shared probe would hold a
	// second app slot for the rest of the run, and with two free slots the
	// export step's bucket app would then wait for this journey forever.
	provider := j.base
	key := "sk-e2e-" + randomHex(t, 24)
	tg.addSensitive(key)
	doc := object(t, tg.runWithEnvOK(t, []string{"OPENAI_API_KEY=" + key}, 2*time.Minute,
		"add", "ai", "--app", j.app, "--provider", "openai", "--name", tg.slug("flags-ai"), "--origin", provider).stdout)
	integration := str(doc, "integration_id")
	if integration == "" {
		t.Fatalf("add ai printed no integration: %s", compact(doc))
	}
	t.Cleanup(func() { tg.run(t, time.Minute, "ai", "integrations", "rm", integration, "--yes") })
	tg.ok(t, time.Minute, "ai", "prices", "set", integration, "--price", "model=gpt-e2e-probe,input=10,output=20")
	// The app reads the settings add ai set when it starts.
	tg.ok(t, 12*time.Minute, "app", j.app, "restart", "--fresh", "--wait", "--timeout", "10m")

	want := map[string]*flagsArmSpend{}
	first := true
	for _, c := range j.customers {
		arm := want[c.variant]
		if arm == nil {
			arm = &flagsArmSpend{}
			want[c.variant] = arm
		}
		arm.exposed++
		arm.customers++
		for range flagsAICalls[c.variant] {
			j.aiCall(t, c, first)
			first = false
			arm.requests++
		}
	}
	var spend []any
	eventually(t, "results report each variant's AI spend", 20*time.Minute, 30*time.Second, func() (bool, string) {
		res := tg.run(t, time.Minute, "--json", "flag", "experiment", "result", "get", "checkout-exp", "--project", j.project)
		if res.exit != 0 {
			return false, res.problem()
		}
		doc := object(t, res.stdout)
		spend, _ = field(doc, "spend").([]any)
		if len(spend) != len(want) {
			return false, fmt.Sprintf("%d spend rows, want %d: %s", len(spend), len(want), compact(doc))
		}
		for _, row := range spend {
			w := want[str(row, "variant")]
			if w == nil || int64(num(row, "ai.requests")) != w.requests {
				return false, compact(doc)
			}
		}
		return true, ""
	})
	if _, ok := want["legacy"]; ok && str(spend[0], "variant") != "legacy" {
		t.Errorf("spend should list control first: %s", compact(spend))
	}
	for _, row := range spend {
		w := want[str(row, "variant")]
		cost := w.requests * flagsAICallCost
		if int64(num(row, "exposed")) != w.exposed || int64(num(row, "ai.customers_with_ai")) != w.customers ||
			int64(num(row, "ai.cost_millicents")) != cost || int64(num(row, "ai.tokens")) != w.requests*42 {
			t.Errorf("variant %s should count %d exposed customers, all with AI, %d calls of 42 tokens and %d millicents: %s",
				str(row, "variant"), w.exposed, w.requests, cost, compact(row))
		}
	}
	if len(want) == 2 {
		for _, row := range spend {
			if str(row, "variant") != "new" {
				continue
			}
			if change := num(row, "ai.change_vs_control"); math.Abs(change-1) > 1e-9 {
				t.Errorf("the new variant's AI cost per customer should be +100%% against control, got %v: %s", change, compact(row))
			}
		}
	}
}

// flagsArmSpend is what one variant's spend row should count.
type flagsArmSpend struct {
	exposed, customers, requests int64
}

// aiCall makes one AI call as customer c through the app. The first call
// waits out the restart; the rest must go through at once.
func (j *flagsJourney) aiCall(t *testing.T, c *flagsCustomer, first bool) {
	t.Helper()
	try := func() (bool, string) {
		r := j.call(c, "/ai")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc := jsonBody(t, r)
		return str(doc, "configured") == "true" && str(doc, "customer") == c.tenant && str(doc, "status") == "200", compact(doc)
	}
	if first {
		eventually(t, "an AI call through "+j.app+" reaches the provider", 3*time.Minute, 5*time.Second, try)
		return
	}
	if ok, why := try(); !ok {
		t.Fatalf("AI call for customer %s: %s", c.tenant, why)
	}
}
