package neon

// adr: 1259 amendment 2026-11-29 — a mapping that fails before the fork reports
// its own cause; only a mapping that ran out of time is reported as timed out.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Prod 2026-12-16 (windmill full clone): Neon had archived the source branch,
// so the mapping refused in ~70 ms, yet every pass logged "mapping before the
// fork timed out" because the timeout check ran after cancel().
func TestRestoreReportsWhyTheMappingBeforeTheForkFailed(t *testing.T) {
	point := time.Now().Add(-time.Minute).UTC()
	request := managedpostgres.RestoreRequest{ResourceID: "logical-target", SourceResourceID: "project-source/br-source",
		Spec: testDatabaseSpec(), PointInTime: point, IdempotencyKey: "restore"}
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/projects/project-source/branches":
			writeResponse(t, w, http.StatusOK, map[string]any{"branches": []branch{{ID: "br-source", ProjectID: "project-source", CurrentState: "archived"}}})
		case "GET /api/v2/projects/project-source":
			writeResponse(t, w, http.StatusOK, map[string]any{"project": project{ID: "project-source"}})
		case "GET /api/v2/projects/project-source/endpoints":
			writeResponse(t, w, http.StatusOK, map[string]any{"endpoints": []endpoint{{ID: "ep-source", ProjectID: "project-source", BranchID: "br-source",
				RegionID: "aws-eu-central-1", Host: "ep-source.eu-central-1.aws.neon.tech", Type: "read_write", CurrentState: "idle"}}})
		case "POST /api/v2/projects/project-source/branches":
			t.Error("forked although the mapping failed")
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	provider.historicalPoints = fakeHistoricalPointReader{read: func(context.Context, string) (string, error) {
		t.Error("read a historical LSN from a branch that is not ready")
		return "", errors.New("unexpected read")
	}}
	_, err := provider.Restore(t.Context(), request)
	if !errors.Is(err, managedpostgres.ErrUnavailable) {
		t.Fatalf("restore from an archived source = %v; want unavailable, to be retried", err)
	}
	if reason := managedpostgres.LoggableReason(err); strings.Contains(reason, "timed out") || !strings.Contains(reason, "not ready") {
		t.Fatalf("reason = %q; want the mapping's own cause, not a timeout", reason)
	}
}
