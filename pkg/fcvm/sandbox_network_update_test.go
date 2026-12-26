// adr: 20261210094342 §4 — a live network update revokes only addresses no
// allowed name holds, cuts their flows and those of changed credential hosts,
// lets deny win, keeps registries grants and overflowing addresses, and
// refuses every update after one failed part way, and answers a revision
// it already applied without redoing it.
package fcvm

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/netns"
)

func sbnWebInstance() *Instance {
	return &Instance{Net: netns.Config{SandboxWeb: true}, resolvedEgress: map[netip.Addr]time.Time{}}
}

func sbnGrant(inst *Instance, name string, addrs ...string) {
	var as []netip.Addr
	for _, a := range addrs {
		ip := netip.MustParseAddr(a)
		as = append(as, ip)
		inst.resolvedEgress[ip] = time.Now().Add(time.Minute)
	}
	recordSandboxGrantNames(inst, name, as)
}

func sbnAddrs(ss ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestPlanSandboxNetworkRevokesOnlyAddressesNoAllowedNameHolds(t *testing.T) {
	inst := sbnWebInstance()
	sbnGrant(inst, "github.com", "192.0.2.1")
	sbnGrant(inst, "evil.example", "192.0.2.2")
	// A CDN edge shared by an allowed and a refused name stays.
	sbnGrant(inst, "pypi.org", "192.0.2.3")
	sbnGrant(inst, "cdn.evil.example", "192.0.2.3")

	plan := planSandboxNetwork(inst, []string{"github.com", "pypi.org"}, nil, nil, nil, nil, time.Now())

	if want := sbnAddrs("192.0.2.2"); !slices.Equal(plan.revoke, want) || !slices.Equal(plan.cut, want) {
		t.Fatalf("revoke %v cut %v, want %v for both", plan.revoke, plan.cut, want)
	}
	if !slices.Equal(inst.webAllow, []string{"github.com", "pypi.org"}) {
		t.Fatalf("policy not swapped: %v", inst.webAllow)
	}
	if _, ok := inst.sandboxGrantNames[netip.MustParseAddr("192.0.2.3")]["cdn.evil.example"]; ok {
		t.Fatal("a refused name stayed recorded on a kept address")
	}
}

func TestPlanSandboxNetworkDenyWins(t *testing.T) {
	inst := sbnWebInstance()
	sbnGrant(inst, "api.github.com", "192.0.2.1")
	plan := planSandboxNetwork(inst, nil, []string{"api.github.com"}, nil, nil, nil, time.Now())
	if !slices.Equal(plan.revoke, sbnAddrs("192.0.2.1")) {
		t.Fatalf("denied name not revoked: %v", plan.revoke)
	}
}

func TestPlanSandboxNetworkWideningRevokesNothing(t *testing.T) {
	inst := sbnWebInstance()
	inst.webAllow = []string{"github.com"}
	sbnGrant(inst, "github.com", "192.0.2.1")
	plan := planSandboxNetwork(inst, []string{"github.com", "pypi.org"}, nil, nil, nil, nil, time.Now())
	if len(plan.revoke)+len(plan.cut) != 0 {
		t.Fatalf("widening revoked %v cut %v", plan.revoke, plan.cut)
	}
}

func TestPlanSandboxNetworkCutsChangedCredentialHosts(t *testing.T) {
	inst := sbnWebInstance()
	sbnGrant(inst, "api.github.com", "192.0.2.1")
	sbnGrant(inst, "pypi.org", "192.0.2.2")
	plan := planSandboxNetwork(inst, nil, nil, []string{"*.github.com"}, nil, nil, time.Now())
	if len(plan.revoke) != 0 {
		t.Fatalf("an allowed credential host was revoked: %v", plan.revoke)
	}
	if !slices.Equal(plan.cut, sbnAddrs("192.0.2.1")) {
		t.Fatalf("cut %v, want the old credential's host only", plan.cut)
	}
}

// adr: 20261226014200 §2 — a connection opened before its host had a rule
// is cut wherever it may be hidden: behind a port 443 rule, among names not
// kept, or in grants from before a vmmd restart.
func TestPlanSandboxNetworkCutsNewlyRuledHosts(t *testing.T) {
	now := time.Now()
	hosts := []string{"api.example.com"}
	inst := sbnWebInstance()
	pair := netip.MustParseAddr("192.0.2.1")
	recordSandboxGrantNames(inst, "api.example.com", []netip.Addr{pair})
	inst.sandboxRulePairs = map[databaseEgressKey]time.Time{{pair, 443}: now.Add(time.Minute)}
	if plan := planSandboxNetwork(inst, []string{"api.example.com:443"}, nil, hosts, nil, nil, now); !slices.Equal(plan.cut, sbnAddrs("192.0.2.1")) {
		t.Errorf("port rule: cut %v", plan.cut)
	}

	inst = sbnWebInstance()
	sbnGrant(inst, sandboxGrantNamesOverflow, "192.0.2.2")
	if plan := planSandboxNetwork(inst, nil, nil, hosts, nil, nil, now); !slices.Equal(plan.cut, sbnAddrs("192.0.2.2")) {
		t.Errorf("overflowed names: cut %v", plan.cut)
	}

	inst = sbnWebInstance()
	inst.sandboxGrantNamesUnknown = true
	inst.resolvedEgress[netip.MustParseAddr("192.0.2.3")] = now.Add(time.Minute)
	if plan := planSandboxNetwork(inst, nil, nil, hosts, nil, nil, now); !slices.Equal(plan.cut, sbnAddrs("192.0.2.3")) {
		t.Errorf("unnamed grants: cut %v", plan.cut)
	}
}

func TestPlanSandboxNetworkSkipsExpiredAddresses(t *testing.T) {
	inst := sbnWebInstance()
	sbnGrant(inst, "evil.example", "192.0.2.2")
	delete(inst.resolvedEgress, netip.MustParseAddr("192.0.2.2"))
	plan := planSandboxNetwork(inst, []string{"github.com"}, nil, nil, nil, nil, time.Now())
	if len(plan.revoke)+len(plan.cut) != 0 {
		t.Fatalf("an expired address was revoked or cut: %v %v", plan.revoke, plan.cut)
	}
}

func TestPlanSandboxNetworkRegistriesKeepsGrants(t *testing.T) {
	inst := &Instance{Net: netns.Config{SandboxRegistries: true}, resolvedEgress: map[netip.Addr]time.Time{}}
	sbnGrant(inst, "github.com", "192.0.2.1")
	plan := planSandboxNetwork(inst, nil, nil, []string{"github.com"}, nil, nil, time.Now())
	if len(plan.revoke) != 0 || !slices.Equal(plan.cut, sbnAddrs("192.0.2.1")) {
		t.Fatalf("registries mode: revoke %v cut %v", plan.revoke, plan.cut)
	}
}

func TestRecordSandboxGrantNamesOverflowKeepsAddress(t *testing.T) {
	inst := sbnWebInstance()
	for i := 0; i <= sandboxGrantNamesPerAddr; i++ {
		sbnGrant(inst, "n"+string(rune('a'+i%26))+string(rune('a'+i/26))+".example", "192.0.2.9")
	}
	plan := planSandboxNetwork(inst, []string{"github.com"}, nil, nil, nil, nil, time.Now())
	if len(plan.revoke) != 0 {
		t.Fatalf("an address with more names than kept was revoked: %v", plan.revoke)
	}
}

func TestSameBroker(t *testing.T) {
	a := &agentproxy.BrokerSpec{CACertPEM: "a"}
	switch {
	case !sameBroker(nil, nil):
		t.Fatal("nil and nil differ")
	case sameBroker(a, nil), sameBroker(nil, a):
		t.Fatal("a broker and none are the same")
	case !sameBroker(a, &agentproxy.BrokerSpec{CACertPEM: "a"}):
		t.Fatal("one CA is two sets")
	case sameBroker(a, &agentproxy.BrokerSpec{CACertPEM: "b"}):
		t.Fatal("two CAs are one set")
	}
}

func TestUpdateSandboxNetworkRefusedAfterAPartialFailure(t *testing.T) {
	inst := sbnWebInstance()
	inst.SandboxID = "sb_1"
	m := &Manager{live: map[string]*Instance{"i": inst}}
	// A refused request changes nothing, so the VM stays updatable.
	inst.Net.SandboxWeb = false
	if err := m.UpdateSandboxNetwork(context.Background(), "i", SandboxNetworkUpdate{Revision: 1, EgressAllow: []string{"github.com"}}); err == nil {
		t.Fatal("a domain policy on a session without web mode applied")
	}
	if inst.sandboxNetworkBroken {
		t.Fatal("a refused update marked the VM broken")
	}
	inst.Net.SandboxWeb = true
	inst.sandboxNetworkBroken = true
	err := m.UpdateSandboxNetwork(context.Background(), "i", SandboxNetworkUpdate{Revision: 2, EgressAllow: []string{"github.com"}})
	if err == nil || !strings.Contains(err.Error(), "failed part way") {
		t.Fatalf("update after a partial failure = %v", err)
	}
	if inst.webAllow != nil {
		t.Fatal("a refused update changed the policy")
	}
}

func TestUpdateSandboxNetworkAppliedRevisionIsAnsweredAgain(t *testing.T) {
	inst := sbnWebInstance()
	inst.SandboxID = "sb_1"
	inst.sandboxNetworkRevision = 5
	m := &Manager{live: map[string]*Instance{"i": inst}}
	// Resent after a stream reattach: already applied, nothing redone.
	if err := m.UpdateSandboxNetwork(context.Background(), "i", SandboxNetworkUpdate{Revision: 5, EgressAllow: []string{"github.com"}}); err != nil {
		t.Fatal(err)
	}
	if inst.webAllow != nil {
		t.Fatal("an applied revision was applied again")
	}
	if err := m.UpdateSandboxNetwork(context.Background(), "i", SandboxNetworkUpdate{Revision: 6, EgressAllow: []string{"github.com"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(inst.webAllow, []string{"github.com"}) || inst.sandboxNetworkRevision != 6 {
		t.Fatalf("revision 6 = allow %v, revision %d", inst.webAllow, inst.sandboxNetworkRevision)
	}
}
