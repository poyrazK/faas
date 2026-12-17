package neon

// adr: 581 amendment 2026-12-17 — a Neon restore commits its accounting
// obligation immediately before it can create or adopt the target, and a
// mapping failure keeps its own cause instead of becoming a retryable timeout.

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

func deferredAccountingProvider(t *testing.T, mapErr error, posted *bool, hookCalls *int, mu *sync.Mutex) *Provider {
	t.Helper()
	point := time.Now().Add(-time.Minute).UTC()
	var target *branch
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			if *hookCalls != 1 {
				t.Errorf("POST with %d accounting commits; want exactly one before the mutation", *hookCalls)
			}
			*posted = true
			// Fail the create after it was sent: the obligation must already
			// be committed, since a lost reply can leave the branch behind.
			w.WriteHeader(http.StatusBadRequest)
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
	_ = point
	provider.historicalPoints = fakeHistoricalPointReader{read: func(context.Context, string) (string, error) {
		if mapErr != nil {
			return "", mapErr
		}
		return "0/199B0A8", nil
	}}
	return provider
}

func deferredAccountingRequest() managedpostgres.RestoreRequest {
	return managedpostgres.RestoreRequest{ResourceID: "logical-target", SourceResourceID: "project-source/br-source",
		Spec: testDatabaseSpec(), PointInTime: time.Now().Add(-time.Minute).UTC(), IdempotencyKey: "restore"}
}

// Prod 2026-12-16: an environment clone's restore failed its point mapping in
// ~70 ms on every pass, was reported as "mapping before the fork timed out"
// and retried for hours, while its committed obligation held every create,
// restore and resize on the account as managed_postgres_usage_stale.
func TestRestoreMappingFailureKeepsItsCauseAndCommitsNoObligation(t *testing.T) {
	var mu sync.Mutex
	posted, hookCalls := false, 0
	permanent := managedpostgres.Reasonf(managedpostgres.ErrInvalid, "point before the branch's history")
	provider := deferredAccountingProvider(t, permanent, &posted, &hookCalls, &mu)
	_, err := provider.RestoreWithDeferredAccounting(t.Context(), deferredAccountingRequest(), nil, nil, func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		hookCalls++
		return nil
	})
	if !errors.Is(err, managedpostgres.ErrInvalid) || errors.Is(err, managedpostgres.ErrUnavailable) || strings.Contains(err.Error(), "timed out") {
		t.Fatalf("mapping error = %v; want its own permanent cause, not a retryable timeout", err)
	}
	if hookCalls != 0 || posted {
		t.Fatalf("hook calls = %d, posted = %v; a pass that never reached the create owes nothing", hookCalls, posted)
	}
}

func TestRestoreCommitsTheObligationBeforeTheCreate(t *testing.T) {
	var mu sync.Mutex
	posted, hookCalls := false, 0
	provider := deferredAccountingProvider(t, nil, &posted, &hookCalls, &mu)
	if _, err := provider.RestoreWithDeferredAccounting(t.Context(), deferredAccountingRequest(), nil, nil, func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		hookCalls++
		return nil
	}); err == nil {
		t.Fatal("the create answered 400; want an error")
	}
	if !posted || hookCalls != 1 {
		t.Fatalf("posted = %v, hook calls = %d; want one commit, then the create", posted, hookCalls)
	}

	// A failed commit stops the pass before any mutation.
	posted, hookCalls = false, 0
	refused := errors.New("lease lost")
	if _, err := provider.RestoreWithDeferredAccounting(t.Context(), deferredAccountingRequest(), nil, nil, func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		hookCalls++
		return refused
	}); !errors.Is(err, refused) || posted {
		t.Fatalf("err = %v, posted = %v; a refused commit must not create", err, posted)
	}
}
