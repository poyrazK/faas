package sched_test

// adr: 20261128180407 amendment 2 — a preset session naming a platform base
// boots that base as drive0 on a node that stages it, and Booted echoes it; a
// base this schedd does not enable, one no node stages, or one with an image
// or the browser, is refused as invalid.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestSandboxBaseKeysForArch(t *testing.T) {
	keys, unknown := sched.SandboxBaseKeysForArch([]string{" ubuntu ", "", "fedora"}, "amd64")
	if len(keys) != 1 || keys["ubuntu"] != "base/runner-sandbox-ubuntu-amd64.ext4" || len(unknown) != 1 || unknown[0] != "fedora" {
		t.Fatalf("keys %v unknown %v", keys, unknown)
	}
}

func sandboxBaseRunner(t *testing.T, bases map[string]string, baseNodes ...string) (*sched.AgentRunner, *sandboxRouter) {
	t.Helper()
	ctx := context.Background()
	store := state.NewMemStore()
	for _, name := range []string{"compute-1", "agents-1"} {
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
	router := &sandboxRouter{agentRouter: &agentRouter{ledger: ledger}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4",
		LayerKey: "layer/agent.ext4", SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1"}, SandboxBases: bases,
		SandboxBaseNodes: baseNodes})
	if err != nil {
		t.Fatal(err)
	}
	return runner, router
}

func TestSandboxBaseBootsAndEchoes(t *testing.T) {
	runner, router := sandboxBaseRunner(t, map[string]string{"ubuntu": "base/runner-sandbox-ubuntu-amd64.ext4"}, "agents-1")
	for _, base := range []string{"", "ubuntu"} {
		a := sandboxAdmission()
		a.Base = base
		control := make(chan sched.SandboxControl, 1)
		var echoed []string
		done := make(chan error, 1)
		go func() {
			done <- runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{Booted: func(_ context.Context, b sched.SandboxBooted) error {
				echoed = append(echoed, b.Base)
				control <- sched.SandboxClose
				return nil
			}}, control)
		}()
		if err := <-done; err != nil {
			t.Fatalf("base %q: %v", base, err)
		}
		want := "base/agent-base.ext4"
		if base == "ubuntu" {
			want = "base/runner-sandbox-ubuntu-amd64.ext4"
		}
		if router.spec.BaseKey != want || router.spec.LayerKey != "base/sandbox-layer-v1-amd64.ext4" || len(echoed) != 1 || echoed[0] != base {
			t.Fatalf("base %q: spec base %q, echoed %v", base, router.spec.BaseKey, echoed)
		}
	}
}

func TestSandboxBaseRefused(t *testing.T) {
	enabled := map[string]string{"ubuntu": "base/runner-sandbox-ubuntu-amd64.ext4"}
	for _, tc := range []struct {
		name      string
		bases     map[string]string
		baseNodes []string
		edit      func(*sched.SandboxAdmission)
	}{
		{"not enabled", nil, []string{"agents-1"}, func(a *sched.SandboxAdmission) { a.Base = "ubuntu" }},
		{"unknown", enabled, []string{"agents-1"}, func(a *sched.SandboxAdmission) { a.Base = "fedora" }},
		{"no node stages it", enabled, nil, func(a *sched.SandboxAdmission) { a.Base = "ubuntu" }},
		{"with an image", enabled, []string{"agents-1"}, func(a *sched.SandboxAdmission) { a.Base, a.ImageKey = "ubuntu", "jobs/x.ext4" }},
		{"with the browser", enabled, []string{"agents-1"}, func(a *sched.SandboxAdmission) { a.Base, a.Browser = "ubuntu", true }},
		{"with commands on a base that runs none", enabled, []string{"agents-1"}, func(a *sched.SandboxAdmission) {
			a.Base, a.StartCmd, a.ReadyCmd, a.ReadyTimeout = "ubuntu", "sleep 1", "true", time.Second
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, router := sandboxBaseRunner(t, tc.bases, tc.baseNodes...)
			a := sandboxAdmission()
			tc.edit(&a)
			err := runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl))
			var invalid *sched.AgentRunInvalidError
			if !errors.As(err, &invalid) || router.spec.Instance != "" {
				t.Fatalf("err = %v, booted %+v", err, router.spec)
			}
		})
	}
}

// adr: 20261124075005 amendment 2 — a preset desktop boots the desktop base
// on a node that stages it, with the sandbox layer as drive1 and its start
// and ready commands carried to vmmd.
func TestSandboxDesktopBaseCarriesCommands(t *testing.T) {
	desktop := storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	runner, router := sandboxBaseRunner(t, map[string]string{"desktop": desktop}, "agents-1")
	a := sandboxAdmission()
	a.Base, a.StartCmd, a.ReadyCmd, a.ReadyTimeout = "desktop", "gregale-desktop start --resolution 1280x800", "gregale-desktop wait", 45*time.Second
	control := make(chan sched.SandboxControl, 1)
	err := runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error {
		control <- sched.SandboxClose
		return nil
	}}, control)
	if err != nil || router.spec.BaseKey != desktop || router.spec.LayerKey != "base/sandbox-layer-v1-amd64.ext4" || router.spec.ImageKey != "" ||
		router.spec.StartCmd != a.StartCmd || router.spec.ReadyCmd != a.ReadyCmd || router.spec.ReadyTimeout != a.ReadyTimeout {
		t.Fatalf("desktop = %v, booted %+v", err, router.spec)
	}
}

// A base session is placed only on the nodes that stage the base: with the
// only pool node outside SandboxBaseNodes, it finds no node.
func TestSandboxBaseOnlyOnStagingNodes(t *testing.T) {
	runner, router := sandboxBaseRunner(t, map[string]string{"ubuntu": "base/runner-sandbox-ubuntu-amd64.ext4"}, "agents-2")
	a := sandboxAdmission()
	a.Base = "ubuntu"
	if err := runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err == nil || router.spec.Instance != "" {
		t.Fatalf("a base session on a node without the base = %v, booted %+v", err, router.spec)
	}
}

// adr: 20261128180407 §3 — an ephemeral session's plan caps are apid's hot
// sandbox_ephemeral_shape; schedd admits one above the agent-run caps, within
// the policy's bounds.
func TestSandboxEphemeralAboveAgentRunCaps(t *testing.T) {
	runner, router := sandboxBaseRunner(t, nil)
	a := sandboxAdmission()
	a.Plan, a.RAMMB, a.VCPU, a.CPUMillicores = api.PlanHobby, api.SandboxLargeShapeRAMMB, api.SandboxLargeShapeVCPU, 2000
	control := make(chan sched.SandboxControl, 1)
	err := runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error {
		control <- sched.SandboxClose
		return nil
	}}, control)
	if err != nil || router.spec.MemSizeMiB != api.SandboxLargeShapeRAMMB {
		t.Fatalf("hobby ephemeral %d MB = %v, booted %+v", a.RAMMB, err, router.spec)
	}
	a.RAMMB = api.SandboxEphemeralRAMMBBound + api.AgentRunRAMMBMin
	var invalid *sched.AgentRunInvalidError
	if err := runner.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); !errors.As(err, &invalid) {
		t.Fatalf("above the bound = %v", err)
	}
}
