package sched_test

// adr: 20261128180407 amendment 2 §5 — schedd captures each listed shape on
// each agent-pool node whose slot is empty (a base shape only on the nodes
// that stage the base), as a platform capture under its own reservation; the
// first session of that shape restores it, and a browser shape only a browser
// session (ADR-20261116182615 §2); a pass with
// every slot filled captures nothing; a base this schedd does not enable is
// skipped; and nothing is prewarmed with warm snapshots off.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestParseSandboxPrewarm(t *testing.T) {
	got, err := sched.ParseSandboxPrewarm(" agent:1024:1:registries , ubuntu:2048:2:none,")
	if err != nil || len(got) != 2 || got[0] != (sched.SandboxPrewarmShape{RAMMB: 1024, VCPU: 1, Network: "registries"}) ||
		got[1] != (sched.SandboxPrewarmShape{Base: "ubuntu", RAMMB: 2048, VCPU: 2, Network: "none"}) {
		t.Fatalf("parse = %+v, %v", got, err)
	}
	got, err = sched.ParseSandboxPrewarm("browser:2048:2:web")
	if err != nil || len(got) != 1 || got[0] != (sched.SandboxPrewarmShape{Browser: true, RAMMB: 2048, VCPU: 2, Network: "web"}) {
		t.Fatalf("parse browser = %+v, %v", got, err)
	}
	got, err = sched.ParseSandboxPrewarm("docker:1024:2:registries")
	if err != nil || len(got) != 1 || got[0] != (sched.SandboxPrewarmShape{Docker: true, RAMMB: 1024, VCPU: 2, Network: "registries"}) {
		t.Fatalf("parse docker = %+v, %v", got, err)
	}
	for _, bad := range []string{"agent:1024:1", "agent:1000:1:none", "agent:1024:0:none", "agent:1024:1:open", "agent:x:1:none",
		"agent:1024:9:none", "agent:32768:1:none", "browser:512:1:web", "docker:512:1:web"} {
		if _, err := sched.ParseSandboxPrewarm(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func prewarmFixture(t *testing.T, snapshots bool, prewarm []sched.SandboxPrewarmShape) (*sched.AgentRunner, *snapRouter, *sched.NodeLedger) {
	t.Helper()
	ctx := context.Background()
	store := state.NewMemStore()
	for _, name := range []string{"compute-1", "agents-1", "agents-2"} {
		if _, err := store.UpsertComputeNode(ctx, state.ComputeNode{Name: name, TargetURL: "tcp://" + name + ":50051",
			VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true}); err != nil {
			t.Fatal(err)
		}
	}
	ledger := sched.NewNodeLedger()
	engine, err := sched.NewEngine(ctx, store, ledger, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	router := &snapRouter{agentRouter: &agentRouter{ledger: ledger}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
		SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1", "agents-2"}, SandboxSnapshots: snapshots,
		SandboxBases: map[string]string{"ubuntu": "base/runner-sandbox-ubuntu-amd64.ext4"}, SandboxBaseNodes: []string{"agents-1"},
		SandboxPrewarm: prewarm})
	if err != nil {
		t.Fatal(err)
	}
	return runner, router, ledger
}

func TestSandboxPrewarm(t *testing.T) {
	shapes := []sched.SandboxPrewarmShape{
		{RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries},
		{Base: "ubuntu", RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries},
		{Base: "fedora", RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries},
	}
	runner, router, ledger := prewarmFixture(t, true, shapes)
	ctx := context.Background()
	if n := runner.PrewarmSandboxesOnce(ctx); n != 3 {
		t.Fatalf("captured %d, want the agent shape on 2 pool nodes and ubuntu on the 1 that stages it", n)
	}
	caps := router.captures()
	bases, nodes := map[string]int{}, map[string]bool{}
	for i, c := range caps {
		if c.namespace != "sandbox-preset" || c.spec.AccountID != "00000000-0000-0000-0000-000000000000" || c.spec.ImageKey != "" ||
			c.spec.LayerKey != "base/sandbox-layer-v1-amd64.ext4" || c.spec.MemSizeMiB != 1024 || c.spec.CPUMillicores != 1000 || !router.resident[i] {
			t.Fatalf("capture %d = %+v resident %v", i, c, router.resident[i])
		}
		nodes[c.node] = true
		bases[c.spec.BaseKey]++
		if ledger.ResidentFor(c.spec.Instance) {
			t.Fatalf("capture %d kept its reservation", i)
		}
	}
	if bases["base/agent-base.ext4"] != 2 || bases["base/runner-sandbox-ubuntu-amd64.ext4"] != 1 || len(nodes) != 2 {
		t.Fatalf("captured bases %v on nodes %v", bases, nodes)
	}
	if n := runner.PrewarmSandboxesOnce(ctx); n != 0 || len(router.captures()) != 3 {
		t.Fatalf("a second pass captured %d", n)
	}

	// The first session of a prewarmed shape restores, on either node.
	for _, base := range []string{"", "ubuntu"} {
		a := sandboxAdmission()
		a.Base = base
		if err := runner.RunSandbox(ctx, a, nil, sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { return nil }},
			make(chan sched.SandboxControl)); err != nil {
			t.Fatal(err)
		}
		if s := router.lastSpec(); s.Snapshot == nil {
			t.Fatalf("base %q: the first session cold-booted", base)
		}
	}
}

// A listed browser shape is captured apart from the plain shape of the same
// machine, and each kind of session restores its own.
func TestSandboxPrewarmBrowser(t *testing.T) {
	plain := sched.SandboxPrewarmShape{RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries}
	browser := plain
	browser.Browser = true
	runner, router, _ := prewarmFixture(t, true, []sched.SandboxPrewarmShape{plain, browser})
	ctx := context.Background()
	if n := runner.PrewarmSandboxesOnce(ctx); n != 4 {
		t.Fatalf("captured %d, want both shapes on 2 pool nodes", n)
	}
	instances, ids, browsers, capturedBrowser := map[string]bool{}, map[string]bool{}, 0, map[string]bool{}
	for _, c := range router.captures() {
		instances[c.spec.Instance], ids[c.captureID] = true, true
		capturedBrowser["snap/"+c.namespace+"/captures/"+c.captureID+"/v2/mem"] = c.spec.Browser
		if c.spec.Browser {
			browsers++
		}
	}
	if browsers != 2 || len(instances) != 2 || len(ids) != 4 {
		t.Fatalf("%d browser captures, instances %v, capture IDs %v", browsers, instances, ids)
	}
	for _, want := range []bool{true, false} {
		a := sandboxAdmission()
		a.Browser = want
		if err := runner.RunSandbox(ctx, a, nil, sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { return nil }},
			make(chan sched.SandboxControl)); err != nil {
			t.Fatal(err)
		}
		s := router.lastSpec()
		if s.Snapshot == nil {
			t.Fatalf("browser %v: the first session cold-booted", want)
		}
		if got := capturedBrowser[s.Snapshot.StorageKey]; got != want {
			t.Fatalf("browser %v session restored a snapshot captured with browser %v", want, got)
		}
	}
}

// A capture runs only while the node's admitted RAM, the capture included,
// stays within SandboxPrewarmMaxResidencyPct of its ceiling.
func TestSandboxPrewarmHeadroom(t *testing.T) {
	ceiling := 10_000
	limit := ceiling * api.SandboxPrewarmMaxResidencyPct / 100
	for _, tc := range []struct {
		resident, ceiling, ram int
		want                   bool
	}{
		{0, ceiling, 1024, true},
		{limit - api.BillableRAMMB(1024), ceiling, 1024, true},
		{limit - api.BillableRAMMB(1024) + 1, ceiling, 1024, false},
		{0, 0, 512, false},
	} {
		if got := sched.PrewarmHasHeadroom(tc.resident, tc.ceiling, tc.ram); got != tc.want {
			t.Errorf("headroom(%d resident, %d ceiling, %d MB) = %v", tc.resident, tc.ceiling, tc.ram, got)
		}
	}
}

func TestSandboxPrewarmOffWithoutSnapshots(t *testing.T) {
	runner, router, _ := prewarmFixture(t, false, []sched.SandboxPrewarmShape{{RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkNone}})
	if n := runner.PrewarmSandboxesOnce(context.Background()); n != 0 || len(router.captures()) != 0 {
		t.Fatalf("prewarmed %d with warm snapshots off", n)
	}
}

// TestSandboxCaptureTimeoutCoversTheDesktopPrewarm: a desktop's warm capture
// gets a budget past its 120 s prewarm, 30 s cache drop, boot and memory
// write (ADR-20261124075005 amendment 5); other shapes keep 3 minutes.
func TestSandboxCaptureTimeoutCoversTheDesktopPrewarm(t *testing.T) {
	for _, tc := range []struct {
		base string
		want time.Duration
	}{
		{storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64"), 6 * time.Minute},
		{storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64"), 3 * time.Minute},
		{"", 3 * time.Minute},
	} {
		if got := sched.SandboxCaptureTimeout(sched.SandboxSpec{BaseKey: tc.base}); got != tc.want {
			t.Errorf("base %q: capture timeout %s, want %s", tc.base, got, tc.want)
		}
	}
}
