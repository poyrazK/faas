package journeys

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Sandbox request rules (ADR-20261226014200): a customer allows only GET to
// one host, sees the rest blocked inside the session, then changes and
// clears the rules while it runs. It skips where the switch is off.
func TestSandboxRequestRules(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxrr")}
	j.key = tg.scopedKey(t, "sandbox-request-rules", "sandboxes:write")
	s := newStory(t)
	s.check("rules_hold_for_every_program_and_change_live", j.requestRules)
}

const requestRulesHost = "example.com"

func (j *sandboxJourney) requestRules(t *testing.T) {
	rule := func(action string, methods ...string) map[string]any {
		r := map[string]any{"hosts": []string{requestRulesHost}, "action": action}
		if len(methods) > 0 {
			r["methods"] = methods
		}
		return r
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label},
		"network": map[string]any{"mode": "web", "request_rules": []any{rule("allow", "GET"), rule("block")}}}, j.key)
	if res.err != nil {
		t.Fatalf("create: %v", res.err)
	}
	if code := problemCode(res.body); res.status/100 != 2 {
		if code == "sandbox_unsupported" || code == "agent_limit" || code == "capacity_unavailable" || code == "capability_not_released" {
			t.Skipf("request rules are unavailable here: %s", j.tg.redact(res.String()))
		}
		t.Fatalf("create: %s", j.tg.redact(res.String()))
	}
	created := object(t, res.body)
	id, _ := created["id"].(string)
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	if n, _ := created["network"].(map[string]any); len(listOf(n["request_rules"])) != 2 {
		t.Errorf("the session shows %v; want two request rules", created["network"])
	}
	token := j.waitReady(t, id)
	status := func(method, url string) string {
		t.Helper()
		out := j.run(t, id, token, "user", "curl -sS -o /dev/null -w '%{http_code}' --max-time 30 -X "+method+" "+url)
		if out.ExitCode != 0 {
			t.Errorf("%s %s: curl exit %d: %s", method, url, out.ExitCode, tail(out.Stderr, 200))
		}
		return strings.TrimSpace(out.Stdout)
	}
	for _, scheme := range []string{"https://", "http://"} {
		if got := status("GET", scheme+requestRulesHost+"/"); got != "200" {
			t.Errorf("GET %s%s = %s, want 200", scheme, requestRulesHost, got)
		}
		if got := status("DELETE", scheme+requestRulesHost+"/"); got != "403" {
			t.Errorf("DELETE %s%s = %s, want 403", scheme, requestRulesHost, got)
		}
	}
	out := j.run(t, id, token, "user", "curl -sS -i --max-time 30 -X DELETE https://"+requestRulesHost+"/")
	if low := strings.ToLower(out.Stdout); !strings.Contains(low, "gregale-request-rule: 1") || !strings.Contains(low, "sandbox_request_blocked") {
		t.Errorf("a blocked request answered %s", tail(out.Stdout, 500))
	}
	patch := func(rules []any) {
		t.Helper()
		res := j.tg.apiCall(http.MethodPatch, "/v1/sandboxes/"+id+"/network", map[string]any{"network": map[string]any{"request_rules": rules}}, j.key)
		if res.err != nil || res.status != http.StatusOK || object(t, res.body)["applied"] != "live" {
			t.Fatalf("change the rules: %s", j.tg.redact(res.String()))
		}
		time.Sleep(time.Second)
	}
	patch([]any{rule("block")})
	if got := status("GET", "https://"+requestRulesHost+"/"); got != "403" {
		t.Errorf("GET after a block-all change = %s, want 403", got)
	}
	patch([]any{})
	if got := status("GET", "https://"+requestRulesHost+"/"); got != "200" {
		t.Errorf("GET after clearing the rules = %s, want 200", got)
	}
}

// TestSandboxForwardRule sends a session's requests to the customer's own app
// instead of their host, checks the signature as the docs say, then breaks the
// endpoint and sees the request fail rather than reach the host.
func TestSandboxForwardRule(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxfw")}
	j.key = tg.scopedKey(t, "sandbox-forward-rule", "sandboxes:write", "secrets:write")
	s := newStory(t)
	s.check("forwarded_requests_are_signed_and_fail_closed", j.forwardRule)
}

func (j *sandboxJourney) forwardRule(t *testing.T) {
	const key = "E2E_GUARD"
	group, secret := j.tg.slug("guard"), randomHex(t, 32)
	j.tg.addSensitive(secret)
	j.tg.ok(t, time.Minute, "secret-group", "create", group)
	t.Cleanup(func() { j.tg.run(t, time.Minute, "secret-group", "delete", group, "--unlink", "--yes") })
	if res := j.tg.execStdin(t, key+"="+secret+"\n", time.Minute, "secret-group", "set", group, "--from-stdin"); res.exit != 0 {
		t.Fatalf("secret-group set = exit %d, %s", res.exit, j.tg.redact(res.problem()))
	}
	forward := func(url string) []any {
		return []any{map[string]any{"hosts": []string{requestRulesHost}, "action": "forward",
			"forward": map[string]any{"url": url, "secret": map[string]any{"group": group, "key": key}}}}
	}
	// Admission is checked before the app is built: a closed switch skips fast.
	create := func(url string) httpResult {
		return j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label},
			"network": map[string]any{"mode": "web", "request_rules": forward(url)}}, j.key)
	}
	res := create("https://endpoint.invalid/")
	if res.err != nil {
		t.Fatalf("create: %v", res.err)
	}
	if code := problemCode(res.body); res.status/100 != 2 {
		if code == "sandbox_unsupported" || code == "agent_limit" || code == "capacity_unavailable" || code == "capability_not_released" {
			t.Skipf("forward rules are unavailable here: %s", j.tg.redact(res.String()))
		}
		t.Fatalf("create: %s", j.tg.redact(res.String()))
	}
	id := str(object(t, res.body), "id")
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	send := func() string {
		t.Helper()
		return j.run(t, id, token, "user", "curl -sS --max-time 60 -X POST -H 'Gregale-Forward-Sandbox: forged' --data hello 'https://"+
			requestRulesHost+"/orders?q=1'").Stdout
	}
	if out := send(); !strings.Contains(out, "sandbox_request_forward_failed") {
		t.Errorf("an endpoint that does not exist answered %s", tail(out, 400))
	}
	_, base := j.tg.deployProbe(t, "guard")
	patched := j.tg.apiCall(http.MethodPatch, "/v1/sandboxes/"+id+"/network",
		map[string]any{"network": map[string]any{"request_rules": forward(base + "/forwarded")}}, j.key)
	if patched.err != nil || patched.status != http.StatusOK {
		t.Fatalf("point the rule at the app: %s", j.tg.redact(patched.String()))
	}
	time.Sleep(time.Second)
	got := object(t, []byte(send()))
	h, _ := got["forwarded"].(map[string]any)
	field := func(name string) string { return str(h, "gregale-forward-"+name) }
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join([]string{"v1", field("id"), field("timestamp"), id, "POST", "https://" + requestRulesHost + "/orders?q=1"}, "\n")))
	if want := "v1=" + hex.EncodeToString(mac.Sum(nil)); str(got, "method") != "POST" || str(got, "body") != "hello" || field("sandbox") != id ||
		field("signature") != want {
		t.Errorf("the endpoint received %s", compact(got))
	}
}

// listOf is a decoded JSON array, or nil.
func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}
