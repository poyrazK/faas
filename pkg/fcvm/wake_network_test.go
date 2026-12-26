// adr: 009 — each wake builds its own netns around the identical inner network world.
package fcvm

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// joiningFakeVMM is fakeVMM plus the JailerVMM contract the overlap relies
// on: the VMM joins the wake network before the step that enters it.
type joiningFakeVMM struct {
	*fakeVMM
	restoreSawNetwork atomic.Bool
	bootSawNetwork    atomic.Bool
}

func (*joiningFakeVMM) joinsWakeNetwork() {}

func (v *joiningFakeVMM) Restore(ctx context.Context, l Lease, spec RestoreSpec) error {
	if _, _, err := awaitWakeNetwork(ctx); err != nil {
		return err
	}
	v.restoreSawNetwork.Store(true)
	return v.fakeVMM.Restore(ctx, l, spec)
}

func (v *joiningFakeVMM) Boot(ctx context.Context, l Lease, cfg VMConfig, healthcheckPath string) error {
	if _, _, err := awaitWakeNetwork(ctx); err != nil {
		return err
	}
	v.bootSawNetwork.Store(true)
	return v.fakeVMM.Boot(ctx, l, cfg, healthcheckPath)
}

func restoreWakeRequest(id string) WakeRequest {
	return WakeRequest{
		Instance: id, BaseKey: "/b.ext4", LayerKey: "/l.ext4", VcpuCount: 2, MemSizeMiB: 128, Plan: api.PlanHobby,
		Snapshot: &Snapshot{FCVersion: testFCVersion, StorageKey: "snap/" + id + "/mem", VMStatePath: "/snap/" + id + "/state"},
	}
}

func TestWakeOverlappedNetworkIsReadyBeforeRestoreProceeds(t *testing.T) {
	run := &fakeRunner{}
	vmm := &joiningFakeVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(run, vmm)

	inst, err := m.Wake(context.Background(), restoreWakeRequest("i1"))
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if inst.Method != WakeRestore {
		t.Fatalf("method = %s, want restore", inst.Method)
	}
	if !vmm.restoreSawNetwork.Load() {
		t.Fatal("restore did not join the overlapped wake network")
	}
	if !run.ran("netns add fc-i1") {
		t.Fatal("wake network was never built")
	}
}

// A failed namespace build must surface as a network failure and must not
// trigger the restore→cold-boot fallback, which needs the same namespace.
func TestWakeOverlappedNetworkFailureSkipsColdBootFallbackAndLeaksNothing(t *testing.T) {
	run := &fakeRunner{failOn: "tuntap add tap0"}
	vmm := &joiningFakeVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(run, vmm)

	_, err := m.Wake(context.Background(), restoreWakeRequest("i1"))
	if err == nil {
		t.Fatal("Wake succeeded with a failing network build")
	}
	if !strings.Contains(err.Error(), "network setup") {
		t.Fatalf("err = %v, want a network setup failure", err)
	}
	if vmm.bootSawNetwork.Load() || vmm.bootCount != 0 {
		t.Fatal("a failed wake network fell back to a cold boot")
	}
	if m.LeasedCount() != 0 {
		t.Fatalf("leased = %d, want 0 after a failed overlapped network", m.LeasedCount())
	}
	if !run.ran("netns del fc-i1") {
		t.Fatal("teardown did not delete the half-built namespace")
	}
}

// A VMM that does not join keeps the serial order its tests rely on.
func TestWakeNonJoiningVMMBuildsNetworkFirst(t *testing.T) {
	run := &fakeRunner{}
	vmm := &fakeVMM{}
	m := newTestManager(run, vmm)
	if _, err := m.Wake(context.Background(), restoreWakeRequest("i1")); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if !run.ran("netns add fc-i1") {
		t.Fatal("serial wake did not build the network")
	}
}

// agentWakeRequest is a restore whose VM leaves through the agent tunnel.
func agentWakeRequest(id string) WakeRequest {
	req := restoreWakeRequest(id)
	req.AccountID, req.sandboxID, req.sandboxNetwork = "acct", "sb-"+id, api.SandboxNetworkWeb
	return req
}

var errRender = errors.New("nft")

// tunnelGate holds the tunnel's handshake check until the namespace build
// has started, so it answers only a wake that runs both at once.
type tunnelGate struct {
	*agentProbe
	run *fakeRunner
}

func (g *tunnelGate) RunCapture(ctx context.Context, argv []string) ([]byte, error) {
	for deadline := time.Now().Add(5 * time.Second); argv[0] == "wg" && !g.run.ran("netns add"); {
		if time.Now().After(deadline) {
			return nil, errors.New("the tunnel check ran before the namespace build")
		}
		time.Sleep(time.Millisecond)
	}
	return g.agentProbe.RunCapture(ctx, argv)
}

// rulesFakeVMM notes the agent rules in force once the VMM may start.
type rulesFakeVMM struct {
	*joiningFakeVMM
	rules []netns.AgentEgressRule
}

func (v *rulesFakeVMM) Restore(ctx context.Context, l Lease, spec RestoreSpec) error {
	if _, _, err := awaitWakeNetwork(ctx); err != nil {
		return err
	}
	v.rules = netns.ActiveHostPolicyForRender().AgentEgressRules
	return v.joiningFakeVMM.Restore(ctx, l, spec)
}

// adr: 20261117185346 §3 — the tunnel's checks and rules run beside the
// namespace build, and are in force before the VMM starts.
func TestWakeInstallsAgentEgressBesideTheNetworkBeforeTheVMMStarts(t *testing.T) {
	m, runner, probe, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	vmm := &rulesFakeVMM{joiningFakeVMM: &joiningFakeVMM{fakeVMM: &fakeVMM{}}}
	m.vmm = vmm
	m.WithCaptureRunner(&tunnelGate{agentProbe: probe, run: runner})
	inst, err := m.Wake(t.Context(), agentWakeRequest("i1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(vmm.rules) != 1 || vmm.rules[0].PerVMHostIP != inst.Lease.HostIP || vmm.rules[0].AgentIP.String() != "10.78.8.2" {
		t.Fatalf("rules when the VMM started = %+v", vmm.rules)
	}
	if inst.agentEgressIP.String() != "10.78.8.2" {
		t.Fatalf("woken VM's address = %v", inst.agentEgressIP)
	}
}

// adr: 20261117185346 §3 — a refused tunnel starts no VM, keeps its own
// error and leaves no address, rule or lease behind.
func TestWakeRefusedAgentEgressStartsNoVM(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*agentProbe, *fakeHostRenderer, *WakeRequest)
		want   error
	}{
		{"stale tunnel", func(p *agentProbe, _ *fakeHostRenderer, _ *WakeRequest) { p.handshakes = "gwkey=\t0\n" }, errAgentEgressUnavailable},
		{"failed render", func(_ *agentProbe, r *fakeHostRenderer, _ *WakeRequest) { r.renderErr = errRender }, errRender},
		{"no dedicated gateway", func(_ *agentProbe, _ *fakeHostRenderer, r *WakeRequest) {
			r.sandboxDedicatedEgress = netip.MustParseAddr("192.0.2.1")
		}, ErrDedicatedEgressUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, runner, probe, renderer, _ := agentEgressTestManager(t, "10.78.8.0/22")
			vmm := &joiningFakeVMM{fakeVMM: &fakeVMM{}}
			m.vmm = vmm
			req := agentWakeRequest("i1")
			tc.mutate(probe, renderer, &req)
			_, err := m.Wake(t.Context(), req)
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "network setup") {
				t.Fatalf("err = %v, want %v as the tunnel's own", err, tc.want)
			}
			if vmm.restoreSawNetwork.Load() || vmm.bootSawNetwork.Load() {
				t.Fatal("a VM started without its tunnel")
			}
			if m.LeasedCount() != 0 || !runner.ran("netns del fc-i1") {
				t.Fatalf("leased = %d, commands = %v", m.LeasedCount(), runner.commands)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if len(m.agentEgress.starting) != 0 || len(m.agentEgress.addrs) != 0 {
				t.Fatalf("kept rules %v, addresses %v", m.agentEgress.starting, m.agentEgress.addrs)
			}
		})
	}
}

// adr: 20261117185346 §3 — a boot that fails for another reason undoes the
// tunnel's part after it has ended.
func TestWakeFailedNetworkUndoesAgentEgress(t *testing.T) {
	m, runner, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	runner.failOn = "tuntap add tap0"
	m.vmm = &joiningFakeVMM{fakeVMM: &fakeVMM{}}
	if _, err := m.Wake(t.Context(), agentWakeRequest("i1")); err == nil || !strings.Contains(err.Error(), "network setup") {
		t.Fatalf("err = %v, want a network setup failure", err)
	}
	if rules := netns.ActiveHostPolicyForRender().AgentEgressRules; len(rules) != 0 {
		t.Fatalf("rules after a failed boot = %+v", rules)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.agentEgress.starting) != 0 || len(m.agentEgress.addrs) != 0 {
		t.Fatalf("kept rules %v, addresses %v", m.agentEgress.starting, m.agentEgress.addrs)
	}
}
