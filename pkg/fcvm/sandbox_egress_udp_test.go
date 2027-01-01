// Whitebox `package fcvm` (matches every existing pkg/fcvm test).
//
// adr: 20261226104500 §3 — a live update replaces and cuts UDP addresses, and
// one without any leaves the set alone.
package fcvm

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

func TestPlanSandboxNetworkUDP(t *testing.T) {
	plan := func(old, next []string) (sandboxNetworkPlan, string) {
		t.Helper()
		inst := sbnWebInstance()
		var err error
		if inst.Net.SandboxRuleRanges, _, err = sandboxRuleSets(old, nil, netns.DenySet{}); err != nil {
			t.Fatal(err)
		}
		ranges, _, err := sandboxRuleSets(next, nil, netns.DenySet{})
		if err != nil {
			t.Fatal(err)
		}
		p := planSandboxNetwork(inst, next, nil, nil, ranges, nil, time.Now())
		var cmds []string
		for _, argv := range p.commands(inst.Net) {
			cmds = append(cmds, strings.Join(argv, " "))
		}
		return p, strings.Join(cmds, "\n")
	}
	const udp, tcp = "203.0.113.7/32:3478/udp", "203.0.113.7/32:3478"
	p, cmds := plan([]string{udp}, []string{tcp})
	if !slices.Equal(p.cutRanges, []rangeCut{{prefix: netip.MustParsePrefix("203.0.113.7/32"), port: 3478, udp: true}}) {
		t.Errorf("cuts %+v", p.cutRanges)
	}
	if !strings.Contains(cmds, "flush set ip faas egress_rule_udp") || strings.Contains(cmds, "add element ip faas egress_rule_udp") {
		t.Errorf("remove:\n%s", cmds)
	}
	if _, cmds = plan([]string{tcp}, []string{udp}); !strings.Contains(cmds, "add element ip faas egress_rule_udp { 203.0.113.7 . 3478 }") {
		t.Errorf("add:\n%s", cmds)
	}
	if _, cmds = plan([]string{tcp}, []string{"example.com"}); strings.Contains(cmds, "egress_rule_udp") {
		t.Errorf("a change without UDP touches a set older VMs lack:\n%s", cmds)
	}
}

func TestCutConntrackRangeUDP(t *testing.T) {
	run := &fakeInputRunner{}
	m := newTestManager(run, &fakeVMM{})
	if err := m.cutConntrackRange(context.Background(), "fc-x", rangeCut{prefix: netip.MustParsePrefix("203.0.113.7/32"), port: 3478, udp: true}); err != nil {
		t.Fatal(err)
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if len(run.commands) != 1 || !strings.Contains(strings.Join(run.commands[0], " "), "-p udp --dport 3478") {
		t.Errorf("commands %v", run.commands)
	}
}
