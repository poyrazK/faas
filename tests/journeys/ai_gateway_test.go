package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"
)

// aiGatewayJourney is the state TestAIGateway's steps share.
type aiGatewayJourney struct {
	tg          *target
	provider    string // the shared probe's base URL, the integration origin
	caller      string // the app that calls the gateway
	callerBase  string
	integration string
	keySHA      string // SHA-256 of the Authorization the provider should see
}

// TestAIGateway is a customer's AI gateway journey (ADR 20261027132936,
// ADR-20261128190000): `gregale add ai` points a probe app's OpenAI SDK
// settings at the gateway with the run's shared probe as an OpenAI-compatible
// provider, the account prices the model and sets a USD 0.05 daily cap, and
// the app calls the gateway the way the SDK does. The provider stand-in
// answers 12 prompt and 30 completion tokens and reports the output ceiling
// and the SHA-256 of the Authorization it received, so the journey proves
// the gateway injects the stored key, settles at the price list, writes an
// output ceiling that fits the budget into a call that names none, refuses
// a call whose own ceiling cannot fit, and reports the usage. It needs no
// real provider key.
func TestAIGateway(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiGatewayJourney{tg: tg}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.caller = tg.app(t, "ai-caller")
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("ai_gateway_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-gateway") })
	s.step("deploy_caller", j.deployCaller)
	s.step("add_ai", j.addAI)
	s.step("price_and_cap", j.priceAndCap)
	s.step("redeploy_caller", j.redeployCaller)
	s.check("call_settles_at_price", j.callWithCeiling)
	s.check("output_capped_to_budget", j.callCapped)
	s.check("named_ceiling_over_budget_refused", j.callOverBudget)
	s.check("usage_reported", j.usageReported)
	s.step("remove_integration", j.removeIntegration)
}

func (j *aiGatewayJourney) cleanup(t *testing.T) {
	if j.integration != "" {
		j.tg.run(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes")
	}
}

func (j *aiGatewayJourney) deployCaller(t *testing.T) {
	_, j.provider = j.tg.sharedProbe(t)
	receipt := j.tg.deployVersion(t, j.caller, "v1")
	j.callerBase = strings.TrimRight(str(receipt, "app_url"), "/")
	if j.callerBase == "" {
		j.callerBase = j.tg.appURL(j.caller)
	}
}

func (j *aiGatewayJourney) addAI(t *testing.T) {
	key := "sk-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	sum := sha256.Sum256([]byte("Bearer " + key))
	j.keySHA = hex.EncodeToString(sum[:])
	doc := object(t, j.tg.runWithEnvOK(t, []string{"OPENAI_API_KEY=" + key}, 2*time.Minute,
		"add", "ai", "--app", j.caller, "--provider", "openai", "--name", j.tg.slug("ai"), "--origin", j.provider).stdout)
	j.integration = str(doc, "integration_id")
	if j.integration == "" || str(doc, "key_stored") != "true" || str(doc, "env.OPENAI_BASE_URL") == "" {
		t.Fatalf("add ai should create an integration, store the key and set OPENAI_BASE_URL: %s", compact(doc))
	}
	if strings.Contains(compact(doc), key) {
		t.Fatal("add ai printed the provider key")
	}
}

// priceAndCap prices the probe's model at USD 10 in and 20 out per million
// tokens and caps the day at USD 0.05: one call (12 in, 30 out) costs 72
// millicents, and a call naming no ceiling reserves 32,768 output tokens
// (USD 0.655) for a model the catalog does not know.
func (j *aiGatewayJourney) priceAndCap(t *testing.T) {
	j.tg.ok(t, time.Minute, "ai", "prices", "set", j.integration, "--price", "model=gpt-e2e-probe,input=10,output=20")
	j.tg.ok(t, time.Minute, "ai", "policy", j.integration, "--daily-cost", "0.05")
}

// redeployCaller lets the app read the settings add ai set.
func (j *aiGatewayJourney) redeployCaller(t *testing.T) {
	j.tg.deployVersion(t, j.caller, "v1")
}

// aiCall asks the caller app to call the gateway; maxTokens 0 names none.
func (j *aiGatewayJourney) aiCall(t *testing.T, maxTokens int) map[string]any {
	t.Helper()
	path := j.callerBase + "/ai"
	if maxTokens > 0 {
		path += "?max_tokens=" + strconv.Itoa(maxTokens)
	}
	r := get(path)
	if r.status != 200 {
		t.Fatalf("GET /ai on %s: %s", j.caller, r)
	}
	doc := jsonBody(t, r)
	if str(doc, "configured") != "true" {
		t.Fatalf("the app has no OPENAI_BASE_URL after add ai and a redeploy: %s", compact(doc))
	}
	return doc
}

func (j *aiGatewayJourney) callWithCeiling(t *testing.T) {
	var doc map[string]any
	eventually(t, "a call through the AI gateway reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
		doc = j.aiCall(t, 100)
		return str(doc, "status") == "200", compact(doc)
	})
	if got := str(doc, "body.e2e.output_ceiling"); got != "100" {
		t.Errorf("the provider saw output ceiling %q, want the 100 the app sent", got)
	}
	if got := str(doc, "body.e2e.authorization_sha256"); got != j.keySHA {
		t.Errorf("the provider did not receive the stored key (Authorization SHA-256 %q)", got)
	}
	if got := str(doc, "output_capped"); got != "" && got != "<nil>" {
		t.Errorf("a call that fits its budget was capped at %s", got)
	}
}

func (j *aiGatewayJourney) callCapped(t *testing.T) {
	doc := j.aiCall(t, 0)
	if str(doc, "status") != "200" {
		t.Fatalf("a call naming no max_tokens under a USD 0.05 cap should be answered with a ceiling that fits: %s", compact(doc))
	}
	capped, err := strconv.Atoi(str(doc, "output_capped"))
	// 5,000 millicents at 2 per output token cover about 2,500 tokens.
	if err != nil || capped < 256 || capped > 2_500 {
		t.Fatalf("X-Gregale-AI-Output-Capped = %q, want a ceiling of 256 to 2,500 tokens: %s", str(doc, "output_capped"), compact(doc))
	}
	if got := str(doc, "body.e2e.output_ceiling"); got != strconv.Itoa(capped) {
		t.Errorf("the provider saw output ceiling %q, the header says %d", got, capped)
	}
}

func (j *aiGatewayJourney) callOverBudget(t *testing.T) {
	doc := j.aiCall(t, 30_000)
	if str(doc, "status") != "429" || str(doc, "body.code") != "outbound_ai_reservation_exceeds_budget" {
		t.Fatalf("a call whose own 30,000-token ceiling cannot fit should be refused 429 outbound_ai_reservation_exceeds_budget: %s", compact(doc))
	}
	if got := str(doc, "retry_after"); got != "" && got != "<nil>" {
		t.Errorf("a reservation refusal sent Retry-After %s; the same call cannot fit until the cap resets", got)
	}
}

func (j *aiGatewayJourney) usageReported(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "ai", "usage", j.integration).stdout)
	items, _ := field(doc, "items").([]any)
	var requests, cost float64
	for _, item := range items {
		if str(item, "model") == "gpt-e2e-probe" {
			requests += num(item, "requests")
			cost += num(item, "cost_millicents")
		}
	}
	// Two answered calls at 72 millicents each.
	if requests < 2 || cost != requests*72 || num(doc, "daily_cost_millicents") < cost {
		t.Fatalf("ai usage should count the answered calls at 72 millicents each: %s", compact(doc))
	}
}

func (j *aiGatewayJourney) removeIntegration(t *testing.T) {
	j.tg.ok(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes")
	j.integration = ""
}
