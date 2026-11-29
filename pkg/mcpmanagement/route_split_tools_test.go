// adr: 20261121170000
package mcpmanagement

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
)

// routeSplitBackend serves the route resources and route split endpoints of
// app alpha and passes everything else to the fixture.
type routeSplitBackend struct {
	mu      sync.Mutex
	split   *routeresources.Split
	splits  map[string]api.RouteSplitResponse
	created []api.CreateRouteSplitRequest
	undone  []string
	refuse  *api.Problem
}

func (b *routeSplitBackend) handler(t *testing.T, f *localFixture) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const base = "/v1/apps/alpha/"
		path, ok := strings.CutPrefix(r.URL.Path, base)
		if !ok || (path != "analytics/route-resources" && !strings.HasPrefix(path, "route-splits")) {
			f.serveHTTP(w, r)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.refuse != nil && r.Method != http.MethodGet {
			api.WriteProblem(w, b.refuse)
			return
		}
		id, _ := strings.CutPrefix(path, "route-splits/")
		switch {
		case path == "analytics/route-resources":
			_ = json.NewEncoder(w).Encode(api.RouteResourcesResponse{Slug: "alpha", Split: b.split})
		case path == "route-splits" && r.Method == http.MethodPost:
			var req api.CreateRouteSplitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			b.created = append(b.created, req)
			_ = json.NewEncoder(w).Encode(api.RouteSplitResponse{ID: "split-new", Slug: "alpha", Route: req.Route, Phase: "creating"})
		case path == "route-splits":
			out := api.RouteSplitsResponse{}
			for _, s := range b.splits {
				out.Splits = append(out.Splits, s)
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodDelete:
			b.undone = append(b.undone, id)
			s := b.splits[id]
			s.Phase = "undone"
			_ = json.NewEncoder(w).Encode(s)
		default:
			s, ok := b.splits[id]
			if !ok {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such split", id))
				return
			}
			_ = json.NewEncoder(w).Encode(s)
		}
	}
}

func newRouteSplitManagement(t *testing.T, b *routeSplitBackend) *management {
	t.Helper()
	f := newLocalFixture(t, true, "release-base")
	srv := httptest.NewServer(b.handler(t, f))
	t.Cleanup(srv.Close)
	_, m, err := newManagementServer(api.NewClient(srv.URL, testToken), Options{APIBase: srv.URL, AllowWrites: true})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func routeSplitPlanID(t *testing.T, out any) string {
	t.Helper()
	p, ok := out.(releasePlan)
	if !ok {
		t.Fatalf("plan = %T %+v", out, out)
	}
	return p.ID
}

func problemCode(err error) string {
	var ie *inputError
	if errors.As(err, &ie) {
		return ie.code
	}
	return ""
}

// An agent applies the split the platform suggests, exactly as reviewed,
// and a retried apply does not start a second split.
func TestRouteSplitPlanAppliesTheReviewedSuggestion(t *testing.T) {
	b := &routeSplitBackend{split: &routeresources.Split{Kind: routeresources.SplitMemory, Route: "GET /exports/{id}", Method: "GET",
		PathGlob: "/exports/*", RouteRAMMB: 1920, CurrentRAMMB: 2048, MainRAMMB: 256}}
	m := newRouteSplitManagement(t, b)
	out, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "apply", Since: "48h", Reason: "exports size the app"})
	if err != nil {
		t.Fatal(err)
	}
	if effect := out.(releasePlan).TrafficEffect; !strings.Contains(effect, "2048 MB to 256 MB") || !strings.Contains(effect, "GET /exports/{id}") {
		t.Fatalf("effect does not say what moves and the resize: %q", effect)
	}
	id := routeSplitPlanID(t, out)
	for range 2 {
		if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: id}); err != nil {
			t.Fatal(err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	want := api.CreateRouteSplitRequest{Kind: "memory", Route: "GET /exports/{id}", Method: "GET", RouteRAMMB: 1920, MainRAMMB: 256, Since: "48h"}
	if len(b.created) != 1 || b.created[0] != want {
		t.Fatalf("created %+v, want one %+v", b.created, want)
	}
}

func TestRouteSplitPlanRefusals(t *testing.T) {
	done := api.RouteSplitResponse{ID: "split-done", Slug: "alpha", TargetSlug: "alpha-exports", Route: "GET /exports/{id}", Phase: "done", MainResized: true, PreviousRAMMB: 2048}
	live := api.RouteSplitResponse{ID: "split-live", Slug: "alpha", Phase: "deploying"}
	b := &routeSplitBackend{splits: map[string]api.RouteSplitResponse{done.ID: done, live.ID: live}}
	m := newRouteSplitManagement(t, b)
	for _, tc := range []struct {
		name string
		args planRouteSplitArgs
		code string
	}{
		{"nothing suggested", planRouteSplitArgs{Op: "apply"}, "no_split_suggested"},
		{"bad window", planRouteSplitArgs{Op: "apply", Since: "400h"}, "invalid_argument"},
		{"undo without id", planRouteSplitArgs{Op: "undo"}, "invalid_argument"},
		{"undo a split in flight", planRouteSplitArgs{Op: "undo", SplitID: live.ID}, "invalid_argument"},
		{"unknown op", planRouteSplitArgs{Op: "merge"}, "invalid_argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args.App, tc.args.Reason = "alpha", "review"
			if _, err := m.planRouteSplit(t.Context(), tc.args); problemCode(err) != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
		})
	}
	out, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "undo", SplitID: done.ID, Reason: "exports are light now"})
	if err != nil {
		t.Fatal(err)
	}
	if effect := out.(releasePlan).TrafficEffect; !strings.Contains(effect, "at 2048 MB") || !strings.Contains(effect, "alpha-exports is deleted") {
		t.Fatalf("undo effect = %q", effect)
	}
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: routeSplitPlanID(t, out)}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.undone) != 1 || b.undone[0] != done.ID {
		t.Fatalf("undone %v", b.undone)
	}
}

// The server refuses a split whose suggestion moved since review; the agent
// is told to read it again, not that the split failed.
func TestRouteSplitChangedSuggestionIsStale(t *testing.T) {
	b := &routeSplitBackend{split: &routeresources.Split{Kind: routeresources.SplitCPU, Route: "POST /render", RouteRAMMB: 512, CurrentRAMMB: 512, MainRAMMB: 512}}
	m := newRouteSplitManagement(t, b)
	out, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "apply", Reason: "render bursts"})
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.refuse = api.NewProblem(http.StatusConflict, api.CodeRouteSplitChanged, "Split changed", "the suggestion moved")
	b.mu.Unlock()
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: routeSplitPlanID(t, out)}); problemCode(err) != "plan_stale" {
		t.Fatalf("err = %v, want plan_stale", err)
	}
}
