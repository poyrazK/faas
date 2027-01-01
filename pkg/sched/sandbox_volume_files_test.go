package sched_test

// adr: 20261228053000 §3 — a volume file write goes to the node that held the
// volume, then to the rest of the agent pool, never outside it.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// WriteSandboxVolumeFiles answers for the nodes in volumeNodes.
func (r *sandboxRouter) WriteSandboxVolumeFiles(ctx context.Context, nodeID string, _ *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	r.volumeAsked = append(r.volumeAsked, nodeID)
	if nodeID == r.volumeHung {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if r.volumeBusy[nodeID] > 0 {
		r.volumeBusy[nodeID]--
		return nil, sched.ErrVolumeWriteBusy
	}
	if !slices.Contains(r.volumeNodes, nodeID) {
		return nil, errVolumeNode
	}
	return &vmmdpb.WriteSandboxVolumeFilesResponse{Stored: true}, nil
}

var errVolumeNode = errors.New("node is away")

func TestWriteSandboxVolumeFilesPicksItsNode(t *testing.T) {
	ctx := context.Background()
	runner, router, _, last, store := sandboxRunnerPoolStoreFixture(t, "base/sandbox-layer-v1-amd64.ext4", "agents-1", "agents-2", "agents-3")
	write := func(preferred string) (string, error) {
		router.volumeAsked = nil
		node, _, err := runner.WriteSandboxVolumeFiles(ctx, sched.SandboxVolumeWrite{PreferredNodeID: preferred, Request: &vmmdpb.WriteSandboxVolumeFilesRequest{}})
		return node, err
	}
	router.volumeNodes = []string{last}
	if node, err := write(last); err != nil || node != last || len(router.volumeAsked) != 1 {
		t.Fatalf("its node = %q, %v after %v", node, err, router.volumeAsked)
	}
	// Its node is gone or was never known: another of the pool.
	if node, err := write("a-node-that-left"); err != nil || node != last {
		t.Fatalf("another node = %q, %v after %v", node, err, router.volumeAsked)
	}
	router.volumeNodes = nil
	if _, err := write(last); !errors.Is(err, errVolumeNode) || len(router.volumeAsked) != 3 || router.volumeAsked[0] != last {
		t.Fatalf("no node = %v after %v", err, router.volumeAsked)
	}
	nodes, err := store.ListComputeNodes(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.Name != "compute-1" {
			if err := store.NodeSetLifecycle(ctx, n.ID, state.NodeLifecycleActive, state.NodeLifecycleDraining); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := write(last); !errors.Is(err, sched.ErrNoVolumeWriteNode) || len(router.volumeAsked) != 0 {
		t.Fatalf("with the pool draining = %v after %v", err, router.volumeAsked)
	}
}

// A node that never answers leaves time for the others, and busy ones are
// asked again.
func TestWriteSandboxVolumeFilesPastSlowNodes(t *testing.T) {
	runner, router, _, last, _ := sandboxRunnerPoolStoreFixture(t, "base/sandbox-layer-v1-amd64.ext4", "agents-1", "agents-2", "agents-3")
	write := func(preferred string, within time.Duration) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), within)
		defer cancel()
		router.volumeAsked = nil
		node, _, err := runner.WriteSandboxVolumeFiles(ctx, sched.SandboxVolumeWrite{PreferredNodeID: preferred, Request: &vmmdpb.WriteSandboxVolumeFilesRequest{}})
		return node, err
	}
	if _, err := write(last, time.Minute); !errors.Is(err, errVolumeNode) || len(router.volumeAsked) != 3 {
		t.Fatalf("no node = %v after %v", err, router.volumeAsked)
	}
	other := router.volumeAsked[1]
	router.volumeHung, router.volumeNodes = last, []string{other}
	if node, err := write(last, 2*time.Second); err != nil || node != other {
		t.Fatalf("past a hung node = %q, %v after %v", node, err, router.volumeAsked)
	}
	router.volumeHung, router.volumeNodes, router.volumeBusy = "", []string{last}, map[string]int{last: 1}
	if node, err := write(last, time.Minute); err != nil || node != last || len(router.volumeAsked) != 4 {
		t.Fatalf("a busy node = %q, %v after %v", node, err, router.volumeAsked)
	}
	// Only the busy one is asked again: the others failed.
	router.volumeBusy = map[string]int{last: 2}
	if node, err := write(last, time.Minute); err != nil || node != last || len(router.volumeAsked) != 5 {
		t.Fatalf("a node busy twice = %q, %v after %v", node, err, router.volumeAsked)
	}
}

// adr: 20261117190000 amendment 3 — a write asks the nodes it was placed on
// and no other: only those are granted the volume's objects.
func TestPlaceSandboxVolumeWrite(t *testing.T) {
	ctx := context.Background()
	runner, router, _, last, _ := sandboxRunnerPoolStoreFixture(t, "base/sandbox-layer-v1-amd64.ext4", "agents-1", "agents-2", "agents-3", "agents-4")
	placed, err := runner.PlaceSandboxVolumeWrite(ctx, last)
	if err != nil || len(placed) != 3 || placed[0] != last {
		t.Fatalf("placed = %v, %v; want 3 of the pool, %s first", placed, err, last)
	}
	if other, err := runner.PlaceSandboxVolumeWrite(ctx, "a-node-that-left"); err != nil || len(other) != 3 {
		t.Fatalf("placed without its node = %v, %v", other, err)
	}
	// A write tried again reaches the rest of the pool.
	seen := map[string]bool{}
	for range 100 {
		again, err := runner.PlaceSandboxVolumeWrite(ctx, last)
		if err != nil || again[0] != last {
			t.Fatalf("placed again = %v, %v", again, err)
		}
		for _, id := range again {
			seen[id] = true
		}
	}
	if len(seen) != 4 {
		t.Fatalf("100 placements reached %v", seen)
	}
	write := func(nodes ...string) error {
		router.volumeAsked = nil
		_, _, err := runner.WriteSandboxVolumeFiles(ctx, sched.SandboxVolumeWrite{PreferredNodeID: last, NodeIDs: nodes, Request: &vmmdpb.WriteSandboxVolumeFilesRequest{}})
		return err
	}
	if err := write(placed[1], placed[0]); !errors.Is(err, errVolumeNode) || !slices.Equal(router.volumeAsked, []string{placed[1], placed[0]}) {
		t.Fatalf("asked %v, %v", router.volumeAsked, err)
	}
	if err := write("a-node-that-left"); !errors.Is(err, sched.ErrNoVolumeWriteNode) || len(router.volumeAsked) != 0 {
		t.Fatalf("outside the pool: %v after %v", err, router.volumeAsked)
	}
}
