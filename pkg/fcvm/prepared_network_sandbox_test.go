// adr: 149 — amendment 2026-12-21: registries- and web-mode sandbox
// sessions claim prepared networks rendered for their mode.
package fcvm

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// testSandboxPreparedPool is testPreparedPool on a runner that takes nft
// input, as sandbox sessions need.
func testSandboxPreparedPool(t *testing.T, on bool) (*Manager, *fakeInputRunner, *preparedNetworkPool) {
	t.Helper()
	run := &fakeInputRunner{}
	m := newTestManager(run, &sandboxTestVMM{fakeVMM: &fakeVMM{}})
	m.SetPreparedSandboxNetworks(on)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p := &preparedNetworkPool{m: m, capacity: 2, ctx: ctx, cancel: cancel,
		notify: make(chan struct{}, 1), move: func(string, string) error { return nil },
		removed: func(netns.Config) bool { return true }}
	m.preparedNetworks = p
	t.Cleanup(func() {
		for _, e := range append(p.ready, p.retired...) {
			p.discard(e)
		}
	})
	return m, run, p
}

func TestPreparedNetworkSandboxSessionsClaimTheirModesSpare(t *testing.T) {
	for _, tc := range []struct {
		mode string
		wake func(string) SandboxWakeRequest
	}{
		{api.SandboxNetworkRegistries, registriesSandboxWake},
		{api.SandboxNetworkWeb, webSandboxWake},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			withTenantEgressGateway(t, "wg-tenant")
			m, run, p := testSandboxPreparedPool(t, true)
			// The first session misses and makes its mode the target.
			first, err := m.WakeSandbox(t.Context(), tc.wake("sbx-first"))
			if err != nil {
				t.Fatalf("WakeSandbox: %v", err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-first") })
			if p.desired == nil || p.desired.sandboxNetwork != tc.mode {
				t.Fatalf("a %s session did not become the pool's target: %+v", tc.mode, p.desired)
			}
			p.fill()
			if len(p.ready) != p.capacity {
				t.Fatalf("pool holds %d spares, want %d", len(p.ready), p.capacity)
			}
			setupBefore, teardownBefore := run.setupCount, run.teardownCount
			second, err := m.WakeSandbox(t.Context(), tc.wake("sbx-second"))
			if err != nil {
				t.Fatalf("WakeSandbox: %v", err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-second") })
			if run.setupCount != setupBefore || run.teardownCount != teardownBefore {
				t.Fatalf("the second session rebuilt its network: setup %d->%d teardown %d->%d",
					setupBefore, run.setupCount, teardownBefore, run.teardownCount)
			}
			if run.ran("flush chain ip faas prerouting") {
				t.Fatal("a sandbox claim retargeted the spare")
			}
			if len(p.ready) != p.capacity-1 || m.LeasedCount() != 2 {
				t.Fatalf("claim did not move exactly one spare: ready %d leased %d", len(p.ready), m.LeasedCount())
			}
			// The claimed namespace is the one an ordinary boot builds.
			want, got := first.Net, second.Net
			want.Instance, want.Netns, want.VethHost, want.VethPeer, want.HostIP, want.TapUID =
				got.Instance, got.Netns, got.VethHost, got.VethPeer, got.HostIP, got.TapUID
			if !preparedNetworkConfigMatches(want, got) {
				t.Fatalf("claimed network differs from an ordinary %s boot:\n got %+v\nwant %+v", tc.mode, got, want)
			}
		})
	}
}

func TestPreparedNetworkSandboxEligibility(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	reg := WakeRequest{Instance: "i", ExecutionOnly: true, sandboxID: "s", sandboxNetwork: api.SandboxNetworkRegistries, Plan: api.PlanPro}
	m, _, _ := testSandboxPreparedPool(t, true)
	if _, ok := m.preparedPolicy(t.Context(), reg); !ok {
		t.Fatal("a registries session is not eligible")
	}
	ruled := reg
	ruled.sandboxNetwork, ruled.sandboxEgressAllow = api.SandboxNetworkWeb, []string{"example.com"}
	limited := reg
	limited.sandboxNetwork, limited.sandboxUpload = api.SandboxNetworkWeb, &netns.SandboxUpload{LimitBytes: 1}
	resumed := reg
	resumed.sandboxNetwork, resumed.sandboxUpload = api.SandboxNetworkWeb, &netns.SandboxUpload{SentBytes: 1}
	none := reg
	none.sandboxNetwork = ""
	execution := WakeRequest{Instance: "i", ExecutionOnly: true, Plan: api.PlanPro}
	for name, req := range map[string]WakeRequest{"web with rule sets": ruled, "upload limit": limited, "upload so far": resumed, "no network": none, "execution": execution} {
		if _, ok := m.preparedPolicy(t.Context(), req); ok {
			t.Errorf("%s is eligible", name)
		}
	}
	off, _, _ := testSandboxPreparedPool(t, false)
	if _, ok := off.preparedPolicy(t.Context(), reg); ok {
		t.Fatal("a sandbox session is eligible with the flag off")
	}
	gateOff, _, _ := testSandboxPreparedPool(t, true)
	gateOff.dnsGatingOff = true
	if _, ok := gateOff.preparedPolicy(t.Context(), reg); ok {
		t.Fatal("a sandbox session is eligible without the DNS gate")
	}
	// A session whose upload is counted takes only a spare that counts it.
	web := reg
	web.sandboxNetwork = api.SandboxNetworkWeb
	counted := web
	counted.sandboxUpload = &netns.SandboxUpload{}
	plainPolicy, _ := m.preparedPolicy(t.Context(), web)
	countedPolicy, ok := m.preparedPolicy(t.Context(), counted)
	if !ok || plainPolicy == countedPolicy {
		t.Fatalf("counted session: eligible %v, same spare as an uncounted one %v", ok, plainPolicy == countedPolicy)
	}
	// Sandbox and application spares never satisfy each other.
	app, _ := m.preparedPolicy(t.Context(), WakeRequest{Plan: api.PlanPro})
	sbx, _ := m.preparedPolicy(t.Context(), reg)
	if app == sbx {
		t.Fatal("an application and a sandbox session share a policy")
	}
}

// With the flag off, a sandbox session leaves the pool alone: no claim and
// no change of target.
func TestPreparedNetworkSandboxFlagOffLeavesThePool(t *testing.T) {
	m, run, p := testSandboxPreparedPool(t, false)
	fillTestPreparedPool(t, m, p, 0)
	target := *p.desired
	setupBefore := run.setupCount
	if _, err := m.WakeSandbox(t.Context(), registriesSandboxWake("sbx-off")); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-off") })
	if run.setupCount == setupBefore || len(p.ready) != p.capacity || *p.desired != target {
		t.Fatal("a sandbox session used the pool with the flag off")
	}
}
