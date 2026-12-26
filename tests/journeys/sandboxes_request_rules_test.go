package journeys

import (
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

// listOf is a decoded JSON array, or nil.
func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}
