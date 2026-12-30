// adr: 20261228185458 §6 — report-only rules leave the account's policy
// enforced and mark what they would have refused, and the suggested allow
// list covers what the session reached.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestReportOnlyRules(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy = true, true
	const body = `{"preset":"codex","network":{"mode":"web","enforcement":"report","allow":["docs.example.com"],"deny":["admin.example.com"]}}`
	refuse := func(body, code string) {
		t.Helper()
		var prob api.Problem
		if status := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &prob); status < 400 || prob.Code != code {
			t.Fatalf("%s = %d %+v", body, status, prob)
		}
	}
	refuse(body, api.CodeSandboxUnsupported)
	f.h.TrafficLog = true
	invalid := api.ErrValidation("").Code
	refuse(`{"preset":"codex","network":{"mode":"web","enforcement":"report"}}`, invalid)
	refuse(`{"preset":"codex","network":{"mode":"web","enforcement":"maybe","allow":["example.com"]}}`, invalid)
	refuse(`{"preset":"codex","network":{"mode":"none","enforcement":"report"}}`, invalid)
	refuse(`{"preset":"codex","network":{"mode":"web","reported":{"allow":[],"deny":[]}}}`, invalid)

	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}, Deny: []string{"evil.example.com"}}
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &sb); code >= 300 {
		t.Fatalf("create = %d", code)
	}
	n := sb.Network
	if n.Enforcement != api.SandboxEnforcementReport || !slices.Equal(n.Allow, []string{"example.com"}) || !slices.Equal(n.Deny, []string{"evil.example.com"}) ||
		n.Reported == nil || !slices.Equal(n.Reported.Allow, []string{"docs.example.com"}) || !slices.Equal(n.Reported.Deny, []string{"admin.example.com"}) {
		t.Fatalf("network = %+v, reported %+v", n, n.Reported)
	}

	f.store.destinations = []agentstore.SandboxDestination{{Host: "docs.example.com", Port: 443, Protocol: "tcp", Connections: 9},
		{Host: "admin.example.com", Port: 443, Protocol: "tcp", Connections: 2}, {Host: "8.8.8.8", Port: 3478, Protocol: "udp", Connections: 1}}
	var got api.SandboxEgressSuggestion
	if code := f.call(t, f.h.GetEgressSuggestion, pro(), http.MethodGet, "", "", sb.ID, &got); code != http.StatusOK || got.Widened || got.Incomplete ||
		len(got.Allow) != 3 || got.Destinations[0].WouldRefuse || !got.Destinations[1].WouldRefuse || !got.Destinations[2].WouldRefuse {
		t.Fatalf("suggestion = %d %+v", code, got)
	}
	f.store.traffic = []agentstore.SandboxTrafficGroup{{Host: "admin.example.com", Port: 443, Protocol: "tcp", Result: "allowed"},
		{Host: "admin.example.com", Port: 443, Protocol: "tcp", Result: "failed"}, {Host: "docs.example.com", Port: 443, Protocol: "tcp", Result: "allowed"}}
	var log api.SandboxTraffic
	if code := f.call(t, f.h.GetTraffic, pro(), http.MethodGet, "", "", sb.ID, &log); code != http.StatusOK || !log.Traffic[0].WouldRefuse ||
		log.Traffic[1].WouldRefuse || log.Traffic[2].WouldRefuse {
		t.Fatalf("traffic = %d %+v", code, log)
	}
	other := pro()
	other.ID = "33333333-3333-3333-3333-333333333333"
	if code := f.call(t, f.h.GetEgressSuggestion, other, http.MethodGet, "", "", sb.ID, nil); code != http.StatusNotFound {
		t.Fatalf("another account's read = %d", code)
	}
}

// Rules that only deny keep the enforced allow list, a credential that only
// holds request rules opens nothing, and a denied range refuses the names
// behind it.
func TestReportOnlyRulesReadLikeEnforcedOnes(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.TrafficLog, f.h.EgressAddressRules = true, true, true, true
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com", "db.example.com:5432"}}
	sb, code := f.create(t, pro(), `{"preset":"codex","network":{"mode":"web","enforcement":"report","deny":["203.0.113.0/24"]}}`)
	if code >= 300 {
		t.Fatalf("create = %d", code)
	}
	marks := func(d ...agentstore.SandboxDestination) []bool {
		t.Helper()
		f.store.destinations = d
		var got api.SandboxEgressSuggestion
		if code := f.call(t, f.h.GetEgressSuggestion, pro(), http.MethodGet, "", "", sb.ID, &got); code != http.StatusOK {
			t.Fatalf("suggestion = %d", code)
		}
		var out []bool
		for i, r := range got.Destinations {
			if !slices.Equal(r.Addresses, d[i].Addresses) {
				t.Errorf("addresses = %v", r.Addresses)
			}
			out = append(out, r.WouldRefuse)
		}
		return out
	}
	if got := marks(agentstore.SandboxDestination{Host: "db.example.com", Port: 5432, Protocol: "tcp"},
		agentstore.SandboxDestination{Host: "www.example.com", Port: 443, Protocol: "tcp", Addresses: []string{"203.0.113.9"}},
		agentstore.SandboxDestination{Host: "example.com", Port: 443, Protocol: "tcp", Addresses: []string{"8.8.8.8"}}); !slices.Equal(got, []bool{false, true, false}) {
		t.Fatalf("a deny-only report marks %v", got)
	}

	f.store.mu.Lock()
	s := &f.store.sessions[len(f.store.sessions)-1]
	s.EgressReportAllow, s.EgressReportDeny = []string{"example.com"}, nil
	s.Credentials = []api.SandboxCredentialView{{Use: api.SandboxCredentialUseRules, Hosts: []string{"api.github.com"}},
		{Env: "NPM_TOKEN", Hosts: []string{"registry.npmjs.org"}}}
	f.store.mu.Unlock()
	if got := marks(agentstore.SandboxDestination{Host: "api.github.com", Port: 443, Protocol: "tcp"},
		agentstore.SandboxDestination{Host: "registry.npmjs.org", Port: 443, Protocol: "tcp"}); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("with credentials it marks %v", got)
	}
}

func TestSuggestedAllowList(t *testing.T) {
	f := newFixture(t)
	f.h.TrafficLog = true
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	suggest := func(d ...agentstore.SandboxDestination) api.SandboxEgressSuggestion {
		t.Helper()
		f.store.destinations = d
		var got api.SandboxEgressSuggestion
		if code := f.call(t, f.h.GetEgressSuggestion, pro(), http.MethodGet, "", "", sb.ID, &got); code != http.StatusOK {
			t.Fatalf("suggestion = %d", code)
		}
		return got
	}
	at := func(host string, port int, protocol string) agentstore.SandboxDestination {
		return agentstore.SandboxDestination{Host: host, Port: port, Protocol: protocol, Connections: 1}
	}
	if got := suggest(); got.Allow == nil || len(got.Allow) != 0 || got.Destinations == nil {
		t.Fatalf("nothing reached = %+v", got)
	}
	got := suggest(at("www.example.com", 443, "tcp"), at("example.com", 80, "tcp"), at("db.example.com", 5432, "tcp"), at("8.8.8.8", 3478, "udp"),
		at("2606:4700::1", 5432, "tcp"))
	want := []string{"8.8.8.8/32:3478/udp", "[2606:4700::1/128]:5432", "db.example.com:5432", "example.com"}
	if !slices.Equal(got.Allow, want) || got.Widened || got.Incomplete {
		t.Fatalf("allow = %q, want %q (%+v)", got.Allow, want, got)
	}
	for _, rule := range got.Allow {
		if r, err := api.ParseSandboxEgressRule(rule); err != nil || r.String() != rule {
			t.Errorf("rule %q is not one a policy takes: %v", rule, err)
		}
	}
	var many []agentstore.SandboxDestination
	for i := range api.SandboxEgressRulesMax + 1 {
		many = append(many, at(fmt.Sprintf("h%d.example.com", i), 443, "tcp"))
	}
	if got = suggest(many...); !got.Widened || got.Incomplete || !slices.Equal(got.Allow, []string{"example.com"}) {
		t.Fatalf("many names of one domain = %+v", got.Allow)
	}
	for i := range many {
		many[i].Host = fmt.Sprintf("h%d.com", i)
	}
	if got = suggest(many...); !got.Incomplete || len(got.Allow) != api.SandboxEgressRulesMax {
		t.Fatalf("many domains = %d rules, incomplete %v", len(got.Allow), got.Incomplete)
	}
}
