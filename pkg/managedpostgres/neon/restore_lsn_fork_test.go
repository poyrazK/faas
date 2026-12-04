package neon

// adr: 1259 amendment 2026-11-29 — a restore target forks at the LSN its
// independent historical mapping resolved, so a mapping that drifts later
// cannot leave the proof unmatched.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Prod 2026-11-29 (environment branch b1): an idle source's point mapped to
// the WAL head, which moved by one non-commit record right after the fork.
// Every later mapping returned 0/199B160 against the fork's 0/199B0A8, and the
// copy retried restore_lineage_unavailable until it was deleted.
func TestLSNForkIsProvenDespiteADriftingMapping(t *testing.T) {
	point := time.Date(2026, 11, 29, 19, 49, 52, 602000, time.UTC)
	request := managedpostgres.RestoreRequest{ResourceID: "logical-target", SourceResourceID: "project-source/br-source",
		Spec: testDatabaseSpec(), PointInTime: point, IdempotencyKey: "restore"}
	var mu sync.Mutex
	var provider *Provider
	var target *branch
	mappings := 0
	provider = testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/projects/project-source/branches":
			branches := []branch{{ID: "br-source", ProjectID: "project-source", CurrentState: "ready"}}
			if target != nil {
				branches = append(branches, *target)
			}
			writeResponse(t, w, http.StatusOK, map[string]any{"branches": branches})
		case "POST /api/v2/projects/project-source/branches":
			var payload createBranchRequest
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			// Neon forks where it is told and reports the last commit's
			// rounded time, before the point (live probe 2026-11-29).
			target = &branch{ID: "br-target", ProjectID: "project-source", Name: payload.Branch.Name, ParentID: payload.Branch.ParentID,
				ParentLSN: payload.Branch.ParentLSN, ParentTimestamp: point.Add(-12 * time.Second).Truncate(time.Second).Format(time.RFC3339Nano),
				InitSource: payload.Branch.InitSource, CurrentState: "ready", CreatedAt: point.Add(2 * time.Second).Format(time.RFC3339Nano)}
			writeResponse(t, w, http.StatusCreated, map[string]any{"branch": *target})
		case "GET /api/v2/projects/project-source/branches/br-target":
			writeResponse(t, w, http.StatusOK, map[string]any{"branch": *target})
		case "GET /api/v2/projects/project-source":
			writeResponse(t, w, http.StatusOK, map[string]any{"project": project{ID: "project-source"}})
		case "GET /api/v2/projects/project-source/endpoints":
			writeResponse(t, w, http.StatusOK, map[string]any{"endpoints": []endpoint{{ID: "ep-source", ProjectID: "project-source", BranchID: "br-source",
				RegionID: "aws-eu-central-1", Host: "ep-source.eu-central-1.aws.neon.tech", Type: "read_write", CurrentState: "idle"}}})
		case "GET /api/v2/projects/project-source/connection_uri":
			writeResponse(t, w, http.StatusOK, map[string]any{"uri": "postgresql://" + ownerLogin + ":test-password@ep-source.eu-central-1.aws.neon.tech/gregale?sslmode=require"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	provider.historicalPoints = fakeHistoricalPointReader{read: func(context.Context, string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		mappings++
		if mappings == 1 {
			return "0/199B0A8", nil
		}
		return "0/199B160", nil // the WAL head after the fork
	}}
	observed, err := provider.Restore(t.Context(), request)
	if err != nil {
		t.Fatalf("restore with a drifting mapping = %v", err)
	}
	if v := observed.RestoreVerification; v == nil || !strings.Contains(v.Evidence, "|0/199B0A8|") || !v.PointInTime.Equal(point) {
		t.Fatalf("verification = %+v; want the fork's own mapping recorded", observed.RestoreVerification)
	}
	if mappings != 1 {
		t.Fatalf("mappings = %d; the fork's own mapping proves it", mappings)
	}

	// A later pass without the record still maps afresh and, on this drift,
	// reports "not proven yet" exactly as before: the record written above is
	// what keeps later passes off this path (ADR-1259 decision 3).
	if _, err := provider.verifyRestoredBranch(t.Context(), "project-source", "br-source", target.Name, *target, request); err == nil {
		t.Fatal("a fresh drifted mapping proved the target")
	}
}
