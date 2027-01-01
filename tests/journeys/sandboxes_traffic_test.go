package journeys

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

// Sandbox traffic log (ADR-20261228185458): a customer gives a session rules
// that are only reported, sees in the log what they would have refused, reads
// the suggested rules, then enforces them and sees the refusal.
func TestSandboxTraffic(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxtraffic")}
	j.key = tg.scopedKey(t, "sandbox-traffic", "sandboxes:write")
	id := j.createSession(t, map[string]any{"preset": "codex", "network": map[string]any{"mode": "web"}})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)

	fetch := func(host string) sandboxExec {
		t.Helper()
		return j.run(t, id, token, "user", "curl -sS -o /dev/null --max-time 30 https://"+host+"/")
	}
	update := func(args ...string) {
		t.Helper()
		res := j.tg.run(t, time.Minute, append([]string{"sandbox", "session", "network", "update", id, "--json", "--allow", "example.com"}, args...)...)
		j.skipCLIUnavailable(t, res, "report-only egress rules", "")
		if res.exit != 0 {
			t.Fatalf("network update: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
	}
	read := func(args ...string) map[string]any {
		t.Helper()
		res := j.tg.run(t, time.Minute, append([]string{"sandbox", "session"}, append(args, "--json")...)...)
		if res.exit != 0 {
			t.Fatalf("%v: exit %d: %s", args, res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
		return object(t, res.stdout)
	}
	// find is the first object of a list whose host is the given one.
	find := func(list any, host string) map[string]any {
		entries, _ := list.([]any)
		for _, e := range entries {
			if m, _ := e.(map[string]any); m["host"] == host {
				return m
			}
		}
		return nil
	}

	update("--report-only")
	for _, host := range []string{"example.com", "example.org"} {
		if out := fetch(host); out.ExitCode != 0 {
			t.Fatalf("report-only rules blocked %s (exit %d): %s", host, out.ExitCode, tail(out.Stderr, 300))
		}
	}
	// The node reports each minute.
	eventually(t, "the log marks only the host outside the rules", 4*time.Minute, 10*time.Second, func() (bool, string) {
		list := read("traffic", "list", id)["traffic"]
		inside, outside := find(list, "example.com"), find(list, "example.org")
		if inside == nil || outside == nil {
			return false, fmt.Sprintf("example.com %v, example.org %v", inside, outside)
		}
		received, _ := outside["bytes_down"].(float64)
		return inside["would_refuse"] == nil && outside["would_refuse"] == true && outside["port"] == 443.0 && received > 0,
			fmt.Sprintf("example.com %v, example.org %v", inside, outside)
	})
	if allow := stringList(read("network", "suggest", id)["allow"]); !slices.Contains(allow, "example.com") || !slices.Contains(allow, "example.org") {
		t.Errorf("suggested rules = %v, want both hosts", allow)
	}

	update()
	if out := fetch("example.org"); out.ExitCode == 0 {
		t.Fatal("the enforced rules let example.org through")
	}
	eventually(t, "the refusal is listed", 4*time.Minute, 10*time.Second, func() (bool, string) {
		r := find(read("traffic", "list", id, "--refusals")["refusals"], "example.org")
		return r != nil && r["reason"] == "policy", fmt.Sprint(r)
	})
}
