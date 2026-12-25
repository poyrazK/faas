// adr: 20261223210000 §2 — every code a session can end with is published,
// in the API's table and the customer guide, with the state it ends in.
package api_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxEndReasonsAreComplete(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	known := map[string]string{}
	for _, r := range api.SandboxEndReasons {
		if known[r.Code] != "" || r.Meaning == "" || api.SandboxEndedInError(r.State) == nil {
			t.Errorf("bad or repeated end reason %+v", r)
		}
		known[r.Code] = r.State
	}
	found := map[string]string{} // code → where
	collect := func(path, src, expr string) {
		n := 0
		for _, m := range regexp.MustCompile(expr).FindAllStringSubmatch(src, -1) {
			found[m[1]] = path
			n++
		}
		if n == 0 {
			t.Errorf("%s: no end code matches %s; update this test", path, expr)
		}
	}
	const agentd, network, guard, queries = "../agentd/sandboxes.go", "../agentd/sandbox_network.go",
		"../state/agents/sandbox_key_guard.go", "../state/agents/queries.sql"
	collect(agentd, read(agentd), `sandboxOutcome\w+\s*=\s*"(\w+)"`)
	collect(agentd, read(agentd), `sessionEnd\{agentstore\.\w+, "(\w+)"`)
	collect(network, read(network), `sandboxOutcome\w+\s*=\s*"(\w+)"`)
	collect(guard, read(guard), `SandboxOutcome\w+\s*=\s*"(\w+)"`)
	// schedd closes a session with "egress_" and the abuse signal's name.
	const abuse, signals = "../sched/sandbox_egress_abuse.go", "../sched/egress_abuse_hold.go"
	if !strings.Contains(read(abuse), `Code: "egress_" + string(reason)`) {
		t.Errorf("%s: abuse end codes changed; update this test", abuse)
	}
	for _, m := range regexp.MustCompile(`EgressAbuse\w+\s+EgressAbuseReason\s*=\s*"(\w+)"`).FindAllStringSubmatch(read(signals), -1) {
		found["egress_"+m[1]] = abuse
	}
	if found["egress_fanout"] == "" || found["egress_flood"] == "" {
		t.Errorf("%s: no abuse signals found; update this test", signals)
	}
	sql := read(queries)
	for _, stmt := range regexp.MustCompile(`(?s)UPDATE sandbox_sessions\b.*?;`).FindAllString(sql, -1) {
		for _, m := range regexp.MustCompile(`(?s)(?:outcome_code|close_reason_code)=(CASE.*?END|'\w+')`).FindAllStringSubmatch(stmt, -1) {
			for _, c := range regexp.MustCompile(`(?:^|THEN |ELSE |, )'(\w+)'`).FindAllStringSubmatch(m[1], -1) {
				found[c[1]] = queries
			}
		}
	}
	for _, code := range []string{"lease_lost", "retention", "fork_source_ended", "run_ended", "sandbox_template_build_unavailable"} {
		if found[code] != queries {
			t.Errorf("the queries scan missed %s", code)
		}
	}
	guide := read("../../docs/sandbox-migration.md")
	for code, where := range found {
		if known[code] == "" {
			t.Errorf("%s ends sessions with %q, which api.SandboxEndReasons does not list", where, code)
		}
	}
	for code, state := range known {
		if !strings.Contains(guide, "| `"+code+"` | `"+state+"` |") {
			t.Errorf("docs/sandbox-migration.md does not list %s as %s", code, state)
		}
	}
	for _, m := range regexp.MustCompile(`decide\(agentstore\.Sandbox(\w+), (?:sandboxOutcome\w+)`).FindAllStringSubmatch(read(agentd), -1) {
		if m[1] != "Failed" && m[1] != "Expired" && m[1] != "Closed" {
			t.Errorf("unknown end state %s", m[1])
		}
	}
}

func TestSandboxEndedInError(t *testing.T) {
	for state, want := range map[string]string{"closed": "false", "expired": "false", "failed": "true", "paused": "nil", "ready": "nil", "queued": "nil"} {
		got := "nil"
		if v := api.SandboxEndedInError(state); v != nil && *v {
			got = "true"
		} else if v != nil {
			got = "false"
		}
		if got != want {
			t.Errorf("%s = %s, want %s", state, got, want)
		}
	}
}
