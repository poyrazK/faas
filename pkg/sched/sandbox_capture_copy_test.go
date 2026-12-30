package sched_test

// adr: 20261218142233 §8 — a tool version's capture is copied to the agent
// nodes that could restore it, never to its own node or outside the pool.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type copyAnswer struct {
	fetched int
	err     error
}

func (r *sandboxRouter) CopySandboxCapture(_ context.Context, nodeID, _, _ string) (int, error) {
	r.copyMu.Lock()
	defer r.copyMu.Unlock()
	r.copyAsked = append(r.copyAsked, nodeID)
	a := r.copyAnswers[nodeID]
	return a.fetched, a.err
}

func TestCopySandboxCapturePicksItsNodes(t *testing.T) {
	ctx := context.Background()
	runner, router, _, _, store := sandboxRunnerLargeFixture(t, "base/sandbox-layer-v1-amd64.ext4", []string{"agents-1", "agents-3"},
		"agents-1", "agents-2", "agents-3", "agents-4")
	nodes, err := store.ListComputeNodes(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	id, name := map[string]string{}, map[string]string{}
	for _, n := range nodes {
		id[n.Name], name[n.ID] = n.ID, n.Name
	}
	router.copyAnswers = map[string]copyAnswer{id["agents-2"]: {fetched: 3}, id["agents-3"]: {}, id["agents-4"]: {err: errors.New("away")}}
	ask := func(c sched.SandboxCaptureCopy) (sched.SandboxCaptureCopied, []string) {
		t.Helper()
		router.copyAsked = nil
		out, err := runner.CopySandboxCapture(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		var asked []string
		for _, n := range router.copyAsked {
			asked = append(asked, name[n])
		}
		slices.Sort(asked)
		return out, asked
	}
	out, asked := ask(sched.SandboxCaptureCopy{NodeID: id["agents-1"], RAMMB: 512, VCPU: 1})
	if out != (sched.SandboxCaptureCopied{Copied: 1, Held: 1, Failed: 1}) || !slices.Equal(asked, []string{"agents-2", "agents-3", "agents-4"}) {
		t.Fatalf("copy = %+v on %v", out, asked)
	}
	for _, large := range []sched.SandboxCaptureCopy{{RAMMB: api.SandboxLargeShapeRAMMB + 1}, {RAMMB: 512, VCPU: api.SandboxLargeShapeVCPU + 1}} {
		large.NodeID = id["agents-1"]
		if _, asked := ask(large); !slices.Equal(asked, []string{"agents-3"}) {
			t.Fatalf("a large capture %+v went to %v", large, asked)
		}
	}
	// No node of this pool stages a base.
	if _, asked := ask(sched.SandboxCaptureCopy{NodeID: id["agents-1"], Base: "ubuntu"}); len(asked) != 0 {
		t.Fatalf("a base session's capture went to %v", asked)
	}
	// Its node left the pool: the rest are still bounded.
	if _, asked := ask(sched.SandboxCaptureCopy{NodeID: "gone"}); len(asked) != api.SandboxCaptureCopyNodesMax {
		t.Fatalf("an unknown node's capture went to %v", asked)
	}
	// Another CPU cannot restore the memory.
	if _, err := store.UpsertComputeNode(ctx, state.ComputeNode{Name: "agents-2", TargetURL: "tcp://agents-2:50051", VPCPUs: 20, MemMB: 64000,
		MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true, CPUModel: "another-cpu"}); err != nil {
		t.Fatal(err)
	}
	if _, asked := ask(sched.SandboxCaptureCopy{NodeID: id["agents-1"]}); slices.Contains(asked, "agents-2") {
		t.Fatalf("copied to a node with another CPU: %v", asked)
	}
}
