package neon

// adr: 1259 amendment 2026-11-29 — a mapping that fails before the fork reports
// its own cause; only a mapping that ran out of time is reported as timed out.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Prod 2026-12-16 (windmill full clone): the mapping refused a source branch
// that was not ready in ~70 ms, yet every pass logged "mapping before the
// fork timed out" because the timeout check ran after cancel().
func TestRestoreReportsWhyTheMappingBeforeTheForkFailed(t *testing.T) {
	point := time.Now().Add(-time.Minute).UTC()
	request := managedpostgres.RestoreRequest{ResourceID: "logical-target", SourceResourceID: "project-source/br-source",
		Spec: testDatabaseSpec(), PointInTime: point, IdempotencyKey: "restore"}
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/projects/project-source/branches":
			writeResponse(t, w, http.StatusOK, map[string]any{"branches": []branch{{ID: "br-source", ProjectID: "project-source", CurrentState: "init"}}})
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

// Prod 2026-12-16: Neon archived an idle project's source branch and a full
// clone retried to its deadline. The restore now starts the branch's compute,
// which makes Neon restore the branch, retries while it is archived, and maps
// and forks only once it is ready (ADR-1259 amendment 2026-12-17). A caller
// that only observes (wakeArchived false) never starts the compute.
func TestRestoreWakesAnArchivedSourceBranch(t *testing.T) {
	point := time.Now().Add(-time.Minute).UTC()
	request := managedpostgres.RestoreRequest{ResourceID: "logical-target", SourceResourceID: "project-source/br-source",
		Spec: testDatabaseSpec(), PointInTime: point, IdempotencyKey: "restore"}
	held := true
	for _, tc := range []struct {
		name, compute string
		disabled      *bool
		startStatus   int
		observeOnly   bool
		starts        int
		class         error
		reason        string
	}{
		{name: "idle compute is started", compute: "idle", startStatus: http.StatusOK, starts: 1, reason: "waking it"},
		{name: "starting compute is left to finish", compute: "active", starts: 0, reason: "waiting for Neon"},
		{name: "held compute fails at once", compute: "idle", disabled: &held, starts: 0, class: managedpostgres.ErrRestoreSourceHeld, reason: "cannot be woken"},
		{name: "a busy project's refusal is retried", compute: "idle", startStatus: http.StatusConflict, starts: 1, reason: "wake archived source branch failed"},
		{name: "a gone endpoint keeps its class", compute: "idle", startStatus: http.StatusNotFound, starts: 1, class: managedpostgres.ErrNotFound, reason: "wake archived source branch"},
		{name: "an observation only maps", compute: "idle", observeOnly: true, starts: 0, reason: "source branch archived"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			starts, forks := 0, 0
			provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v2/projects/project-source/branches":
					writeResponse(t, w, http.StatusOK, map[string]any{"branches": []branch{{ID: "br-source", ProjectID: "project-source", CurrentState: "archived"}}})
				case "GET /api/v2/projects/project-source":
					writeResponse(t, w, http.StatusOK, map[string]any{"project": project{ID: "project-source"}})
				case "GET /api/v2/projects/project-source/endpoints":
					writeResponse(t, w, http.StatusOK, map[string]any{"endpoints": []endpoint{{ID: "ep-source", ProjectID: "project-source", BranchID: "br-source",
						RegionID: "aws-eu-central-1", Host: "ep-source.eu-central-1.aws.neon.tech", Type: "read_write", CurrentState: tc.compute, Disabled: tc.disabled}}})
				case "POST /api/v2/projects/project-source/endpoints/ep-source/start":
					starts++
					writeResponse(t, w, tc.startStatus, map[string]any{})
				case "POST /api/v2/projects/project-source/branches":
					forks++
					w.WriteHeader(http.StatusInternalServerError)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			provider.historicalPoints = fakeHistoricalPointReader{read: func(context.Context, string) (string, error) {
				t.Error("mapped a point on an archived branch")
				return "", errors.New("unexpected read")
			}}
			var err error
			if tc.observeOnly {
				_, err = provider.historicalPointLSN(t.Context(), resourceRef{projectID: "project-source", branchID: "br-source"}, point, false)
			} else {
				_, err = provider.Restore(t.Context(), request)
			}
			want := tc.class
			if want == nil {
				want = managedpostgres.ErrUnavailable
			}
			if !errors.Is(err, want) || !strings.Contains(managedpostgres.LoggableReason(err), tc.reason) {
				t.Fatalf("archived source = %v (%q); want %v, %q", err, managedpostgres.LoggableReason(err), want, tc.reason)
			}
			if starts != tc.starts || forks != 0 {
				t.Fatalf("starts = %d, forks = %d; want %d starts and no fork from an archived branch", starts, forks, tc.starts)
			}
		})
	}
}
