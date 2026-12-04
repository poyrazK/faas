package apidserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
)

func TestCacheInspectionEdgeLeaseProbeFitsLargerFleet(t *testing.T) {
	var probes atomic.Int32
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(1700 * time.Millisecond):
		}
		probes.Add(1)
		w.Header().Set(gatewayinventory.Header, "1")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(edge.Close)
	s := &server{}
	// Use separate requests to the local listener to exercise worker pacing
	// without binding a new port for each fleet member.
	for i := range 40 {
		s.cacheInspectionEdgeTargets = append(s.cacheInspectionEdgeTargets, fmt.Sprintf("%s%s?edge=%d", edge.URL, gatewayinventory.ControlPath, i))
	}
	if !s.cacheInspectionEdgeLeasesCurrent(t.Context()) || probes.Load() != 40 {
		t.Fatalf("only %d of 40 healthy edge probes finished in budget", probes.Load())
	}
}

func TestCacheInspectionEdgeLeasesReloadJoinInventory(t *testing.T) {
	var capable atomic.Bool
	newEdge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !capable.Load() {
			http.NotFound(w, r)
			return
		}
		serveCacheInspectionTestLease(w, r)
	}))
	t.Cleanup(newEdge.Close)
	existing := httptest.NewServer(http.HandlerFunc(serveCacheInspectionTestLease))
	t.Cleanup(existing.Close)
	path := filepath.Join(t.TempDir(), "targets")
	s := &server{cacheInspectionEdgeTargetsFile: path}
	write := func(edges ...*httptest.Server) {
		t.Helper()
		hosts := make([]string, 0, len(edges))
		for _, edge := range edges {
			hosts = append(hosts, strings.TrimPrefix(edge.URL, "http://"))
		}
		if err := os.WriteFile(path+".new", []byte(strings.Join(hosts, ",")), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	write(existing)
	if !s.cacheInspectionEdgeLeasesCurrent(t.Context()) {
		t.Fatal("the initial ingress inventory was refused")
	}
	write(existing, newEdge)
	if s.cacheInspectionEdgeLeasesCurrent(t.Context()) {
		t.Fatal("the old binary on the joining edge was missed")
	}
	capable.Store(true)
	if !s.cacheInspectionEdgeLeasesCurrent(t.Context()) {
		t.Fatal("the upgraded joining edge was refused")
	}
}
