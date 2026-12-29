package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestSandboxCredentialUses gives a session a private npm registry's token and
// one AI integration (ADR-20261224200000 §4, §5). The journey's app is both the
// registry and the model provider, so it needs no real token or provider key.
// It skips where the switch is off.
func TestSandboxCredentialUses(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxUsesJourney{ai: newAIStackWithApp(t, tg, "sbx-uses-ai", "sbx-uses")}
	j.tg, j.label = tg, tg.slug("sbxuse")
	j.key = tg.scopedKey(t, "sbx-uses", "sandboxes:write")
	t.Cleanup(func() { j.ai.cleanup(t) })
	s := newStory(t)
	s.step("ai_access_tokens_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-access-tokens") })
	s.step("deploy_app", j.ai.deployApp)
	s.check("npm_token_goes_with_reads_only", j.npm)
	s.check("model_call_needs_no_key_in_the_sandbox", j.model)
}

type sandboxUsesJourney struct {
	sandboxJourney
	ai *aiStack
}

// open starts a session with one credential, or skips where it cannot.
func (j *sandboxUsesJourney) open(t *testing.T, credential map[string]any) (id, token string) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label},
		"network": map[string]any{"mode": "web"}, "credentials": []any{credential}}, j.key)
	if res.err != nil {
		t.Fatalf("create: %v", res.err)
	}
	if code := problemCode(res.body); res.status/100 != 2 {
		if code == "sandbox_unsupported" || code == "agent_limit" || code == "capacity_unavailable" || code == "capability_not_released" {
			t.Skipf("credential uses are unavailable here: %s", j.tg.redact(res.String()))
		}
		t.Fatalf("create: %s", j.tg.redact(res.String()))
	}
	id = str(object(t, res.body), "id")
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	return id, j.waitReady(t, id)
}

func (j *sandboxUsesJourney) npm(t *testing.T) {
	value := "npm_" + randomHex(t, 36)
	j.tg.addSensitive(value)
	id, token := j.open(t, map[string]any{"use": "npm", "hosts": []string{strings.TrimPrefix(j.ai.provider, "https://")}, "value": value})
	registry := j.ai.provider + "/npm/"
	sum := sha256.Sum256([]byte("Bearer " + value))
	out := j.run(t, id, token, "user", "npm view @e2e/private description --@e2e:registry="+registry)
	if out.ExitCode != 0 || !strings.Contains(out.Stdout, hex.EncodeToString(sum[:])) {
		t.Errorf("npm view = exit %d, %s %s; want the package, read with the token", out.ExitCode, tail(out.Stdout, 300), j.tg.redact(tail(out.Stderr, 500)))
	}
	out = j.run(t, id, token, "user", "curl -sS -o /dev/null -w '%{http_code}' --max-time 30 -X PUT --data '{}' "+registry+"@e2e%2fprivate")
	if got := strings.TrimSpace(out.Stdout); got != "401" {
		t.Errorf("a publish = %s, want 401: it goes out without the token", got)
	}
	if out := j.run(t, id, token, "user", "env; cat ~/.npmrc 2>/dev/null; true"); strings.Contains(out.Stdout, value) {
		t.Error("the sandbox holds the npm token")
	}
}

func (j *sandboxUsesJourney) model(t *testing.T) {
	integration := j.ai.integration(t, "model")
	access := j.ai.accessToken(t)
	id, token := j.open(t, map[string]any{"use": "model", "integration": integration, "value": access})
	if out := j.run(t, id, token, "user", "env"); strings.Contains(out.Stdout, access) || !strings.Contains(out.Stdout, "OPENAI_API_KEY=gregale_ph_") {
		t.Errorf("the sandbox should hold a placeholder and no access token (the variables: %v)", strings.Contains(out.Stdout, "OPENAI_API_KEY="))
	}
	call := func(base string) (string, string) {
		t.Helper()
		out := j.run(t, id, token, "user", `curl -sS --max-time 60 -w '\n%{http_code}' -H "Authorization: Bearer $OPENAI_API_KEY" -H 'Content-Type: application/json' `+
			`--data '{"model":"`+aiProbeModel+`","messages":[{"role":"user","content":"ping"}],"max_tokens":100}' "`+base+`/chat/completions"`)
		body, status, _ := strings.Cut(strings.TrimSpace(out.Stdout), "\n")
		return status, body + tail(out.Stderr, 300)
	}
	// A new integration takes a moment to reach the gateway.
	var status, body string
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		if status, body = call("$OPENAI_BASE_URL"); status == "200" {
			break
		}
	}
	if status != "200" || !strings.Contains(body, "chatcmpl-e2e") {
		t.Errorf("a model call = %s %s", status, j.tg.redact(tail(body, 500)))
	}
	other := "https://" + strings.Replace(strings.TrimPrefix(j.tg.api, "https://"), "api.", "ai.", 1) + "/i/00000000-0000-4000-8000-000000000001/v1"
	if status, body := call(other); status != "403" || !strings.Contains(body, "sandbox_request_not_allowed") {
		t.Errorf("another integration's path = %s %s, want 403", status, j.tg.redact(tail(body, 500)))
	}
}
