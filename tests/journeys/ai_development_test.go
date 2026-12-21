package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"
)

// aiDevelopmentJourney is the state TestAIDevelopmentCredentials' steps share.
type aiDevelopmentJourney struct {
	tg          *target
	stack       *aiStack
	integration string
	tokenID     string
	token       string
	revoked     bool
}

// aiDevelopmentEnvironment is the header a development credential's calls
// name their environment with.
const aiDevelopmentEnvironment = "X-Gregale-AI-Environment"

// TestAIDevelopmentCredentials is a customer's AI development-credential
// journey (ADR 20261217151500, dark behind
// ai_gateway_dev_credentials_and_ci): an app gets an AI integration on the
// run's shared probe; the account issues a credential scoped to that app,
// integration, one model, the development environment and a small budget;
// the test process, outside Gregale like a laptop or a CI job, calls the
// gateway's public host with it. A call for another environment or model is
// refused, the app's development overview counts the call against the
// credential's budget, an approved fixture suite verifies only with its
// reviewed digest, and a revoked credential stops working. Like
// TestAIModelComparisons it does not skip while the feature is off:
// `development_enabled` fails and the steps after it report blocked.
func TestAIDevelopmentCredentials(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiDevelopmentJourney{tg: tg}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.stack = &aiStack{tg: tg, key: tg.scopedKey(t, "aidev"), app: tg.app(t, "ai-dev")}
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("deploy_app", j.stack.deployApp)
	s.step("development_enabled", j.enabled)
	s.step("issue_credential", j.issue)
	s.step("call_with_credential", j.call)
	s.check("other_environment_refused", j.otherEnvironmentRefused)
	s.check("other_model_refused", j.otherModelRefused)
	s.check("overview_counts_the_call", j.overview)
	s.check("suite_verifies_only_its_digest", j.suite)
	s.step("revoke_credential", j.revoke)
	s.check("revoked_credential_refused", j.revokedRefused)
}

func (j *aiDevelopmentJourney) base() string {
	return "/v1/apps/" + j.stack.app + "/ai-development"
}

func (j *aiDevelopmentJourney) cleanup(t *testing.T) {
	if j.tokenID != "" && !j.revoked {
		j.tg.apiCall(http.MethodDelete, j.base()+"/tokens/"+j.tokenID, nil, j.stack.key)
	}
	j.stack.cleanup(t)
}

// enabled reads the app's development overview: apid hides the whole
// surface (404) until the flag allows the account.
func (j *aiDevelopmentJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway", "ai-access-tokens")
	if r := j.tg.apiCall(http.MethodGet, j.base(), nil, j.stack.key); r.status != http.StatusOK {
		t.Fatalf("AI development credentials are off for this account (ai_gateway_dev_credentials_and_ci): %s", r)
	}
}

// issue creates the credential: one hour, USD 0.05, the stand-in's model.
// One call reserves well under a cent, so the budget holds every call here.
func (j *aiDevelopmentJourney) issue(t *testing.T) {
	j.stack.publicHost(t)
	j.integration = j.stack.integration(t, "dev")
	r := j.tg.apiCall(http.MethodPost, j.base()+"/tokens", map[string]any{
		"name": "e2e-laptop", "integration_id": j.integration, "environment": "development",
		"models": []string{aiProbeModel}, "expires_in_hours": 1, "budget_millicents": 5000,
	}, j.stack.key)
	if r.status != http.StatusCreated {
		t.Fatalf("issue development credential: %s", r)
	}
	doc := jsonBody(t, r)
	j.token, j.tokenID = str(doc, "token"), str(doc, "access_token.id")
	if j.token == "" || j.tokenID == "" {
		t.Fatalf("issuing should return the credential once with its ID: %s", strings.ReplaceAll(compact(doc), j.token, "<token>"))
	}
	j.tg.addSensitive(j.token)
	if str(doc, "access_token.environment") != "development" || str(doc, "access_token.budget_millicents") != "5000" || str(doc, "access_token.pilot") != "false" {
		t.Fatalf("the credential should carry its scope: %s", strings.ReplaceAll(compact(doc), j.token, "<token>"))
	}
}

func (j *aiDevelopmentJourney) chat(environment, model string) httpResult {
	return j.stack.chatModel("/i/"+j.integration+"/v1/chat/completions", j.token, model, map[string]string{aiDevelopmentEnvironment: environment})
}

func (j *aiDevelopmentJourney) call(t *testing.T) {
	eventually(t, "a development call on the public host reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.chat("development", aiProbeModel)
		return r.status == http.StatusOK, r.String()
	})
}

// otherEnvironmentRefused names production with a development credential.
func (j *aiDevelopmentJourney) otherEnvironmentRefused(t *testing.T) {
	if r := j.chat("production", aiProbeModel); r.status != http.StatusForbidden || !strings.Contains(string(r.body), "outbound_ai_development_scope") {
		t.Errorf("a call for another environment should be refused 403 outbound_ai_development_scope: %s", r)
	}
}

// otherModelRefused asks for a model the credential does not list.
func (j *aiDevelopmentJourney) otherModelRefused(t *testing.T) {
	if r := j.chat("development", "gpt-e2e-other"); r.status != http.StatusForbidden || !strings.Contains(string(r.body), "outbound_ai_development_scope") {
		t.Errorf("a call for an unlisted model should be refused 403 outbound_ai_development_scope: %s", r)
	}
}

// overview reads the app's development overview until the call has settled:
// the credential shows its use and the call is listed with its cost.
func (j *aiDevelopmentJourney) overview(t *testing.T) {
	var doc map[string]any
	var token, call any
	eventually(t, "the development call settles into the overview", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, j.base(), nil, j.stack.key)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc = jsonBody(t, r)
		token, call = nil, nil
		for _, item := range items(doc, "tokens") {
			if str(item, "id") == j.tokenID {
				token = item
			}
		}
		for _, item := range items(doc, "calls") {
			if str(item, "token_id") == j.tokenID && str(item, "status") == "200" {
				call = item
			}
		}
		return token != nil && call != nil && str(call, "cost_millicents") != "0", compact(doc)
	})
	if strings.Contains(compact(doc), j.token) {
		t.Fatal("the overview printed the credential")
	}
	if intField(t, token, "calls") < 1 || intField(t, token, "used_millicents") <= 0 || intField(t, token, "used_millicents") > 5000 {
		t.Errorf("the credential should show its call and a use within its budget: %s", compact(token))
	}
	if str(call, "model") != aiProbeModel || str(call, "environment") != "development" {
		t.Errorf("the call should name its model and environment: %s", compact(call))
	}
}

// suite approves version 1 of a fixture suite by its digest, then verifies
// it as a CI job would: the approved digest passes, another digest and an
// unapproved version do not, and the approved version cannot be replaced.
func (j *aiDevelopmentJourney) suite(t *testing.T) {
	digest := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	suite := func(version int, text string) map[string]any {
		return map[string]any{"name": "smoke", "version": version, "digest": digest(text)}
	}
	if r := j.tg.apiCall(http.MethodPut, j.base()+"/suites", suite(1, "reviewed fixtures"), j.stack.key); r.status != http.StatusOK {
		t.Fatalf("approve suite: %s", r)
	}
	if r := j.tg.apiCall(http.MethodPost, j.base()+"/checks", suite(1, "reviewed fixtures"), j.stack.key); r.status != http.StatusOK {
		t.Errorf("the approved digest should verify: %s", r)
	}
	if r := j.tg.apiCall(http.MethodPost, j.base()+"/checks", suite(1, "edited fixtures"), j.stack.key); r.status != http.StatusConflict {
		t.Errorf("another digest of the approved version should be refused with 409: %s", r)
	}
	if r := j.tg.apiCall(http.MethodPut, j.base()+"/suites", suite(1, "edited fixtures"), j.stack.key); r.status != http.StatusConflict {
		t.Errorf("an approved version should not be replaceable (409): %s", r)
	}
	if r := j.tg.apiCall(http.MethodPost, j.base()+"/checks", suite(2, "reviewed fixtures"), j.stack.key); r.status != http.StatusForbidden {
		t.Errorf("a version nobody approved should not verify (403): %s", r)
	}
}

func (j *aiDevelopmentJourney) revoke(t *testing.T) {
	if r := j.tg.apiCall(http.MethodDelete, j.base()+"/tokens/"+j.tokenID, nil, j.stack.key); r.status != http.StatusNoContent {
		t.Fatalf("revoke development credential: %s", r)
	}
	j.revoked = true
}

func (j *aiDevelopmentJourney) revokedRefused(t *testing.T) {
	eventually(t, "a revoked development credential is refused", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.chat("development", aiProbeModel)
		return r.status == http.StatusUnauthorized, r.String()
	})
}
