// adr: 20261224160000 — an allowlist Run boots with a web-mode session's
// network and its own names as the policy; a Run without names keeps none.
package fcvm

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/netns"
)

func allowlistRunWake(instance string, allow ...string) ExecutionWakeRequest {
	return ExecutionWakeRequest{Instance: instance, AccountID: "acct", Plan: api.PlanHobby,
		Runtime: string(api.ExecutionRuntimeNode22), KernelKey: "kernel/test", BaseKey: "base/test", LayerKey: "layer/test",
		VcpuCount: 1, MemSizeMiB: 128, CPUMillicores: 250, EgressAllow: allow}
}

func TestAllowlistRunReachesOnlyItsNames(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	run := &fakeInputRunner{}
	vmm := &fakeVMM{}
	m := newTestManager(run, vmm)
	inst, err := m.WakeExecution(t.Context(), allowlistRunWake("run-net", "api.example.com"))
	if err != nil {
		t.Fatalf("WakeExecution: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "run-net") })
	nc := inst.Net
	if inst.Lease.Networkless || !nc.SandboxWeb || !nc.DNSGated || !slices.Equal(nc.EgressPorts, []uint16{80, 443}) ||
		nc.DatabaseEgress || nc.GuestMAC != netns.SandboxGuestMAC {
		t.Fatalf("network = %+v (networkless %t); want web egress", nc, inst.Lease.Networkless)
	}
	vmm.mu.Lock()
	spec := vmm.coldBootSpecs[len(vmm.coldBootSpecs)-1]
	vmm.mu.Unlock()
	if spec.Networkless || spec.Tap == "" || spec.ServiceDiscoveryIP == "" || !spec.ExecutionGuest {
		t.Fatalf("cold boot spec = %+v; want an execution guest with a tap and a resolver", spec)
	}

	owner := resolvedOwner(t, m, nc.HostIP)
	grant := func(name string) error {
		return m.AllowResolvedEgressNamed(t.Context(), nc.HostIP, owner, name, []netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0)
	}
	before := run.inputRuns
	for _, name := range []string{"example.com", "attacker.net", "api.example.com.attacker.net"} {
		if err := grant(name); ResolvedEgressRefusal(err) == "" || run.inputRuns != before {
			t.Fatalf("%s: %v (runs %d); want the policy's refusal", name, err, run.inputRuns-before)
		}
	}
	if err := grant("api.example.com"); err != nil || run.inputRuns != before+1 {
		t.Fatalf("the named host was not opened: %v (runs %d)", err, run.inputRuns-before)
	}

	// The guest is told the network its VM has, or nothing runs.
	req := executionproto.RequestFromResolvedExecution("run-net", api.ResolvedExecutionRequest{Runtime: api.ExecutionRuntimeNode22, Source: "return 1",
		Input: []byte("null"), Limits: api.ResolvedExecutionLimits{TimeoutMS: 1000, MaxOutputBytes: 1 << 10}})
	if _, err := m.ExecuteExecution(t.Context(), "run-net", req); err == nil {
		t.Fatal("a request for no network ran in a networked VM")
	}
}

func TestAllowlistRunIsRefused(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	m := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	snapshot := allowlistRunWake("run-snap", "api.example.com")
	snapshot.Snapshot = &Snapshot{Networkless: true}
	networked := allowlistRunWake("run-plain")
	networked.Snapshot = &Snapshot{Networkless: false}
	free := allowlistRunWake("run-free", "api.example.com")
	free.Plan = api.PlanFree
	for name, req := range map[string]ExecutionWakeRequest{
		"networkless snapshot with names":  snapshot,
		"networked snapshot without names": networked,
		"bad name":                         allowlistRunWake("run-bad", "10.0.0.1"),
		"not ordered":                      allowlistRunWake("run-order", "b.example.com", "a.example.com"),
	} {
		if _, err := m.WakeExecution(t.Context(), req); err == nil {
			t.Errorf("%s: the wake was admitted", name)
		}
	}
	withTenantEgressGateway(t, "")
	if _, err := m.WakeExecution(t.Context(), allowlistRunWake("run-gw", "api.example.com")); err == nil {
		t.Error("an allowlist Run booted on a node without a tenant egress route")
	}
	// Free's distinct-domain budget is zero: even its named host stays shut.
	withTenantEgressGateway(t, "wg-tenant")
	inst, err := m.WakeExecution(t.Context(), free)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "run-free") })
	if err := m.AllowResolvedEgressNamed(t.Context(), inst.Net.HostIP, resolvedOwner(t, m, inst.Net.HostIP), "api.example.com",
		[]netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0); ResolvedEgressRefusal(err) == "" {
		t.Errorf("a Free Run reached a host: %v", err)
	}
}

// Amendment 1: two Runs restored from one networked template each get a
// namespace of their own with their own names.
func TestAllowlistRunsRestoreOneTemplateWithTheirOwnNames(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	vmm := &fakeVMM{}
	m := newTestManager(&fakeInputRunner{}, vmm)
	insts := map[string]*Instance{}
	for id, name := range map[string]string{"run-a": "a.example.com", "run-b": "b.example.com"} {
		req := allowlistRunWake(id, name)
		req.Snapshot = &Snapshot{StorageKey: "snap/x/mem", VMStateStorageKey: "snap/x/vmstate", FCVersion: testFCVersion}
		inst, err := m.WakeExecution(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
		if inst.Method != WakeRestore || inst.Lease.Networkless || !inst.Net.SandboxWeb || !inst.Net.DNSGated {
			t.Fatalf("%s: method %s, network %+v; want a restore with web egress", id, inst.Method, inst.Net)
		}
		insts[id] = inst
	}
	for _, spec := range vmm.restoreSpecs {
		if spec.Networkless || spec.Tap == "" || !spec.SkipReady {
			t.Fatalf("restore spec = %+v; want a tap", spec)
		}
	}
	if insts["run-a"].Net.HostIP == insts["run-b"].Net.HostIP {
		t.Fatal("two restores share an address")
	}
	for id, tc := range map[string]struct{ own, other string }{"run-a": {"a.example.com", "b.example.com"}, "run-b": {"b.example.com", "a.example.com"}} {
		ip := insts[id].Net.HostIP
		grant := func(name string) error {
			return m.AllowResolvedEgressNamed(t.Context(), ip, resolvedOwner(t, m, ip), name, []netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0)
		}
		if err := grant(tc.other); ResolvedEgressRefusal(err) == "" {
			t.Errorf("%s reached %s: %v", id, tc.other, err)
		}
		if err := grant(tc.own); err != nil {
			t.Errorf("%s could not reach its own name: %v", id, err)
		}
	}
}

func TestAgentGatewayCarriesAllowlistRuns(t *testing.T) {
	for _, tc := range []struct {
		req  WakeRequest
		want bool
	}{
		{WakeRequest{ExecutionOnly: true, sandboxNetwork: api.SandboxNetworkWeb}, true},
		{WakeRequest{ExecutionOnly: true, sandboxID: "s", sandboxNetwork: api.SandboxNetworkRegistries}, true},
		{WakeRequest{ExecutionOnly: true}, false},
		{WakeRequest{}, false},
	} {
		if got := agentEgressVM(tc.req); got != tc.want {
			t.Errorf("agentEgressVM(%+v) = %t", tc.req, got)
		}
	}
	if agentEgressSession("", "run-1") != "run-1" || agentEgressSession("s", "vm") != "s" {
		t.Error("the gateway registration does not name the Run or the session")
	}
}
