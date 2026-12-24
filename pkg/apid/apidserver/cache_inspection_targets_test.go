package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type cacheInspectionRosterTestStore struct {
	MemStore *state.MemStore
	stable   bool
}

func (s *cacheInspectionRosterTestStore) ReadCacheInspectionRoster(ctx context.Context) (state.CacheInspectionRoster, error) {
	nodes, err := s.MemStore.ActiveComputeNodes(ctx)
	return state.CacheInspectionRoster{Generation: 4, Stable: s.stable, Nodes: nodes}, err
}

func TestCacheInspectionTargetsUseServingRoster(t *testing.T) {
	ctx := t.Context()
	store := &cacheInspectionRosterTestStore{MemStore: state.NewMemStore()}
	var ids []string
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
		{"g-no-role", "", "tcp://10.10.0.7:8080", true},
		{"h-same-host", "compute-only", "tcp://10.10.0.1:8180", true},
		{"i-mapped-address", "compute-only", "tcp://[::ffff:10.10.0.1]:8280", true},
		{"j-dns-host", "compute-only", "tcp://Gateway01.example.test:8080", true},
		{"k-same-dns-host", "compute-only", "tcp://gateway01.example.test.:8180", true},
	} {
		var role *string
		if node.role != "" {
			role = &node.role
		}
		saved, err := store.MemStore.UpsertComputeNodeFromOperator(ctx, state.ComputeNode{
			Name: node.name, Role: role, GatewayTargetURL: &node.target, TargetURL: "tcp://" + node.name + ":50051",
			VPCPUs: 4, MemMB: 8192, MaxConcurrency: 16, AdmissionCeilingMB: 4096,
		})
		if err != nil {
			t.Fatalf("upsert %s: %v", node.name, err)
		}
		if !node.active {
			if err := store.MemStore.SetComputeNodeActive(ctx, saved.ID, false); err != nil {
				t.Fatal(err)
			}
		} else if node.target != "" {
			ids = append(ids, saved.ID)
		}
	}
	s := newServer(statetest.NewMem(store), nil, "gregale.dev", nil).WithGatewaydControlFromRegistry(true)
	roster, err := s.cacheInspectionTargets(ctx)
	if !errors.Is(err, errCacheInspectionRosterSettling) || len(roster.targets) != 0 {
		t.Fatalf("unsettled roster became eligible: %+v, %v", roster, err)
	}
	store.stable = true
	if roster, err := s.cacheInspectionTargets(ctx); !errors.Is(err, errCacheInspectionEdgeLeaseUnavailable) || len(roster.targets) != 0 {
		t.Fatalf("unconfigured edge inventory became eligible: %+v, %v", roster, err)
	}
	var upgraded atomic.Bool
	newEdge := httptest.NewServer(http.HandlerFunc(serveCacheInspectionTestLease))
	t.Cleanup(newEdge.Close)
	drainedEdge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !upgraded.Load() {
			http.NotFound(w, r)
			return
		}
		serveCacheInspectionTestLease(w, r)
	}))
	t.Cleanup(drainedEdge.Close)
	s.cacheInspectionEdgeTargets = parseCacheInspectionEdgeTargets(strings.TrimPrefix(newEdge.URL, "http://") + "," + strings.TrimPrefix(drainedEdge.URL, "http://"))
	if roster, err := s.cacheInspectionTargets(ctx); !errors.Is(err, errCacheInspectionEdgeLeaseUnavailable) || len(roster.targets) != 0 {
		t.Fatalf("the old edge outside the active roster became eligible: %+v, %v", roster, err)
	}
	upgraded.Store(true)
	roster, err = s.cacheInspectionTargets(ctx)
	want := []string{
		"", "http://10.10.0.2:9097", "http://10.10.0.3:9097",
		"", "http://10.10.0.7:9097",
		"", "", // Both share the first gateway's control address.
		"", "", // Both DNS spellings identify the same listener.
	}
	wantTargets := make([]responsecheck.CacheInspectionTarget, len(want))
	for i, url := range want {
		wantTargets[i] = responsecheck.CacheInspectionTarget{GatewayID: ids[i], URL: url}
	}
	if err != nil || roster.generation != 4 || !slices.Equal(roster.targets, wantTargets) {
		t.Fatalf("roster = %+v, %v, want generation 4 and targets %+v", roster, err, wantTargets)
	}
}

func serveCacheInspectionTestLease(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != gatewayinventory.ControlPath || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	w.Header().Set(gatewayinventory.Header, "1")
	w.WriteHeader(http.StatusNoContent)
}

func TestSameCacheInspectionRoster(t *testing.T) {
	first := responsecheck.CacheInspectionTarget{GatewayID: "a", URL: "http://10.0.0.1:9097"}
	second := responsecheck.CacheInspectionTarget{GatewayID: "b", URL: "http://10.0.0.2:9097"}
	before := []responsecheck.CacheInspectionTarget{first, second}
	if !sameCacheInspectionRoster(before, []responsecheck.CacheInspectionTarget{second, first}) {
		t.Fatal("reordering changed the roster")
	}
	for _, after := range [][]responsecheck.CacheInspectionTarget{
		{first},
		{first, second, {GatewayID: "c", URL: "http://10.0.0.3:9097"}},
		{first, {GatewayID: "c", URL: second.URL}},
		{first, {GatewayID: second.GatewayID, URL: "http://10.0.0.3:9097"}},
	} {
		if sameCacheInspectionRoster(before, after) {
			t.Errorf("changed roster was accepted: %+v", after)
		}
	}
}
