// adr: 20261121170000
package mcpmanagement

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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
	// lose makes the next create or undo take effect but answer 502, as
	// when the response is lost on the way back.
	lose bool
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
		var out any
		switch {
		case path == "analytics/route-resources":
			out = api.RouteResourcesResponse{Slug: "alpha", Split: b.split}
		case path == "route-splits" && r.Method == http.MethodPost:
			var req api.CreateRouteSplitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			b.created = append(b.created, req)
			s := api.RouteSplitResponse{ID: fmt.Sprintf("split-%d", len(b.created)), Slug: "alpha", Kind: req.Kind, Route: req.Route, Method: req.Method,
				RouteRAMMB: req.RouteRAMMB, MainRAMMB: req.MainRAMMB, Phase: "creating", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
			if b.splits == nil {
				b.splits = map[string]api.RouteSplitResponse{}
			}
			b.splits[s.ID] = s
			out = s
		case path == "route-splits":
			list := api.RouteSplitsResponse{}
			for _, s := range b.splits {
				list.Splits = append(list.Splits, s)
			}
			out = list
		case r.Method == http.MethodDelete:
			s, ok := b.splits[id]
			if !ok || s.Phase != "done" {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, "route_split_not_done", "Split not done", id))
				return
			}
			b.undone = append(b.undone, id)
			s.Phase = "undone"
			b.splits[id] = s
			out = s
		default:
			s, ok := b.splits[id]
			if !ok {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such split", id))
				return
			}
			out = s
		}
		if b.lose && r.Method != http.MethodGet {
			b.lose = false
			api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "bad_gateway", "Bad gateway", "response lost"))
			return
		}
		_ = json.NewEncoder(w).Encode(out)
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

// appliedSplit is the split in an applied operation's receipt.
func appliedSplit(out any) (api.RouteSplitResponse, bool) {
	receipt, ok := out.(map[string]any)
	if !ok {
		return api.RouteSplitResponse{}, false
	}
	s, ok := receipt["result"].(api.RouteSplitResponse)
	return s, ok
}

// problemCode is the stable code of a server refusal or a tool input error.
func problemCode(err error) string {
	var ae *api.APIError
	if errors.As(err, &ae) {
		return ae.Problem.Code
	}
	var ie *inputError
	if errors.As(err, &ie) {
		return ie.code
	}
	return ""
}

// An agent applies the split the platform suggests, exactly as reviewed,
// and applying the plan again does not start a second split.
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
		{"window over 336h", planRouteSplitArgs{Op: "apply", Since: "400h"}, "invalid_argument"},
		{"window under a minute", planRouteSplitArgs{Op: "apply", Since: "30s"}, "invalid_argument"},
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
	if _, err := m.getRouteResources(t.Context(), routeResourcesArgs{App: "alpha", Since: "30s"}); problemCode(err) != "invalid_argument" {
		t.Fatalf("read with a 30s window: err = %v", err)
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

// A suggested split larger than the plan allows is refused at planning time
// with the plan's RAM limit, not after the agent reviews it.
func TestRouteSplitOverPlanRefusedAtPlanning(t *testing.T) {
	b := &routeSplitBackend{split: &routeresources.Split{Kind: routeresources.SplitMemory, Route: "GET /big", RouteRAMMB: 8192, CurrentRAMMB: 2048, MainRAMMB: 256, RouteRAMOverPlan: true}}
	m := newRouteSplitManagement(t, b)
	_, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "apply", Reason: "big route"})
	if problemCode(err) != api.CodePlanLimitRAM {
		t.Fatalf("err = %v, want %s", err, api.CodePlanLimitRAM)
	}
	if !strings.Contains(err.Error(), "8192") {
		t.Fatalf("limit refusal does not name the requested size: %v", err)
	}
}

// The server refuses a split whose suggestion moved since review. The agent
// gets the server's own refusal, recorded as refused, so applying the plan
// again repeats it instead of sending the stale split.
func TestRouteSplitChangedSuggestionIsRefused(t *testing.T) {
	b := &routeSplitBackend{split: &routeresources.Split{Kind: routeresources.SplitCPU, Route: "POST /render", RouteRAMMB: 512, CurrentRAMMB: 512, MainRAMMB: 512}}
	m := newRouteSplitManagement(t, b)
	out, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "apply", Reason: "render bursts"})
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.refuse = api.NewProblem(http.StatusConflict, api.CodeRouteSplitChanged, "Split changed", "the suggestion moved")
	b.mu.Unlock()
	for range 2 {
		if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: routeSplitPlanID(t, out)}); problemCode(err) != api.CodeRouteSplitChanged {
			t.Fatalf("err = %v, want %s", err, api.CodeRouteSplitChanged)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.created) != 0 {
		t.Fatalf("a refused split was created: %+v", b.created)
	}
}

// A retry after a lost response finds the change the first attempt made: the
// split it created, or the split it undid, instead of creating a second
// split or answering a conflict.
func TestRouteSplitRetryAfterLostResponse(t *testing.T) {
	b := &routeSplitBackend{lose: true, split: &routeresources.Split{Kind: routeresources.SplitMemory, Route: "GET /exports/{id}", Method: "GET",
		RouteRAMMB: 1920, CurrentRAMMB: 2048, MainRAMMB: 256}}
	m := newRouteSplitManagement(t, b)
	out, err := m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "apply", Reason: "exports size the app"})
	if err != nil {
		t.Fatal(err)
	}
	apply := routeSplitPlanID(t, out)
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: apply}); err == nil {
		t.Fatal("a lost response reported success")
	}
	got, err := m.applyOperation(t.Context(), applyArgs{PlanID: apply})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := appliedSplit(got); !ok || s.ID != "split-1" {
		t.Fatalf("retried apply returned %+v, want split-1", got)
	}

	b.mu.Lock()
	if len(b.created) != 1 {
		t.Fatalf("created %d splits, want 1", len(b.created))
	}
	s := b.splits["split-1"]
	s.Phase = "done"
	b.splits[s.ID] = s
	b.lose = true
	b.mu.Unlock()
	out, err = m.planRouteSplit(t.Context(), planRouteSplitArgs{App: "alpha", Op: "undo", SplitID: "split-1", Reason: "exports are light now"})
	if err != nil {
		t.Fatal(err)
	}
	undo := routeSplitPlanID(t, out)
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: undo}); err == nil {
		t.Fatal("a lost undo response reported success")
	}
	got, err = m.applyOperation(t.Context(), applyArgs{PlanID: undo})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := appliedSplit(got); !ok || s.Phase != "undone" {
		t.Fatalf("retried undo returned %+v, want the undone split", got)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.undone) != 1 {
		t.Fatalf("undone %v, want one undo", b.undone)
	}
}
