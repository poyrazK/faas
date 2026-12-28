package journeys

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Sandbox static egress (ADR-20261220090000): a customer lists the
// published addresses, starts a session with --static-egress shared, and
// the session leaves the internet from one of them.
//
// GREGALE_E2E_IP_ECHO_URL, default https://api.ipify.org, is a page that
// answers the caller's address, and GREGALE_E2E_IP6_ECHO_URL, default
// https://api6.ipify.org, one reached over IPv6. The test skips where the pool is empty or
// static egress is off.
func TestSandboxStaticEgress(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxip")}
	j.key = tg.scopedKey(t, "sandbox-static-egress", "sandboxes:write")
	s := newStory(t)
	s.check("shared_session_leaves_from_the_list", j.sharedStaticEgress)
	s.check("refused_without_a_network", j.staticEgressNeedsNetwork)
}

// staticEgressPool lists the shared IPv4 and IPv6 addresses with the CLI and
// skips where there are none.
func (j *sandboxJourney) staticEgressPool(t *testing.T) (pool, pool6 []string) {
	t.Helper()
	res := j.tg.run(t, time.Minute, "sandbox", "egress", "address", "list", "--json")
	if res.exit != 0 {
		if code := res.problemCode(); code == "capability_not_released" || code == "capacity_unavailable" || code == "sandbox_unsupported" {
			t.Skipf("sandbox sessions are unavailable here: %s", tail(string(res.stderr), 300))
		}
		t.Fatalf("egress address list: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	list := object(t, res.stdout)
	pool, pool6 = stringList(list["shared"]), stringList(list["shared6"])
	if len(pool) == 0 {
		t.Skip("the shared egress pool has no address here")
	}
	return pool, pool6
}

// stringList is the strings of a decoded JSON array.
func stringList(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (j *sandboxJourney) sharedStaticEgress(t *testing.T) {
	pool, pool6 := j.staticEgressPool(t)
	echo := os.Getenv("GREGALE_E2E_IP_ECHO_URL")
	if echo == "" {
		echo = "https://api.ipify.org"
	}
	res := j.tg.run(t, 3*time.Minute, "sandbox", "session", "create", "--json", "--preset", "codex",
		"--label", "e2ej="+j.label, "--static-egress", "shared")
	j.skipCLIUnavailable(t, res, "static egress addresses", "SandboxStaticEgressShared")
	if res.exit != 0 {
		t.Fatalf("session create: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	created := object(t, res.stdout)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("session create printed no id: %s", tail(string(res.stdout), 500))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	if n, _ := created["network"].(map[string]any); n["mode"] != "web" || n["static_egress"] != "shared" {
		t.Errorf("session network = %v, want web with shared static egress", created["network"])
	}
	token := j.waitReady(t, id)
	out := j.run(t, id, token, "user", "curl -4 -sS --max-time 30 "+echo)
	if ip := strings.TrimSpace(out.Stdout); out.ExitCode != 0 || !slices.Contains(pool, ip) {
		t.Errorf("the session left from %q (exit %d, %s); want one of %v", ip, out.ExitCode, tail(out.Stderr, 200), pool)
	}
	if len(pool6) == 0 {
		t.Log("the list has no IPv6 addresses; IPv6 is not checked")
		return
	}
	echo6 := os.Getenv("GREGALE_E2E_IP6_ECHO_URL")
	if echo6 == "" {
		echo6 = "https://api6.ipify.org"
	}
	out = j.run(t, id, token, "user", "curl -6 -sS --max-time 30 "+echo6)
	if ip := strings.TrimSpace(out.Stdout); out.ExitCode != 0 {
		t.Logf("the session has no IPv6 path to %s (exit %d, %s); IPv6 is not checked", echo6, out.ExitCode, tail(out.Stderr, 200))
	} else if !slices.Contains(pool6, ip) {
		t.Errorf("the session left over IPv6 from %q; want one of %v", ip, pool6)
	}
}

func (j *sandboxJourney) staticEgressNeedsNetwork(t *testing.T) {
	j.staticEgressPool(t)
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label},
		"network": map[string]any{"mode": "none", "static_egress": "shared"}}, j.key)
	if res.err != nil {
		t.Fatalf("create: %v", res.err)
	}
	if res.status/100 == 2 {
		if id, _ := object(t, res.body)["id"].(string); id != "" {
			j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
		}
		t.Fatal("a session without a network took static egress")
	}
	if code := problemCode(res.body); code == "agent_limit" {
		t.Skip("this account's plan has no static egress")
	}
	if res.status != http.StatusBadRequest || problemCode(res.body) != "validation_failed" {
		t.Errorf("static egress on network none answered %s; want 400 validation_failed", j.tg.redact(res.String()))
	}
}
