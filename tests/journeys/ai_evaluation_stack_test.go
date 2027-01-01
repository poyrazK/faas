package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// aiProbeModel is the model the shared probe's OpenAI stand-in answers as.
const aiProbeModel = "gpt-e2e-probe"

// aiWorseModel's answers lose every comparison against aiProbeModel's, and
// aiDownModel fails every call.
const (
	aiWorseModel = "gpt-e2e-worse"
	aiDownModel  = "gpt-e2e-down"
)

// aiGeminiModel is the real model TestAIEvaluationRealProvider calls.
const aiGeminiModel = "gemini-3.5-flash-lite"

// aiStack is what the AI evaluation journeys build on: AI integrations whose
// provider is a probe app (an OpenAI-compatible stand-in): the journey's own
// app when it has one, the run's shared probe otherwise. They are priced
// so calls settle a cost, optionally bound to one app of the journey's own,
// with routes over them. It needs no real model or provider key.
type aiStack struct {
	tg           *target
	key          string // an API key for the calls the CLI does not expose
	provider     string // the stand-in's base URL, every integration's origin
	gemini       string // a Gemini API key: integrations are the real provider's
	app          string // "" for an account-level journey
	appID        string
	deployment   string // the app's live production deployment
	host         string // https://ai.<platform domain>
	integrations []string
	routes       []string
	tokenID      string
}

// newAIStackWithApp makes a stack with an app of the journey's own. Once
// deployed the app is also the provider, so the journey needs one app slot.
func newAIStackWithApp(t *testing.T, tg *target, key, app string) *aiStack {
	t.Helper()
	return &aiStack{tg: tg, key: tg.scopedKey(t, key), app: tg.app(t, app)}
}

// name is the run's name for a resource of the stack: under its app's name
// when it has one, since journeys that run at once share the account.
func (a *aiStack) name(resource string) string {
	if a.app != "" {
		return a.app + "-" + resource
	}
	return a.tg.slug(resource)
}

// cleanup removes what the stack made, newest first.
func (a *aiStack) cleanup(t *testing.T) {
	if a.tokenID != "" {
		a.tg.run(t, time.Minute, "ai", "tokens", "revoke", "--app", a.app, a.tokenID)
	}
	for _, id := range a.routes {
		a.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-routes/"+id, nil, a.key)
	}
	for _, id := range a.integrations {
		a.tg.apiCall(http.MethodDelete, "/v1/outbound/integrations/"+id, nil, a.key)
	}
}

// deployApp deploys the stack's app, records its ID and live deployment and
// makes it the stack's provider.
func (a *aiStack) deployApp(t *testing.T) {
	t.Helper()
	receipt := a.tg.deployVersion(t, a.app, "v1")
	a.appID, a.deployment = str(receipt, "app_id"), str(receipt, "id")
	if a.appID == "" || a.deployment == "" {
		t.Fatalf("the deploy receipt for %s carries no app_id or deployment id: %s", a.app, compact(receipt))
	}
	a.provider = strings.TrimRight(str(receipt, "app_url"), "/")
	if a.provider == "" {
		a.provider = a.tg.appURL(a.app)
	}
}

// model is the model the stack's routes use.
func (a *aiStack) model() string {
	if a.gemini != "" {
		return aiGeminiModel
	}
	return aiProbeModel
}

// integration makes one integration and, when the stack has an app, binds it
// to the app. It is an OpenAI integration on the stand-in with a throwaway
// key the stand-in accepts, its models priced at USD 10 in and 20 out per
// million tokens; or, with a Gemini key, one on the real provider, priced at
// USD 0.30 and 2.50.
func (a *aiStack) integration(t *testing.T, name string) string {
	t.Helper()
	if a.gemini != "" {
		return a.integrationOn(t, name, "gemini", "https://generativelanguage.googleapis.com", "/v1beta/models", a.gemini,
			"model="+aiGeminiModel+",input=0.30,output=2.50")
	}
	if a.provider == "" {
		_, a.provider = a.tg.sharedProbe(t)
	}
	key := "sk-e2e-" + randomHex(t, 24)
	a.tg.addSensitive(key)
	var prices []string
	for _, model := range []string{aiProbeModel, aiWorseModel, aiDownModel} {
		prices = append(prices, "model="+model+",input=10,output=20")
	}
	return a.integrationOn(t, name, "openai", a.provider, "/v1/chat/completions", key, prices...)
}

func (a *aiStack) integrationOn(t *testing.T, name, provider, origin, path, key string, prices ...string) string {
	t.Helper()
	r := a.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name":                  a.name(name),
		"origin":                origin,
		"allowed_methods":       []string{"POST"},
		"allowed_path_prefixes": []string{path},
	}, a.key)
	if r.status != http.StatusCreated {
		t.Fatalf("POST /v1/outbound/integrations: %s", r)
	}
	id := str(jsonBody(t, r), "id")
	if id == "" {
		t.Fatalf("POST /v1/outbound/integrations returned no id: %s", r)
	}
	// Recorded before the calls that can still fail, so cleanup removes it.
	a.integrations = append(a.integrations, id)
	if r := a.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/ai",
		map[string]any{"ai_provider": provider}, a.key); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("PUT ai policy: %s", r)
	}
	if r := a.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/credential",
		map[string]any{"authorization": "Bearer " + key}, a.key); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("PUT credential: %s", r)
	}
	a.price(t, id, prices...)
	if a.app != "" {
		if r := a.tg.apiCall(http.MethodPut, "/v1/apps/"+a.app+"/outbound-bindings/"+id, nil, a.key); r.status != http.StatusOK && r.status != http.StatusCreated {
			t.Fatalf("bind integration to %s: %s", a.app, r)
		}
	}
	return id
}

// price replaces an integration's price list.
func (a *aiStack) price(t *testing.T, integration string, prices ...string) {
	t.Helper()
	args := []string{"ai", "prices", "set", integration}
	for _, price := range prices {
		args = append(args, "--price", price)
	}
	a.tg.ok(t, time.Minute, args...)
}

// route makes an ordered OpenAI-format route over the integrations in
// order, each pinned to the stack's usual model.
func (a *aiStack) route(t *testing.T, name string, integrations ...string) string {
	t.Helper()
	targets := make([]string, len(integrations))
	for i, id := range integrations {
		targets[i] = id + ":" + a.model()
	}
	return a.routeTo(t, name, targets...)
}

// routeTo is route over "<integration>:<model>" targets.
func (a *aiStack) routeTo(t *testing.T, name string, targets ...string) string {
	t.Helper()
	args := []string{"ai", "routes", "create", "--name", a.name(name), "--format", "openai"}
	for _, target := range targets {
		args = append(args, "--target", target)
	}
	doc := object(t, a.tg.ok(t, time.Minute, args...).stdout)
	id := str(doc, "id")
	if id == "" {
		t.Fatalf("ai routes create printed no route id: %s", compact(doc))
	}
	a.routes = append(a.routes, id)
	return id
}

// publicHost derives the AI gateway's public host from the API origin
// (api.<platform domain> → ai.<platform domain>).
func (a *aiStack) publicHost(t *testing.T) {
	t.Helper()
	const apiPrefix = "https://api."
	if !strings.HasPrefix(a.tg.api, apiPrefix) {
		t.Fatalf("cannot derive the AI gateway host from API origin %q (want https://api.<domain>)", a.tg.api)
	}
	a.host = "https://ai." + strings.TrimSuffix(strings.TrimPrefix(a.tg.api, apiPrefix), "/")
}

// accessToken creates an AI access token that acts as the stack's app, so
// the test process can call the gateway's public host as the app would.
func (a *aiStack) accessToken(t *testing.T) string {
	t.Helper()
	doc := object(t, a.tg.ok(t, time.Minute, "ai", "tokens", "create", "--app", a.app,
		"--name", a.name("tok"), "--expires-in-hours", "1").stdout)
	token := str(doc, "token")
	a.tokenID = str(doc, "access_token.id")
	if token == "" || a.tokenID == "" {
		t.Fatalf("ai tokens create should print the token once with its ID: %s", strings.ReplaceAll(compact(doc), token, "<token>"))
	}
	a.tg.addSensitive(token)
	return token
}

// chat sends a fixed chat completion for the stand-in's model to path on
// the public host with a bearer credential and extra headers.
func (a *aiStack) chat(path, bearer string, header map[string]string) httpResult {
	return a.chatModel(path, bearer, aiProbeModel, header)
}

// chatModel is chat for a named model.
func (a *aiStack) chatModel(path, bearer, model string, header map[string]string) httpResult {
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": 100,
	})
	h := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + bearer}
	for k, v := range header {
		h[k] = v
	}
	return send(http.MethodPost, a.host+path, h, body)
}
