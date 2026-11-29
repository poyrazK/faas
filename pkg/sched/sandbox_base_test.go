package sched_test

// adr: 20261128180407 amendment 2 — a preset session naming a platform base
// boots that base as drive0, and Booted echoes it; a base this schedd does
// not enable, or one with an image or the browser, is refused as invalid.

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxBaseKeysForArch(t *testing.T) {
	keys, unknown := sched.SandboxBaseKeysForArch([]string{" ubuntu ", "", "fedora"}, "amd64")
	if len(keys) != 1 || keys["ubuntu"] != "base/runner-sandbox-ubuntu-amd64.ext4" || len(unknown) != 1 || unknown[0] != "fedora" {
		t.Fatalf("keys %v unknown %v", keys, unknown)
	}
}

func sandboxBaseRunner(t *testing.T, bases map[string]string) (*sched.AgentRunner, *sandboxRouter) {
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
		LayerKey: "layer/agent.ext4", SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1"}, SandboxBases: bases})
	if err != nil {
		t.Fatal(err)
	}
	return runner, router
}

func TestSandboxBaseBootsAndEchoes(t *testing.T) {
	runner, router := sandboxBaseRunner(t, map[string]string{"ubuntu": "base/runner-sandbox-ubuntu-amd64.ext4"})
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
		name  string
		bases map[string]string
		edit  func(*sched.SandboxAdmission)
	}{
		{"not enabled", nil, func(a *sched.SandboxAdmission) { a.Base = "ubuntu" }},
		{"unknown", enabled, func(a *sched.SandboxAdmission) { a.Base = "fedora" }},
		{"with an image", enabled, func(a *sched.SandboxAdmission) { a.Base, a.ImageKey = "ubuntu", "jobs/x.ext4" }},
		{"with the browser", enabled, func(a *sched.SandboxAdmission) { a.Base, a.Browser = "ubuntu", true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, router := sandboxBaseRunner(t, tc.bases)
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
