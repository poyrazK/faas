package journeys

import (
	"net/http"
	"os"
	"path/filepath"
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
	smallID     string // the credential the budget check uses up
}

// aiDevelopmentEnvironment is the header a development credential's calls
// name their environment with.
const aiDevelopmentEnvironment = "X-Gregale-AI-Environment"

// TestAIDevelopmentCredentials is a customer's AI development-credential
// journey (ADR 20261217151500, dark behind
// ai_gateway_dev_credentials_and_ci): an app gets an AI integration on its
// own OpenAI stand-in; the account issues a credential scoped to that app,
// integration, one model, the development environment and a small budget;
// the test process, outside Gregale like a laptop or a CI job, calls the
// gateway's public host with it. A call for another environment or model is
// refused, the app's development overview counts the call against the
// credential's budget, a second credential with a tiny budget is refused
// once the budget is used up while the first still works, an approved fixture suite verifies only with its
// reviewed digest, and a revoked credential stops working. The credential
// and the suite are managed with `gregale ai dev`. Like
// TestAIModelComparisons it does not skip while the feature is off:
// `development_enabled` fails and the steps after it report blocked.
func TestAIDevelopmentCredentials(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiDevelopmentJourney{tg: tg}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.stack = newAIStackWithApp(t, tg, "aidev", "ai-dev")
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("deploy_app", j.stack.deployApp)
	s.step("development_enabled", j.enabled)
	s.step("issue_credential", j.issue)
	s.step("call_with_credential", j.call)
	s.check("other_environment_refused", j.otherEnvironmentRefused)
	s.check("other_model_refused", j.otherModelRefused)
	s.check("overview_counts_the_call", j.overview)
	s.check("used_up_budget_refused", j.budgetUsedUp)
	s.check("suite_verifies_only_its_digest", j.suite)
	s.step("revoke_credential", j.revoke)
	s.check("revoked_credential_refused", j.revokedRefused)
}

// dev runs `gregale ai dev <verb> ... --app <app>`.
func (j *aiDevelopmentJourney) dev(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.run(t, time.Minute, append(append([]string{"ai", "dev"}, args...), "--app", j.stack.app)...)
}

func (j *aiDevelopmentJourney) cleanup(t *testing.T) {
	if j.tokenID != "" && !j.revoked {
		j.dev(t, "revoke", j.tokenID)
	}
	if j.smallID != "" {
		j.dev(t, "revoke", j.smallID)
	}
	j.stack.cleanup(t)
}

// enabled reads the app's development status: apid hides the whole surface
// (404) until the flag allows the account.
func (j *aiDevelopmentJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway", "ai-access-tokens")
	if res := j.dev(t, "status"); res.exit != 0 {
		t.Fatalf("AI development credentials are off for this account (ai_gateway_dev_credentials_and_ci): %s", j.tg.redact(res.problem()))
	}
}

// credential issues a one-hour credential for the stand-in's model with a
// budget in US dollars, and stores its ID in id at once so cleanup revokes
// it whatever fails next.
func (j *aiDevelopmentJourney) credential(t *testing.T, name, budget string, id *string) (map[string]any, string) {
	t.Helper()
	res := j.dev(t, "issue", "--name", name, "--integration", j.integration, "--model", aiProbeModel, "--budget", budget, "--hours", "1")
	// The credential is in stdout: record it before anything can print it.
	var token string
	doc, _ := decodeObjects(res.stdout)
	if len(doc) == 1 {
		token, *id = str(doc[0], "token"), str(doc[0], "access_token.id")
		j.tg.addSensitive(token)
	}
	if res.exit != 0 || token == "" || *id == "" {
		t.Fatalf("ai dev issue should print the credential once with its ID (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
	return doc[0], token
}

// issue creates the credential: one hour, USD 0.05, the stand-in's model.
// One call reserves well under a cent, so the budget holds every call here.
func (j *aiDevelopmentJourney) issue(t *testing.T) {
	j.stack.publicHost(t)
	j.integration = j.stack.integration(t, "dev")
	var doc map[string]any
	doc, j.token = j.credential(t, "e2e-laptop", "0.05", &j.tokenID)
	if str(doc, "access_token.environment") != "development" || str(doc, "access_token.budget_millicents") != "5000" || str(doc, "access_token.pilot") != "false" {
		t.Fatalf("the credential should carry its scope: %s", j.tg.redact(compact(doc)))
	}
}

func (j *aiDevelopmentJourney) chat(environment, model string) httpResult {
	return j.chatWith(j.token, environment, model)
}

func (j *aiDevelopmentJourney) chatWith(token, environment, model string) httpResult {
	return j.stack.chatModel("/i/"+j.integration+"/v1/chat/completions", token, model, map[string]string{aiDevelopmentEnvironment: environment})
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
		res := j.dev(t, "status")
		docs, err := decodeObjects(res.stdout)
		if res.exit != 0 || err != nil || len(docs) != 1 {
			return false, j.tg.redact(res.problem())
		}
		doc = docs[0]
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

// budgetUsedUp spends a USD 0.006 credential. A call settles 72 millicents
// (12 tokens in, 30 out) but must first fit its worst case, some 440, in what
// is left of the 600, so a few calls pass and then every call is refused,
// without the spend ever passing the budget. The first credential, on the
// same integration, is not affected.
func (j *aiDevelopmentJourney) budgetUsedUp(t *testing.T) {
	const budget = 600
	_, token := j.credential(t, "e2e-small", "0.006", &j.smallID)
	served := 0
	eventually(t, "the small credential's budget runs out", 2*time.Minute, time.Second, func() (bool, string) {
		r := j.chatWith(token, "development", aiProbeModel)
		if r.status == http.StatusOK {
			served++
		}
		return r.status == http.StatusTooManyRequests && strings.Contains(string(r.body), "outbound_ai_development_budget"), r.String()
	})
	if served == 0 || served > budget/72 {
		t.Errorf("a USD 0.006 credential should serve between 1 and %d calls, served %d", budget/72, served)
	}
	if r := j.chatWith(token, "development", aiProbeModel); r.status != http.StatusTooManyRequests {
		t.Errorf("a used-up credential should stay refused: %s", r)
	}
	if r := j.chat("development", aiProbeModel); r.status != http.StatusOK {
		t.Errorf("another credential on the same integration should still work: %s", r)
	}
	eventually(t, "the used-up credential settles in the overview", time.Minute, 5*time.Second, func() (bool, string) {
		res := j.dev(t, "status")
		docs, err := decodeObjects(res.stdout)
		if res.exit != 0 || err != nil || len(docs) != 1 {
			return false, j.tg.redact(res.problem())
		}
		for _, item := range items(docs[0], "tokens") {
			if str(item, "id") == j.smallID {
				return intField(t, item, "used_millicents") == int64(72*served), compact(item)
			}
		}
		return false, "the overview does not list the credential"
	})
}

// suite approves version 1 of a fixture file, then checks it as a CI job
// would: the approved file passes, an edited file and an unapproved version
// do not, and the approved version cannot be replaced.
func (j *aiDevelopmentJourney) suite(t *testing.T) {
	dir := t.TempDir()
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	reviewed, edited := file("reviewed.jsonl", "reviewed fixtures"), file("edited.jsonl", "edited fixtures")
	suite := func(verb, version, path string) cliResult {
		return j.dev(t, verb, "--suite", "smoke", "--version", version, "--file", path)
	}
	if res := suite("approve", "1", reviewed); res.exit != 0 {
		t.Fatalf("ai dev approve: %s", j.tg.redact(res.problem()))
	}
	if res := suite("check", "1", reviewed); res.exit != 0 {
		t.Errorf("the approved file should check out: %s", j.tg.redact(res.problem()))
	}
	for what, res := range map[string]cliResult{
		"an edited file checked against the approved version": suite("check", "1", edited),
		"replacing an approved version":                       suite("approve", "1", edited),
	} {
		if res.exit == 0 || res.problemCode() != "conflict" {
			t.Errorf("%s should be refused as a conflict (exit %d): %s", what, res.exit, j.tg.redact(res.problem()))
		}
	}
	if res := suite("check", "2", reviewed); res.exit == 0 || res.problemCode() != "outbound_ai_development_restricted" {
		t.Errorf("a version nobody approved should not check out (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
}

func (j *aiDevelopmentJourney) revoke(t *testing.T) {
	if res := j.dev(t, "revoke", j.tokenID); res.exit != 0 {
		t.Fatalf("ai dev revoke: %s", j.tg.redact(res.problem()))
	}
	j.revoked = true
}

func (j *aiDevelopmentJourney) revokedRefused(t *testing.T) {
	eventually(t, "a revoked development credential is refused", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.chat("development", aiProbeModel)
		return r.status == http.StatusUnauthorized, r.String()
	})
}
