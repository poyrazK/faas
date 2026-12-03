package apidserver

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheInspectionTargetsUseServingRoster(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	for _, node := range []struct {
		name, role, target string
		active             bool
	}{
		{"a-compute", "compute-node", "tcp://10.10.0.1:8080", true},
		{"b-compute", "compute-only", "tcp://10.10.0.2:8080", true},
		{"c-control", "control-plane", "tcp://10.10.0.3:8080", true},
		{"d-inactive", "compute-only", "tcp://10.10.0.4:8080", false},
		{"e-unpublished", "compute-only", "", true},
		{"f-bad-address", "compute-only", "unknown", true},
	} {
		saved, err := store.UpsertComputeNodeFromOperator(ctx, state.ComputeNode{
			Name: node.name, Role: &node.role, GatewayTargetURL: &node.target, TargetURL: "tcp://" + node.name + ":50051",
			VPCPUs: 4, MemMB: 8192, MaxConcurrency: 16, AdmissionCeilingMB: 4096,
		})
		if err != nil {
			t.Fatalf("upsert %s: %v", node.name, err)
		}
		if !node.active {
			if err := store.SetComputeNodeActive(ctx, saved.ID, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := newServer(store, nil, "gregale.dev", nil).WithGatewaydControlFromRegistry(true)
	targets, err := s.cacheInspectionTargets(ctx)
	want := []string{"http://10.10.0.1:9097", "http://10.10.0.2:9097", ""}
	if err != nil || !slices.Equal(targets, want) {
		t.Fatalf("targets = %q, %v, want %q", targets, err, want)
	}
}
