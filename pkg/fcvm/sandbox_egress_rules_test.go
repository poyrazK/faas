// adr: 20261211105334 §3 — vmmd checks port and range rules again, renders
// ranges into the VM's sets, and a live update keeps, adds and drops port
// pairs by the names behind each address and cuts removed ranges.
package fcvm

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

func TestSandboxRuleSets(t *testing.T) {
	ranges, deny, err := sandboxRuleSets([]string{"example.com", "db.example.com:5432", "203.0.113.0/24", "198.51.100.7/32:22"},
		[]string{"bad.example.com", "192.0.2.0/24"}, netns.DenySet{})
	if err != nil {
		t.Fatal(err)
	}
	want := []netns.SandboxEgressRuleRange{
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 80},
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 443},
		{Prefix: netip.MustParsePrefix("198.51.100.7/32"), Port: 22},
	}
	if !slices.Equal(ranges, want) || !slices.Equal(deny, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}) {
		t.Fatalf("ranges %v deny %v", ranges, deny)
	}
	for _, bad := range [][2][]string{
		{{"203.0.113.7:22"}, nil},
		{{"10.0.0.0/16:5432"}, nil},
		{nil, {"example.com:22"}},
		{{"mail.example.com:25"}, nil},
		{{"*.example.com"}, nil},
	} {
		if _, _, err := sandboxRuleSets(bad[0], bad[1], netns.DenySet{}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if why := ValidSandboxEgressRules([]string{"db.example.com:5432"}, nil); why != "" {
		t.Fatal(why)
	}
}

func TestPlanSandboxNetworkRulePairs(t *testing.T) {
	inst := sbnWebInstance()
	inst.webAllow = []string{"example.com", "db.example.com:5432", "git.example.com:22"}
	now := time.Now()
	until := now.Add(time.Minute)
	db, git, web := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11"), netip.MustParseAddr("192.0.2.12")
	recordSandboxGrantNames(inst, "db.example.com", []netip.Addr{db})
	recordSandboxGrantNames(inst, "git.example.com", []netip.Addr{git})
	recordSandboxGrantNames(inst, "www.example.com", []netip.Addr{web})
	inst.resolvedEgress[db], inst.resolvedEgress[git], inst.resolvedEgress[web] = until, until, until
	inst.sandboxRulePairs = map[databaseEgressKey]time.Time{{db, 5432}: until, {git, 22}: until}
	inst.Net.SandboxRuleRanges = []netns.SandboxEgressRuleRange{{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 22}}

	// db keeps 5432 and loses the web ports; git loses 22 and keeps the
	// web ports; www gains 8443; a new deny range and a dropped range cut.
	newRanges := []netns.SandboxEgressRuleRange{{Prefix: netip.MustParsePrefix("203.0.113.128/25"), Port: 22}}
	newDeny := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}
	plan := planSandboxNetwork(inst, []string{"db.example.com:5432", "git.example.com", "www.example.com", "www.example.com:8443"}, nil, nil,
		newRanges, newDeny, now)

	if !slices.Equal(plan.revoke, []netip.Addr{db}) || !slices.Equal(plan.cut, []netip.Addr{db}) {
		t.Fatalf("revoke %v cut %v, want db's web grant gone", plan.revoke, plan.cut)
	}
	if !slices.Equal(plan.dropPairs, []netns.SandboxRulePair{{Addr: git, Port: 22}}) {
		t.Fatalf("drop pairs %v", plan.dropPairs)
	}
	if len(plan.addPairs) != 1 || !plan.addPairs[databaseEgressKey{web, 8443}].Equal(until) {
		t.Fatalf("add pairs %v", plan.addPairs)
	}
	if len(plan.addResolved) != 0 {
		t.Fatalf("add resolved %v: every web name was already held", plan.addResolved)
	}
	var cuts []string
	for _, c := range plan.cutRanges {
		cuts = append(cuts, fmt.Sprintf("%s:%d", c.prefix, c.port))
	}
	if !slices.Equal(cuts, []string{"192.0.2.11/32:22", "203.0.113.0/24:22", "198.51.100.0/24:0"}) {
		t.Fatalf("cuts %v", cuts)
	}
	var cmds []string
	for _, argv := range plan.commands(inst.Net) {
		cmds = append(cmds, strings.Join(argv, " "))
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{"delete element ip faas egress_resolved { 192.0.2.10 }", "delete element ip faas egress_rule_pairs { 192.0.2.11 . 22 }",
		"add element ip faas egress_rule_pairs { 192.0.2.12 . 8443 timeout", "add element ip faas egress_rule_ranges { 203.0.113.128/25 . 22 }",
		"add element ip faas egress_rule_deny { 198.51.100.0/24 }"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
}

func TestPrefixMask(t *testing.T) {
	for in, want := range map[string]string{"203.0.113.0/24": "255.255.255.0", "198.51.100.7/32": "255.255.255.255",
		"10.0.0.0/9": "255.128.0.0", "2001:db8::/48": "ffff:ffff:ffff::"} {
		got, err := prefixMask(netip.MustParsePrefix(in))
		if err != nil || got.String() != want {
			t.Errorf("%s: %v %v, want %s", in, got, err, want)
		}
	}
}

// A web-mode session boots with its ranges in its sets, and a name only a
// domain rule with a port opens gets port pairs, not the web ports.
func TestWebSandboxPortRulesAndRanges(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	run := &fakeInputRunner{}
	m := newTestManager(run, &sandboxTestVMM{fakeVMM: &fakeVMM{}})
	req := webSandboxWake("sbx-rules")
	req.EgressAllow = []string{"203.0.113.0/24:22", "db.example.com:5432", "www.example.com"}
	req.EgressDeny = []string{"198.51.100.0/24"}
	inst, err := m.WakeSandbox(t.Context(), req)
	if err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-rules") })
	nc := inst.Net
	if !slices.Equal(nc.SandboxRuleRanges, []netns.SandboxEgressRuleRange{{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 22}}) ||
		!slices.Equal(nc.SandboxRuleDeny, []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}) {
		t.Fatalf("rule sets %+v %+v", nc.SandboxRuleRanges, nc.SandboxRuleDeny)
	}
	source := nc.HostIP
	owner := resolvedOwner(t, m, source)
	db := []netip.Addr{netip.MustParseAddr("192.0.2.40")}
	run.input = nil
	if err := m.AllowResolvedEgressNamed(t.Context(), source, owner, "db.example.com", db, time.Minute, 0); err != nil {
		t.Fatalf("port rule name refused: %v", err)
	}
	if in := string(run.input); !strings.Contains(in, "egress_rule_pairs { 192.0.2.40 . 5432") || strings.Contains(in, "egress_resolved { 192.0.2.40") {
		t.Fatalf("port rule grant:\n%s", in)
	}
	run.input = nil
	if err := m.AllowResolvedEgressNamed(t.Context(), source, owner, "www.example.com", []netip.Addr{netip.MustParseAddr("192.0.2.41")}, time.Minute, 0); err != nil ||
		!strings.Contains(string(run.input), "egress_resolved { 192.0.2.41") || strings.Contains(string(run.input), "egress_rule_pairs") {
		t.Fatalf("web rule grant (%v):\n%s", err, run.input)
	}
	err = m.AllowResolvedEgressNamed(t.Context(), source, owner, "other.org", []netip.Addr{netip.MustParseAddr("192.0.2.42")}, time.Minute, 0)
	if ResolvedEgressRefusal(err) == "" {
		t.Fatalf("a name no rule matches = %v", err)
	}
	m.mu.Lock()
	_, paired := inst.sandboxRulePairs[databaseEgressKey{db[0], 5432}]
	m.mu.Unlock()
	if !paired {
		t.Fatal("the pair is not recorded")
	}
}

func TestWebSandboxRefusesABadRangeAtBoot(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	m := newTestManager(&fakeInputRunner{}, &sandboxTestVMM{fakeVMM: &fakeVMM{}})
	req := webSandboxWake("sbx-badrange")
	req.EgressAllow = []string{"10.0.0.0/16:5432"}
	if _, err := m.WakeSandbox(t.Context(), req); err == nil || !strings.Contains(err.Error(), "cannot be opened") {
		t.Fatalf("WakeSandbox = %v, want the range refused", err)
	}
}

// A name only a port rule held gets the web ports when a web rule now
// opens it, without the guest resolving it again.
func TestPlanSandboxNetworkPortNameBecomesWeb(t *testing.T) {
	inst := sbnWebInstance()
	inst.webAllow = []string{"db.example.com:5432"}
	now := time.Now()
	until := now.Add(time.Minute)
	db := netip.MustParseAddr("192.0.2.10")
	recordSandboxGrantNames(inst, "db.example.com", []netip.Addr{db})
	inst.sandboxRulePairs = map[databaseEgressKey]time.Time{{db, 5432}: until}
	plan := planSandboxNetwork(inst, []string{"db.example.com"}, nil, nil, nil, nil, now)
	if !plan.addResolved[db].Equal(until) || !slices.Equal(plan.dropPairs, []netns.SandboxRulePair{{Addr: db, Port: 5432}}) {
		t.Fatalf("add resolved %v drop pairs %v", plan.addResolved, plan.dropPairs)
	}
}
