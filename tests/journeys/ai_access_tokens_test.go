package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// aiTokensJourney is the state TestAIAccessTokens' steps share.
type aiTokensJourney struct {
	tg          *target
	provider    string // the shared probe's base URL, the integration origin
	app         string // the app the token acts as
	integration string
	keySHA      string // SHA-256 of the Authorization the provider should see
	tokenID     string
	token       string
	host        string // https://ai.<platform domain>
	usageDate   string
	appID       string // usage names the caller by app ID
}

// TestAIAccessTokens is a customer's AI access-token journey (ADR-1431,
// ADR-20261209135431): an app gets an AI integration whose provider is the
// run's shared probe, the account creates an access token for that app, and
// the test process, outside Gregale, calls the gateway's public host with
// the token as its API key, the way a laptop or CI job would. It proves the
// public host answers, the gateway swaps the token for the stored provider
// key, the call is counted as the app's, a call without a token or with a
// wrong one is refused, and a revoked token stops working. It needs no real
// provider key.
func TestAIAccessTokens(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiTokensJourney{tg: tg}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.app = tg.app(t, "ai-token")
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("ai_access_tokens_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-access-tokens") })
	s.step("public_host", j.publicHost)
	s.step("deploy_app", j.deployApp)
	s.step("add_ai", j.addAI)
	s.step("create_token", j.createToken)
	s.check("call_with_token", j.callWithToken)
	s.check("call_without_token_refused", j.callWithoutToken)
	s.check("usage_counted_as_app", j.usageCounted)
	s.step("revoke_token", j.revokeToken)
	s.check("revoked_token_refused", j.revokedRefused)
	s.step("remove_integration", j.removeIntegration)
}

func (j *aiTokensJourney) cleanup(t *testing.T) {
	if j.tokenID != "" {
		j.tg.run(t, time.Minute, "ai", "tokens", "revoke", "--app", j.app, j.tokenID)
	}
	if j.integration != "" {
		j.tg.run(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes")
	}
}

// publicHost derives the AI gateway's public host from the API origin
// (api.<platform domain> → ai.<platform domain>).
func (j *aiTokensJourney) publicHost(t *testing.T) {
	const apiPrefix = "https://api."
	if !strings.HasPrefix(j.tg.api, apiPrefix) {
		t.Fatalf("cannot derive the AI gateway host from API origin %q (want https://api.<domain>)", j.tg.api)
	}
	j.host = "https://ai." + strings.TrimSuffix(strings.TrimPrefix(j.tg.api, apiPrefix), "/")
}

func (j *aiTokensJourney) deployApp(t *testing.T) {
	_, j.provider = j.tg.sharedProbe(t)
	j.appID = str(j.tg.deployVersion(t, j.app, "v1"), "app_id")
	if j.appID == "" {
		t.Fatalf("the deploy receipt for %s carries no app_id", j.app)
	}
}

func (j *aiTokensJourney) addAI(t *testing.T) {
	key := "sk-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	sum := sha256.Sum256([]byte("Bearer " + key))
	j.keySHA = hex.EncodeToString(sum[:])
	doc := object(t, j.tg.runWithEnvOK(t, []string{"OPENAI_API_KEY=" + key}, 2*time.Minute,
		"add", "ai", "--app", j.app, "--provider", "openai", "--name", j.tg.slug("ai"), "--origin", j.provider).stdout)
	j.integration = str(doc, "integration_id")
	if j.integration == "" || str(doc, "key_stored") != "true" {
		t.Fatalf("add ai should create an integration and store the key: %s", compact(doc))
	}
	// One call costs 72 millicents; the cap keeps a runaway run cheap.
	j.tg.ok(t, time.Minute, "ai", "prices", "set", j.integration, "--price", "model=gpt-e2e-probe,input=10,output=20")
	j.tg.ok(t, time.Minute, "ai", "policy", j.integration, "--daily-cost", "0.05")
}

func (j *aiTokensJourney) createToken(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "ai", "tokens", "create", "--app", j.app,
		"--name", j.tg.slug("tok"), "--expires-in-hours", "1").stdout)
	j.token = str(doc, "token")
	j.tokenID = str(doc, "access_token.id")
	if j.token == "" || j.tokenID == "" {
		t.Fatalf("ai tokens create should print the token once with its ID: %s", strings.ReplaceAll(compact(doc), j.token, "<token>"))
	}
	j.tg.addSensitive(j.token)
	list := string(j.tg.ok(t, time.Minute, "ai", "tokens", "list", "--app", j.app).stdout)
	if !strings.Contains(list, j.tokenID) || strings.Contains(list, j.token) {
		t.Fatalf("ai tokens list should name the token without its secret:\n%s", strings.ReplaceAll(list, j.token, "<token>"))
	}
}

// call sends a fixed chat completion to the public host as an OpenAI SDK
// outside Gregale would; an empty token sends no Authorization.
func (j *aiTokensJourney) call(token string) httpResult {
	body, _ := json.Marshal(map[string]any{
		"model":      "gpt-e2e-probe",
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": 100,
	})
	header := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		header["Authorization"] = "Bearer " + token
	}
	return send(http.MethodPost, j.host+"/i/"+j.integration+"/v1/chat/completions", header, body)
}

func (j *aiTokensJourney) callWithToken(t *testing.T) {
	var r httpResult
	eventually(t, "a token call on the public host reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r = j.call(j.token)
		return r.status == http.StatusOK, r.String()
	})
	j.usageDate = time.Now().UTC().Format(time.DateOnly)
	doc := jsonBody(t, r)
	if got := str(doc, "e2e.authorization_sha256"); got != j.keySHA {
		t.Errorf("the provider did not receive the stored key in place of the token (Authorization SHA-256 %q)", got)
	}
	if got := str(doc, "e2e.output_ceiling"); got != "100" {
		t.Errorf("the provider saw output ceiling %q, want the 100 the caller sent", got)
	}
	if r.header.Get("X-Gregale-AI-Call") == "" {
		t.Errorf("a token call carries no X-Gregale-AI-Call header: %v", r.header)
	}
}

func (j *aiTokensJourney) callWithoutToken(t *testing.T) {
	if r := j.call(""); r.status != http.StatusUnauthorized {
		t.Errorf("a call with no token should be refused 401: %s", r)
	}
	// Well formed (the prefix and 43 URL-safe characters) but never issued.
	unknown := api.OutboundAIAccessTokenPrefix + randomHex(t, 43)
	if r := j.call(unknown); r.status != http.StatusUnauthorized || !strings.Contains(string(r.body), "outbound_access_token_invalid") {
		t.Errorf("a call with an unknown token should be refused 401 outbound_access_token_invalid: %s", r)
	}
}

func (j *aiTokensJourney) usageCounted(t *testing.T) {
	args := []string{"ai", "usage", j.integration}
	if j.usageDate != "" {
		args = append(args, "--date", j.usageDate)
	}
	doc := object(t, j.tg.ok(t, time.Minute, args...).stdout)
	items, _ := field(doc, "items").([]any)
	var answered int64
	for _, item := range items {
		if str(item, "model") == "gpt-e2e-probe" && str(item, "caller") == j.appID {
			answered += intField(t, item, "requests") - intField(t, item, "error_requests")
		}
	}
	if answered < 1 {
		t.Fatalf("ai usage should count the token call as %s's (%s): %s", j.app, j.appID, compact(doc))
	}
}

func (j *aiTokensJourney) revokeToken(t *testing.T) {
	j.tg.ok(t, time.Minute, "ai", "tokens", "revoke", "--app", j.app, j.tokenID)
	j.tokenID = ""
}

func (j *aiTokensJourney) revokedRefused(t *testing.T) {
	eventually(t, "a revoked token is refused", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.call(j.token)
		return r.status == http.StatusUnauthorized, r.String()
	})
}

func (j *aiTokensJourney) removeIntegration(t *testing.T) {
	j.tg.ok(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes")
	j.integration = ""
}
