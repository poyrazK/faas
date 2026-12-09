// compute_node_forward_target_test.go pins forward_target_url ownership
// (connection-survival ADR §1, P2 slice 6): vmmd's registration owns the
// column and its value wins on conflict, including an empty one, while
// the operator path leaves it alone. Mirrored on MemStore and PgStore.

package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func forwardTargetNode(name string, forward *string) state.ComputeNode {
	return state.ComputeNode{
		Name: name, TargetURL: "tcp://vmmd-2.faas:50051",
		VPCPUs: 1, MemMB: 1024, MaxConcurrency: 1, AdmissionCeilingMB: 512, VCPUBudget: 1,
		ForwardTargetURL: forward,
	}
}

func TestUpsertComputeNodeFromVmmd_ForwardTargetURL_MemStore(t *testing.T) {
	ctx := context.Background()
	s := state.NewMemStore()
	const name = "forward-target.faas"
	if _, err := s.UpsertComputeNodeFromVmmd(ctx, forwardTargetNode(name, stringPtr("tcp://100.64.0.7:7443"))); err != nil {
		t.Fatalf("vmmd upsert: %v", err)
	}
	if _, err := s.UpsertComputeNodeFromOperator(ctx, forwardTargetNode(name, nil)); err != nil {
		t.Fatalf("operator upsert: %v", err)
	}
	got, err := s.ComputeNodeByName(ctx, name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ForwardTargetURL == nil || *got.ForwardTargetURL != "tcp://100.64.0.7:7443" {
		t.Fatalf("operator upsert changed forward_target_url to %v", got.ForwardTargetURL)
	}
	got, err = s.UpsertComputeNodeFromVmmd(ctx, forwardTargetNode(name, nil))
	if err != nil {
		t.Fatalf("vmmd re-upsert: %v", err)
	}
	if got.ForwardTargetURL != nil {
		t.Fatalf("vmmd upsert without a target kept %q", *got.ForwardTargetURL)
	}
}

func TestUpsertComputeNodeFromVmmd_ForwardTargetURL_PgStore(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	name := "forward-target-" + time.Now().UTC().Format("20060102T150405.000000000")
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `delete from compute_nodes where name = $1`, name)
	})
	read := func() *string {
		t.Helper()
		var v *string
		if err := pool.QueryRow(ctx, `select forward_target_url from compute_nodes where name = $1`, name).Scan(&v); err != nil {
			t.Fatalf("read forward_target_url: %v", err)
		}
		return v
	}

	got, err := s.UpsertComputeNodeFromVmmd(ctx, forwardTargetNode(name, stringPtr("tcp://100.64.0.7:7443")))
	if err != nil {
		t.Fatalf("vmmd upsert: %v", err)
	}
	if got.ForwardTargetURL == nil || *got.ForwardTargetURL != "tcp://100.64.0.7:7443" {
		t.Fatalf("returned forward_target_url = %v", got.ForwardTargetURL)
	}
	if v := read(); v == nil || *v != "tcp://100.64.0.7:7443" {
		t.Fatalf("stored forward_target_url = %v", v)
	}
	// Every compute-node read returns it (gatewayd-internal resolves by id).
	byID, err := s.ComputeNodeByID(ctx, got.ID)
	if err != nil || byID.ForwardTargetURL == nil || *byID.ForwardTargetURL != "tcp://100.64.0.7:7443" {
		t.Fatalf("ComputeNodeByID forward_target_url = %v, %v", byID.ForwardTargetURL, err)
	}
	all, err := s.ListAllComputeNodes(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	listed := false
	for _, n := range all {
		listed = listed || (n.Name == name && n.ForwardTargetURL != nil)
	}
	if !listed {
		t.Fatal("ListAllComputeNodes lost forward_target_url")
	}

	if _, err := s.UpsertComputeNodeFromOperator(ctx, forwardTargetNode(name, nil)); err != nil {
		t.Fatalf("operator upsert: %v", err)
	}
	if v := read(); v == nil {
		t.Fatal("operator upsert cleared forward_target_url")
	}

	if _, err := s.UpsertComputeNodeFromVmmd(ctx, forwardTargetNode(name, nil)); err != nil {
		t.Fatalf("vmmd re-upsert: %v", err)
	}
	if v := read(); v != nil {
		t.Fatalf("vmmd upsert without a target kept %q", *v)
	}

	for _, bad := range []string{"unix:///run/faas/forwardd.sock", "tcp://100.64.0.7", "tcp://100.64.0.7:7443/x"} {
		if _, err := s.UpsertComputeNodeFromVmmd(ctx, forwardTargetNode(name, stringPtr(bad))); err == nil {
			t.Errorf("forward_target_url %q passed the CHECK", bad)
		}
	}
}
