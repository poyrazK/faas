package journeys

import (
	"net/http"
	"testing"
	"time"
)

// Named network policies (ADR-20261230143000): a policy made with the CLI
// bounds a sandbox, an edit reaches the sandbox while it runs, and the policy
// cannot be deleted while the sandbox uses it.
func TestSandboxNetworkPolicy(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxpolicy")}
	j.key = tg.scopedKey(t, "sbx-network-policy", "sandboxes:write")
	s := newStory(t)
	s.check("an_edit_reaches_a_running_sandbox", j.networkPolicyEdit)
}

func (j *sandboxJourney) networkPolicyEdit(t *testing.T) {
	name := j.label
	set := func(rules ...string) map[string]any {
		t.Helper()
		res := j.tg.run(t, time.Minute, append([]string{"sandbox", "network", "policy", "set", name, "--json"}, rules...)...)
		j.skipCLIUnavailable(t, res, "named network policies", "SandboxNetworkPoliciesMax")
		if res.exit != 0 {
			t.Fatalf("network policy set: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
		return object(t, res.stdout)
	}
	remove := func() httpResult {
		return j.tg.apiCall(http.MethodDelete, "/v1/sandbox-network-policies/"+name, nil, j.key)
	}
	t.Cleanup(func() { remove() })
	set("--allow", "example.com", "--allow", "github.com")

	id := j.createSession(t, map[string]any{"preset": "codex", "network": map[string]any{"mode": "web", "policy": name}})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	reaches := func(host string) (bool, string) {
		out := j.run(t, id, token, "user", "curl -sS -o /dev/null --max-time 15 https://"+host+"/")
		return out.ExitCode == 0, tail(out.Stderr, 200)
	}
	for host, want := range map[string]bool{"example.com": true, "github.com": true, "www.wikipedia.org": false} {
		if got, why := reaches(host); got != want {
			t.Errorf("before the edit the sandbox reaches %s = %v, want %v (%s)", host, got, want, why)
		}
	}

	if res := remove(); res.status != http.StatusConflict {
		t.Errorf("deleting a policy in use = %s, want 409", j.tg.redact(res.String()))
	}
	set("--allow", "github.com", "--allow", "www.wikipedia.org")
	eventually(t, "the running sandbox takes the edited policy", time.Minute, 2*time.Second, func() (bool, string) {
		if open, _ := reaches("example.com"); open {
			return false, "example.com still answers"
		}
		return reaches("www.wikipedia.org")
	})
	if open, why := reaches("github.com"); !open {
		t.Errorf("github.com, allowed before and after the edit, does not answer: %s", why)
	}
	res := j.tg.run(t, time.Minute, "sandbox", "network", "policy", "get", name, "--json")
	use, _ := object(t, res.stdout)["sandboxes"].(map[string]any)
	if res.exit != 0 || use["active"] != float64(1) || use["pending"] != float64(0) {
		t.Errorf("policy use after the edit = %v (exit %d), want 1 active and 0 pending", use, res.exit)
	}
}
