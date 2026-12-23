package mcpmanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func lifecycleScan(at time.Time, failures int64, p95 int) *incidentSignals {
	out := &incidentSignals{App: "alpha", AppID: "app-one", Scope: "default", ProjectID: "project-one", WindowEnd: at, ServingDeploymentIDs: []string{"current-release"}, Status: "detected"}
	if failures > 0 {
		out.Findings = append(out.Findings, incidentSignal{Kind: "route_5xx", Route: &api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, RequestCount: 100, ServerErrors: failures})
	}
	if p95 > 0 {
		out.Findings = append(out.Findings, incidentSignal{Kind: "route_latency", Route: &api.DebugRouteSelector{Method: "GET", Path: "/catalog"}, RequestCount: 180, BeforeP95MS: 200, P95MS: p95})
	}
	return out
}

func (h *incidentHistory) load(key incidentScope) *incidentFrame {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.frames[key]
}

func recordSignals(t *testing.T, m *management, s *incidentSignals) [32]byte {
	t.Helper()
	frame, err := m.trackIncidentSignals(t.Context(), s, appArgs{App: s.App})
	if err != nil {
		t.Fatal(err)
	}
	m.incidentHistory.commitScan(frame, s)
	digest, err := s.digest()
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func TestIncidentLifecycleTrends(t *testing.T) {
	m := new(management)
	at := time.Now().UTC().Truncate(time.Minute)
	var last [32]byte
	var id string
	for i, tc := range []struct {
		requests, failures int64
		p95                int
		errors, latency    string
		notify             bool
	}{
		{100, 18, 300, "new", "new", true},
		{100, 19, 310, "stable", "stable", false},
		{200, 40, 320, "stable", "stable", false},
		{100, 23, 360, "worsening", "stable", true},
		{100, 24, 370, "stable", "stable", false},
		{100, 54, 480, "worsening", "worsening", true},
		{100, 53, 460, "stable", "stable", false},
		{100, 14, 300, "improving", "improving", true},
		{100, 13, 305, "stable", "stable", false},
	} {
		for repeat := range 2 {
			s := lifecycleScan(at.Add(time.Duration(i)*time.Minute), tc.failures, tc.p95)
			s.Findings[0].RequestCount = tc.requests
			digest := recordSignals(t, m, s)
			a, b := s.Findings[0], s.Findings[1]
			if i == 0 {
				id = a.IncidentID
			}
			if a.Trend != tc.errors || b.Trend != tc.latency || a.IncidentID == "" || a.IncidentID != id || b.IncidentID == id || (digest != last) != (tc.notify && repeat == 0) {
				t.Fatalf("window %d repeat %d changed %v: %+v", i, repeat, digest != last, s.Findings)
			}
			if i == 3 && (a.Previous == nil || a.Previous.ServerErrors != 18 || !a.Previous.WindowEnd.Equal(at)) {
				t.Fatalf("lost gradual change reference: %+v", a)
			}
			if i == 5 && (a.Severity != "critical" || b.Severity != "critical" || a.NextAction != "capture_now") {
				t.Fatalf("missed escalation: %+v", s.Findings)
			}
			last = digest
		}
	}
}

func TestIncidentLifecycleRollingReferenceExpiry(t *testing.T) {
	m := new(management)
	at := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	var first [32]byte
	// Together these movements are material over 45 minutes, but no
	// 15-minute interval crosses either threshold.
	for minute := 0; minute <= 46; minute++ {
		failures, latency := int64(100+50*minute/45), 600+120*minute/45
		want := "stable"
		if minute == 46 {
			failures, latency = 200, 864 // exactly 5 points and 20% above minute 45
			want = "worsening"
		}
		for range 2 {
			scan := lifecycleScan(at.Add(time.Duration(minute)*time.Minute), failures, latency)
			scan.Findings[0].RequestCount = 1000
			digest := recordSignals(t, m, scan)
			if minute == 0 {
				first = digest
				continue
			}
			if (digest != first) != (want == "worsening") {
				t.Fatalf("unexpected notification change at minute %d", minute)
			}
			reference := at.Add(time.Duration((minute-1)/15) * incidentHistoryTTL)
			for _, f := range scan.Findings {
				if f.Trend != want || f.Previous == nil || !f.Previous.WindowEnd.Equal(reference) {
					t.Fatalf("minute %d expected %s against %s, got %+v (previous %+v)", minute, want, reference, f, f.Previous)
				}
			}
		}
	}
}

func TestIncidentLifecycleNotifiesOnReturnToOldImpact(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	for _, kind := range []string{"errors", "latency"} {
		t.Run(kind, func(t *testing.T) {
			m := new(management)
			var previous [32]byte
			// Two quiet rebases, then an escalation to the initial impact.
			for minute := 0; minute <= 32; minute++ {
				step := minute / 5
				if minute >= 31 {
					step = 0
				}
				for repeat := range 2 {
					end := at.Add(time.Duration(minute) * time.Minute)
					scan := lifecycleScan(end, int64(20-step), 0)
					if kind == "latency" {
						scan = lifecycleScan(end, 0, 600-20*step)
					}
					digest := recordSignals(t, m, scan)
					f := scan.Findings[0]
					if minute == 31 && (f.Trend != "worsening" || f.NextAction != "capture_now" ||
						f.Previous == nil || !f.Previous.WindowEnd.Equal(end.Add(-time.Minute))) {
						t.Fatalf("lost escalation: %+v", f)
					}
					wantChange := repeat == 0 && (minute == 0 || minute == 31)
					if (digest != previous) != wantChange {
						t.Fatalf("minute %d repeat %d: digest changed=%v, want %v", minute, repeat, digest != previous, wantChange)
					}
					previous = digest
				}
			}
		})
	}
}

func TestIncidentLifecycleExactRateThreshold(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	m := new(management)
	var previous [32]byte
	for i, tc := range []struct {
		failures, total int64
		trend           string
	}{
		{8, 60, "new"},
		{11, 60, "worsening"},
		{16, 120, "improving"},
		{109, 600, "stable"},
		{110, 600, "worsening"},
	} {
		scan := lifecycleScan(at.Add(time.Duration(i)*time.Minute), tc.failures, 0)
		scan.Findings[0].RequestCount = tc.total
		digest := recordSignals(t, m, scan)
		f := scan.Findings[0]
		if f.Trend != tc.trend || (digest != previous) != (tc.trend != "stable") || (f.NextAction == "capture_now") != (tc.trend == "worsening") {
			t.Fatalf("%d/%d: got %+v, digest changed=%v", tc.failures, tc.total, f, digest != previous)
		}
		previous = digest
	}

	// These two deltas round to the same float but straddle the threshold.
	ref := incidentMeasurement{ServerErrors: 1, RequestCount: 10}
	now := incidentMeasurement{ServerErrors: 150_000_000_000_000_000, RequestCount: 1_000_000_000_000_000_000}
	if !now.materialRateChange(ref) {
		t.Fatal("missed exact five-point increase")
	}
	now.ServerErrors--
	if now.materialRateChange(ref) {
		t.Fatal("rounded a smaller increase up to five points")
	}
}

func TestIncidentLifecycleCriticalThresholdNotifies(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	for _, tc := range []struct {
		name     string
		failures int64
		p95      int
	}{
		{"5xx", 24, 0},
		{"latency", 0, 399},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			var previous [32]byte
			for i, delta := range []int{0, 1, 2, 0} {
				failures, p95 := tc.failures, tc.p95
				if p95 != 0 {
					p95 += delta
				} else {
					failures += int64(delta)
				}
				s := lifecycleScan(at.Add(time.Duration(i)*time.Minute), failures, p95)
				digest := recordSignals(t, m, s)
				f := s.Findings[0]
				critical := i == 1 || i == 2
				if (f.Severity == "critical") != critical || (f.NextAction == "capture_now") != critical ||
					(digest != previous) != (i != 2) {
					t.Fatalf("step %d changed=%t, finding=%+v", i, digest != previous, f)
				}
				previous = digest
			}
		})
	}
}

func TestIncidentLifecyclePreservesEvidenceAcrossGaps(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	for _, mode := range []string{"stale", "partial", "concurrent", "sparse"} {
		t.Run(mode, func(t *testing.T) {
			m := new(management)
			first := lifecycleScan(at, 24, 0)
			gap := lifecycleScan(at, 0, 0)
			gap.Partial = true
			switch mode {
			case "stale":
				gap.WindowEnd = at.Add(time.Minute)
				gap.ServingDeploymentIDs = nil
			case "sparse":
				gap = lifecycleScan(at, 3, 0)
				gap.Findings[0].RequestCount = 3
			}
			if mode == "concurrent" {
				pending, err := m.trackIncidentSignals(t.Context(), gap, appArgs{App: gap.App})
				if err != nil {
					t.Fatal(err)
				}
				recordSignals(t, m, first)
				m.incidentHistory.reconcile(pending, nil)
			} else {
				recordSignals(t, m, first)
				recordSignals(t, m, gap)
			}
			if !gap.Partial || len(gap.FollowUp) != 0 {
				t.Fatalf("unexpected evidence during gap: %+v", gap)
			}
			next := lifecycleScan(at.Add(2*time.Minute), 34, 0)
			recordSignals(t, m, next)
			if f := next.Findings[0]; f.Trend != "worsening" || f.Previous == nil || f.Previous.ServerErrors != 24 {
				t.Fatalf("lost initial observation: %+v", f)
			}
		})
	}
}

func TestIncidentLifecycleOverlappingMinutes(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	for _, tc := range []struct {
		name                                        string
		gapFirst, changedRelease, expired, complete bool
	}{
		{name: "observation first"},
		{name: "complete observation first", complete: true},
		{name: "complete clear first", complete: true, gapFirst: true},
		{name: "gap first", gapFirst: true},
		{name: "release changed", changedRelease: true},
		{name: "late previous release", gapFirst: true, changedRelease: true},
		{name: "expired", expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			observed := lifecycleScan(at, 10, 0)
			if tc.changedRelease {
				observed.ServingDeploymentIDs = []string{"old-release"}
			}
			if tc.expired {
				observed.WindowEnd = at.Add(-incidentHistoryTTL)
			}
			gap := lifecycleScan(at.Add(time.Minute), 0, 0)
			gap.Partial = !tc.complete
			gap.Checks = []signalCheck{{Signal: "health", Status: "clear"}}
			// Both readers finish collection before either passes its final
			// authorization check. Exercise both orders without clock sleeps.
			first, err := m.trackIncidentSignals(t.Context(), observed, appArgs{})
			if err != nil {
				t.Fatal(err)
			}
			second, err := m.trackIncidentSignals(t.Context(), gap, appArgs{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.gapFirst {
				first, second = second, first
			}
			m.incidentHistory.reconcile(first, nil)
			m.incidentHistory.reconcile(second, nil)
			if latest := m.incidentHistory.load(first.scope); !latest.end.Equal(gap.WindowEnd) || len(gap.FollowUp) != 0 {
				t.Fatal("gap rewound history or surfaced stale findings")
			}
			next := lifecycleScan(at.Add(2*time.Minute), 18, 0)
			recordSignals(t, m, next)
			got := next.Findings[0]
			if tc.changedRelease || tc.expired {
				if got.Trend != "new" || got.Previous != nil {
					t.Fatalf("invalid baseline: %+v", got)
				}
			} else if got.Trend != "worsening" || got.NextAction != "capture_now" || got.Previous == nil || got.Previous.ServerErrors != 10 {
				t.Fatalf("lost escalation: %+v", got)
			}
		})
	}
}

func TestIncidentLifecycleOverlappingBaselineChanges(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	for _, tc := range []struct {
		name                    string
		switchRelease, gapFirst bool
	}{
		{name: "corrected minute"},
		{name: "late correction", gapFirst: true},
		{name: "intervening release", switchRelease: true},
		{name: "late intervening release", switchRelease: true, gapFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			original := lifecycleScan(at, 6, 0)
			recordSignals(t, m, original)
			correction := lifecycleScan(at, 18, 0)
			if tc.switchRelease {
				correction = lifecycleScan(at.Add(time.Minute), 0, 0)
				correction.ServingDeploymentIDs = []string{"other-release"}
			}
			gap := lifecycleScan(at.Add(2*time.Minute), 0, 0)
			gap.Partial = true
			pending := func(scan *incidentSignals) *incidentFrame {
				t.Helper()
				f, err := m.trackIncidentSignals(t.Context(), scan, appArgs{})
				if err != nil || f == nil {
					t.Fatalf("tracking scan: %v", err)
				}
				return f
			}
			// Both scans read the same 6% baseline before either commits.
			first, second := pending(correction), pending(gap)
			if tc.gapFirst {
				first, second = second, first
			}
			m.incidentHistory.reconcile(first, nil)
			published := m.incidentHistory.load(first.scope)
			m.incidentHistory.reconcile(second, nil)
			if tc.gapFirst && published.current[original.Findings[0].IncidentID].last.ServerErrors != 6 {
				t.Fatal("late commit mutated a published gap")
			}
			next := lifecycleScan(at.Add(3*time.Minute), 12, 0)
			recordSignals(t, m, next)
			got := next.Findings[0]
			if tc.switchRelease {
				if got.Trend != "new" || got.Previous != nil {
					t.Fatalf("compared across a release change: %+v", got)
				}
			} else if got.Trend != "improving" || got.Previous == nil || got.Previous.ServerErrors != 18 || got.NextAction != "capture" {
				t.Fatalf("lost corrected observation: %+v", got)
			}
		})
	}
}

func TestIncidentLifecycleOverlappingResolution(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	end := at.Add(5 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.DebugRouteRecoveryEvidence{
			AppID: "app-one", Scope: "default", Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"},
			ServingDeploymentIDs: []string{"current-release"}, Coverage: "observed_only", RequestCount: 100,
			WindowStart: at, WindowEnd: end,
		})
	}))
	defer server.Close()
	for _, clearFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("clearFirst=%t", clearFirst), func(t *testing.T) {
			m := &management{client: api.NewClient(server.URL, testToken)}
			initial := lifecycleScan(at, 10, 0)
			initial.Findings[0].RequestCount = 200
			recordSignals(t, m, initial)
			failure := lifecycleScan(end.Add(-time.Minute), 10, 0)
			clear := lifecycleScan(end, 0, 0)
			clear.Status = "no_signals"
			pending := func(out *incidentSignals) *incidentFrame {
				t.Helper()
				f, err := m.trackIncidentSignals(t.Context(), out, appArgs{App: "alpha"})
				if err != nil || f == nil {
					t.Fatalf("pending scan: %v", err)
				}
				return f
			}
			active, check := pending(failure), pending(clear)
			if len(clear.FollowUp) != 1 || clear.FollowUp[0].Trend != "resolved" {
				t.Fatalf("expected preliminary resolution: %+v", clear)
			}
			if clearFirst {
				m.incidentHistory.commitScan(check, clear)
				m.incidentHistory.commitScan(active, failure)
				if clear.FollowUp[0].Trend != "resolved" {
					t.Fatal("modified a delivered response")
				}
			} else {
				m.incidentHistory.commitScan(active, failure)
				m.incidentHistory.commitScan(check, clear)
				if clear.FollowUp[0].Trend != "inconclusive" || !clear.Partial || clear.Status != "inconclusive" {
					t.Fatalf("stale resolution delivered: %+v", clear)
				}
			}
			reread := lifecycleScan(end, 0, 0)
			recordSignals(t, m, reread)
			if len(reread.FollowUp) != 1 || reread.FollowUp[0].Reason != "awaiting_full_window" || !reread.Partial {
				t.Fatalf("stale cached check: %+v", reread.FollowUp)
			}
			next := lifecycleScan(end.Add(time.Minute), 15, 0)
			recordSignals(t, m, next)
			if got := next.Findings[0]; got.Trend != "worsening" || got.NextAction != "capture_now" || got.Previous == nil || !got.Previous.WindowEnd.Equal(failure.WindowEnd) {
				t.Fatalf("lost active incident: %+v", got)
			}
		})
	}
}

func TestIncidentLifecycleOverlappingActiveRechecks(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	for _, late := range []bool{false, true} {
		for _, minute := range []int{1, 5} {
			t.Run(fmt.Sprintf("late=%t/minute=%d", late, minute), func(t *testing.T) {
				var reads atomic.Int32
				end := at.Add(6 * time.Minute)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reads.Add(1)
					q := r.URL.Query()
					e := api.DebugRouteRecoveryEvidence{
						AppID: "app-one", Scope: "default", ServingDeploymentIDs: []string{"current-release"},
						Route:       api.DebugRouteSelector{Method: q.Get("method"), Path: q.Get("path")},
						WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						Coverage: "observed_only", RequestCount: 100, ServerErrors: 14,
					}
					if q.Get("signal") == "latency" {
						e.Latency = &api.DebugRouteLatencyWindow{WindowStart: e.WindowStart, WindowEnd: end,
							DeploymentID: "current-release", RequestCount: e.RequestCount, P95MS: 450}
					}
					_ = json.NewEncoder(w).Encode(e)
				}))
				defer server.Close()
				m := &management{client: api.NewClient(server.URL, testToken)}
				recordSignals(t, m, lifecycleScan(at, 20, 600))
				mid := lifecycleScan(at.Add(time.Duration(minute)*time.Minute), 5, 300)
				scan := lifecycleScan(end, 0, 0)
				scan.Status = "no_signals"
				pending := func(out *incidentSignals) *incidentFrame {
					t.Helper()
					f, err := m.trackIncidentSignals(t.Context(), out, appArgs{App: out.App})
					if err != nil || f == nil {
						t.Fatalf("track scan: %v", err)
					}
					return f
				}
				a, b := pending(mid), pending(scan)
				if late {
					m.incidentHistory.commitScan(b, scan)
				}
				m.incidentHistory.commitScan(a, mid)
				if !late {
					m.incidentHistory.commitScan(b, scan)
				}
				reread := lifecycleScan(end, 0, 0)
				reread.Status = "no_signals"
				recordSignals(t, m, reread)
				if reads.Load() != 2 {
					t.Fatalf("repeated native reads: %d", reads.Load())
				}
				for _, out := range []*incidentSignals{scan, reread} {
					if len(out.FollowUp) != 2 {
						t.Fatalf("lost route: %+v", out)
					}
					for _, s := range out.FollowUp {
						switch {
						case late && out == scan:
							if s.Trend != "improving" || s.Previous == nil || !s.Previous.WindowEnd.Equal(at) {
								t.Fatalf("modified delivered response: %+v", s)
							}
						case s.Previous == nil || !s.Previous.WindowEnd.Equal(mid.WindowEnd):
							t.Fatalf("stale baseline: %+v", s)
						case minute == 5:
							if s.Reason != "awaiting_full_window" || s.Trend != "inconclusive" || out.Status != "inconclusive" || !out.Partial {
								t.Fatalf("overlapping recheck: %+v", out)
							}
						default:
							if s.Trend != "worsening" || s.NextAction != "verify_recovery" || !s.anchor.WindowEnd.Equal(end) || out.Status != "detected" {
								t.Fatalf("lost escalation: %+v", s)
							}
						}
					}
				}
			})
		}
	}
}

func TestIncidentLifecycleSparseOutage(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-12 * time.Minute)
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		end, _ := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
		_ = json.NewEncoder(w).Encode(api.DebugRouteRecoveryEvidence{
			AppID: "app-one", Scope: "default", ServingDeploymentIDs: []string{"current-release"},
			Route:       api.DebugRouteSelector{Method: "POST", Path: "/checkout"},
			WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
			Coverage: "observed_only", RequestCount: 200, ServerErrors: 5,
		})
	}))
	defer server.Close()
	start := func(initial int64) *management {
		t.Helper()
		m := &management{client: api.NewClient(server.URL, testToken)}
		if initial > 0 {
			recordSignals(t, m, lifecycleScan(at, initial, 0))
		}
		outage := lifecycleScan(at.Add(4*time.Minute), 5, 0)
		outage.Findings[0].RequestCount = 5
		recordSignals(t, m, outage)
		if !outage.Partial || outage.Findings[0].Trend != "inconclusive" {
			t.Fatalf("small sample used for trend: %+v", outage)
		}
		return m
	}
	for _, initial := range []int64{0, 20} {
		m := start(initial)
		before := reads.Load()
		early := lifecycleScan(at.Add(5*time.Minute), 0, 0)
		early.Status = "no_signals"
		recordSignals(t, m, early)
		if reads.Load() != before || early.Status != "inconclusive" || len(early.FollowUp) != 1 ||
			early.FollowUp[0].Reason != "awaiting_full_window" || early.FollowUp[0].Previous == nil ||
			early.FollowUp[0].Previous.ServerErrors != 5 {
			t.Fatalf("early clearance: %+v", early)
		}
		clear := lifecycleScan(at.Add(9*time.Minute), 0, 0)
		recordSignals(t, m, clear)
		if reads.Load() != before+1 || len(clear.FollowUp) != 1 || clear.FollowUp[0].Trend != "resolved" {
			t.Fatalf("did not resolve after full window: %+v", clear)
		}
	}
	m := start(20)
	next := lifecycleScan(at.Add(6*time.Minute), 30, 0)
	recordSignals(t, m, next)
	if s := next.Findings[0]; s.Trend != "worsening" || s.Previous == nil || !s.Previous.WindowEnd.Equal(at) {
		t.Fatalf("lost comparison sample: %+v", s)
	}
}

func TestIncidentLifecycleAtCapacityKeepsDirectSamples(t *testing.T) {
	m := new(management)
	at := time.Now().UTC().Truncate(time.Minute)
	scan := func(minute, first, count int, errors int64) *incidentSignals {
		t.Helper()
		out := lifecycleScan(at.Add(time.Duration(minute)*time.Minute), 0, 0)
		out.Partial = true
		for i := range count {
			s := lifecycleScan(out.WindowEnd, errors, 0).Findings[0]
			s.Route.Path = fmt.Sprintf("/shop/%d", first+i)
			out.Findings = append(out.Findings, s)
		}
		recordSignals(t, m, out)
		return out
	}
	scan(0, 1, 10, 10)
	scan(1, 11, 10, 10)
	scan(2, 21, 4, 10)
	fresh := scan(2, 25, 1, 10)
	key := incidentScope{fresh.AppID, fresh.ProjectID, fresh.EnvironmentID, fresh.Scope}
	tracks := m.incidentHistory.load(key).current
	if len(tracks) != incidentTrackLimit || !tracks[fresh.Findings[0].IncidentID].last.WindowEnd.Equal(fresh.WindowEnd) {
		t.Fatal("latest sample lost at capacity")
	}
	if got := scan(3, 25, 1, 15).Findings[0]; got.Trend != "worsening" || got.NextAction != "capture_now" {
		t.Fatalf("unexpected escalation: %+v", got)
	}
}

func TestIncidentLifecycleAppHealthGap(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	observation := func(end time.Time, failures int64) *incidentSignals {
		s := lifecycleScan(end, failures, 0)
		s.Findings[0].Kind, s.Findings[0].Route = api.AppHealthTriageRequestErrors, nil
		s.Checks = []signalCheck{{Signal: "health", Status: "detected"}}
		return s
	}
	for _, tc := range []struct {
		name, health, want string
		gap, next          time.Duration
	}{
		{"unconfirmed", "inconclusive", "worsening", time.Minute, 2 * time.Minute},
		{"expired", "inconclusive", "new", incidentHistoryTTL, incidentHistoryTTL + time.Minute},
		{"clear despite route gap", "clear", "new", time.Minute, 2 * time.Minute},
		{"same minute clear", "clear", "new", 0, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			recordSignals(t, m, observation(at, 24))
			gap := lifecycleScan(at.Add(tc.gap), 0, 0)
			gap.Partial, gap.Status = true, "inconclusive"
			gap.Checks = []signalCheck{{Signal: "health", Status: tc.health}, {Signal: "errors", Status: "insufficient_evidence"}}
			recordSignals(t, m, gap)
			if len(gap.Findings)+len(gap.FollowUp) != 0 {
				t.Fatal("replayed an unobserved health finding")
			}
			next := observation(at.Add(tc.next), 34)
			recordSignals(t, m, next)
			got := next.Findings[0]
			if got.Trend != tc.want || (tc.want == "new") != (got.Previous == nil) ||
				got.Previous != nil && (got.Previous.ServerErrors != 24 || !got.Previous.WindowEnd.Equal(at)) {
				t.Fatalf("unexpected health comparison: %+v", got)
			}
		})
	}
}

func TestIncidentLifecycleBoundaries(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute)
	m := new(management)
	initial := lifecycleScan(at, 18, 0)
	recordSignals(t, m, initial)
	for _, tc := range []struct {
		name   string
		change func(*incidentSignals)
		want   string
	}{
		{"other app", func(s *incidentSignals) { s.AppID = "other" }, "new"},
		{"other project", func(s *incidentSignals) { s.ProjectID = "other" }, "new"},
		{"other environment", func(s *incidentSignals) { s.EnvironmentID = "replacement" }, "new"},
		{"older read", func(s *incidentSignals) { s.WindowEnd = at.Add(-time.Minute) }, "inconclusive"},
		{"less traffic", func(s *incidentSignals) { s.Findings[0].RequestCount = 10; s.Findings[0].ServerErrors = 10 }, "inconclusive"},
		{"different release", func(s *incidentSignals) { s.ServingDeploymentIDs = []string{"next"} }, "new"},
		{"split traffic", func(s *incidentSignals) { s.ServingDeploymentIDs = []string{"next", "other"} }, "inconclusive"},
		{"expired", func(s *incidentSignals) { s.WindowEnd = at.Add(incidentHistoryTTL + time.Minute) }, "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			recordSignals(t, m, lifecycleScan(at, 18, 0))
			s := lifecycleScan(at.Add(time.Minute), 50, 0)
			tc.change(s)
			recordSignals(t, m, s)
			if got := s.Findings[0]; got.Trend != tc.want || got.Previous != nil || len(s.FollowUp) != 0 {
				t.Fatalf("crossed scope: %+v", s)
			}
		})
	}
	for i := range incidentScopeLimit + 3 {
		s := lifecycleScan(at, 20, 0)
		s.AppID = fmt.Sprintf("app-%d", i)
		recordSignals(t, m, s)
	}
	if len(m.incidentHistory.frames) != incidentScopeLimit {
		t.Fatal("unbounded history")
	}
}

func TestIncidentLifecycleFollowUp(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	for _, tc := range []struct {
		mode, trend, reason string
		latency             bool
	}{
		{"clear", "resolved", "http_5xx_below_threshold", false},
		{"sparse", "inconclusive", "insufficient_traffic", false},
		{"unchanged", "stable", "http_5xx_threshold_met", false},
		{"wrong release", "inconclusive", "evidence_unavailable", false},
		{"wrong route", "inconclusive", "evidence_unavailable", false},
		{"wrong window", "inconclusive", "evidence_unavailable", false},
		{"clear", "resolved", "p95_within_recovery_target", true},
		{"unchanged", "stable", "p95_above_recovery_target", true},
		{"sparse", "inconclusive", "insufficient_traffic", true},
		{"hidden regression", "worsening", "p95_above_recovery_target", true},
	} {
		t.Run(tc.mode+"/"+tc.reason, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Path != "/v1/apps/alpha/debug/requests/route-recovery" || q.Get("compare_rollout") != "" || q.Get("compare_success") != "" || (q.Get("signal") == "latency") != tc.latency {
					t.Errorf("unexpected enrichment %s", r.URL)
				}
				end, _ := time.Parse(time.RFC3339, q.Get("until"))
				e := api.DebugRouteRecoveryEvidence{AppID: "app-one", Scope: "default", Route: api.DebugRouteSelector{Method: q.Get("method"), Path: q.Get("path")}, ServingDeploymentIDs: []string{"current-release"}, Coverage: "observed_only", RequestCount: 150, WindowEnd: end, WindowStart: end.Add(-api.AppHealthMetricsWindow)}
				p95 := 100
				switch tc.mode {
				case "sparse":
					e.RequestCount = 10
				case "unchanged":
					e.ServerErrors = 27
					p95 = 300
				case "hidden regression":
					p95 = 580
				case "wrong release":
					e.ServingDeploymentIDs = []string{"other"}
				case "wrong route":
					e.Route.Path = "/other"
				case "wrong window":
					e.WindowEnd = at
				}
				if tc.latency {
					e.Latency = &api.DebugRouteLatencyWindow{WindowStart: e.WindowStart, WindowEnd: end, DeploymentID: "current-release", RequestCount: e.RequestCount, P95MS: p95}
				}
				_ = json.NewEncoder(w).Encode(e)
			}))
			defer server.Close()
			m := &management{client: api.NewClient(server.URL, testToken)}
			s := lifecycleScan(at, 18, 0)
			if tc.latency {
				s = lifecycleScan(at, 0, 300)
			}
			recordSignals(t, m, s)
			early := lifecycleScan(at.Add(time.Minute), 0, 0)
			recordSignals(t, m, early)
			if len(early.FollowUp) != 1 || early.FollowUp[0].Reason != "awaiting_full_window" || !early.Partial || reads.Load() != 0 {
				t.Fatalf("early clearance: %+v", early)
			}
			gap := lifecycleScan(at.Add(api.AppHealthMetricsWindow), 0, 0)
			gap.Partial = true
			recordSignals(t, m, gap)
			if len(gap.FollowUp) != 0 || reads.Load() != 0 {
				t.Fatal("read past incomplete coverage")
			}
			for range 2 {
				check := lifecycleScan(at.Add(6*time.Minute), 0, 0)
				recordSignals(t, m, check)
				if len(check.FollowUp) != 1 || reads.Load() != 1 {
					t.Fatalf("missing or repeated check: %+v reads=%d", check, reads.Load())
				}
				got := check.FollowUp[0]
				if got.Trend != tc.trend || got.Reason != tc.reason || got.IncidentID != s.Findings[0].IncidentID || got.Capture != nil {
					t.Fatalf("wrong follow up: %+v", got)
				}
			}
			if tc.trend == "resolved" {
				next := lifecycleScan(at.Add(7*time.Minute), 0, 0)
				recordSignals(t, m, next)
				if len(next.FollowUp) != 0 || reads.Load() != 1 {
					t.Fatal("repeated resolution")
				}
			}
		})
	}
}

func TestIncidentLifecycleConcurrentScans(t *testing.T) {
	m := new(management)
	at := time.Now().Truncate(time.Minute)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			s := lifecycleScan(at.Add(time.Duration(i)*time.Minute), int64(i+10), 0)
			f, err := m.trackIncidentSignals(context.Background(), s, appArgs{App: "alpha"})
			if err != nil {
				t.Error(err)
				return
			}
			m.incidentHistory.reconcile(f, nil)
		})
	}
	wg.Wait()
	current := lifecycleScan(at.Add(32*time.Minute), 88, 0)
	recordSignals(t, m, current)
	if current.Findings[0].Trend != "worsening" {
		t.Fatalf("stale result replaced newest: %+v", current)
	}
}

// A real MCP client sees one URI-only update, then a tool and resource read
// agree on the evidence. Backdate the initial frame to avoid a minute sleep.
func TestAgentWorkflowIncidentLifecycle(t *testing.T) {
	const uri = "gregale://default/apps/alpha/incident-signals"
	f, b := newIncidentSignalsFixture(t, false)
	f.mode.Store("both")
	h := connectSubscriptionHarness(t, b, Options{APIBase: b.URL}, "2026-07-28", true)
	h.subscribe(t, uri)
	history := &h.manager.incidentHistory
	history.mu.Lock()
	for key, frame := range history.frames {
		old := *frame
		old.end = frame.end.Add(-time.Minute)
		old.current = make(map[string]incidentTrack)
		for id, row := range frame.current {
			row.last.WindowEnd = old.end
			row.quantified.WindowEnd = old.end
			row.reference.WindowEnd = old.end
			old.current[id] = row
		}
		history.frames[key] = &old
	}
	history.mu.Unlock()
	f.mode.Store("surge")
	h.manager.subscriptions.mu.Lock()
	for group := range h.manager.subscriptions.groups {
		group.subscriptions[uri].signalWindow = time.Time{}
	}
	h.manager.subscriptions.mu.Unlock()
	select {
	case update := <-h.updates:
		raw, _ := json.Marshal(update)
		if update.URI != uri || strings.Contains(string(raw), "/checkout") || strings.Contains(string(raw), "critical") {
			t.Fatalf("leaked incident: %s", raw)
		}
	case <-h.ctx.Done():
		t.Fatal("missing escalation")
	}
	res, err := h.client.ReadResource(h.ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(res.Contents) != 1 {
		t.Fatalf("missing resource: %v", err)
	}
	var out incidentSignals
	if json.Unmarshal([]byte(res.Contents[0].Text), &out) != nil || len(out.Findings) != 2 {
		t.Fatal("invalid resource")
	}
	a := out.Findings[0]
	if a.Trend != "worsening" || a.Severity != "critical" || a.Previous == nil || a.Previous.ServerErrors != 18 || a.ServerErrors != 54 || a.Capture == nil {
		t.Fatalf("bad comparison: %+v", a)
	}
	result := callTool(t, h.ctx, h.client, scanIncidentSignalsTool, appArgs{App: "alpha"}, false)
	signals := decodeField[[]incidentSignal](t, result, "findings")
	if len(signals) != 2 || signals[0].IncidentID != a.IncidentID || signals[0].Trend != "worsening" || signals[1].Trend != "stable" || f.captures.Load() != 0 {
		t.Fatalf("signal changed on reread: %+v", signals)
	}
	select {
	case <-h.updates:
		t.Fatal("duplicate escalation")
	case <-time.After(70 * time.Millisecond):
	}
}

func TestIncidentLifecycleOverlappingDelivery(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	for _, tc := range []struct {
		name                          string
		initial, intervening, current int64
		switchRelease                 bool
		trend, action                 string
	}{
		{name: "missed escalation", initial: 20, intervening: 5, current: 14, trend: "worsening", action: "capture_now"},
		{name: "false escalation", initial: 5, intervening: 20, current: 14, trend: "improving", action: "capture"},
		{name: "new comparison anchor", initial: 14, intervening: 5, current: 14, trend: "worsening", action: "capture_now"},
		{name: "intervening release", initial: 20, intervening: 5, current: 14, switchRelease: true, trend: "new", action: "capture"},
		{name: "unverified new route", intervening: 20},
		{name: "new route alongside finding", intervening: 20, current: 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := new(management)
			recordSignals(t, m, lifecycleScan(at, tc.initial, 0))
			mid := lifecycleScan(at.Add(time.Minute), tc.intervening, 0)
			if tc.switchRelease {
				mid.ServingDeploymentIDs = []string{"other"}
			}
			if tc.current != 0 && tc.trend == "" {
				mid.Findings[0].Route.Path = "/other"
			}
			capture := &Recovery{Action: "capture"}
			scan := func() *incidentSignals {
				out := lifecycleScan(at.Add(2*time.Minute), tc.current, 0)
				if tc.current == 0 {
					out.Status = "no_signals"
				} else {
					out.Findings[0].Capture = capture
				}
				return out
			}
			pending := func(out *incidentSignals) *incidentFrame {
				t.Helper()
				f, err := m.trackIncidentSignals(t.Context(), out, appArgs{})
				if err != nil || f == nil {
					t.Fatalf("pending scan: %v", err)
				}
				return f
			}
			out := scan()
			first, second := pending(mid), pending(out)
			m.incidentHistory.commitScan(first, mid)
			m.incidentHistory.commitScan(second, out)
			if tc.trend != "" {
				got := out.Findings[0]
				if got.Trend != tc.trend || got.NextAction != tc.action || got.Capture != capture ||
					tc.switchRelease && got.Previous != nil || !tc.switchRelease && (got.Previous == nil || got.Previous.ServerErrors != tc.intervening) {
					t.Fatalf("wrong comparison at delivery: %+v", got)
				}
			} else {
				if !out.Partial || len(out.FollowUp) != 1 || out.FollowUp[0].Reason != "awaiting_full_window" ||
					out.FollowUp[0].IncidentID != mid.Findings[0].IncidentID || out.FollowUp[0].NextAction != "rescan" ||
					tc.current == 0 && out.Status != "inconclusive" || tc.current != 0 && out.Status != "detected" {
					t.Fatalf("missed unverified route: %+v", out)
				}
			}
			digest, err := out.digest()
			if err != nil {
				t.Fatal(err)
			}
			again := scan()
			if recordSignals(t, m, again) != digest {
				t.Fatalf("reread changed the notification: %+v -> %+v", out, again)
			}
		})
	}
}
