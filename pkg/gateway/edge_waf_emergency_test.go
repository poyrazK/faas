package gateway

// adr: 20261202210153 — WAF emergency rules run in-path for every app: an
// observe match is recorded and passes, a block match answers 403 naming the
// rule, an app's exclusions reach the check, and the body prefix is read only
// when an active rule needs it and is shared with the app's waf rules.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

type fakeWAFEmergency struct {
	active, body bool
	result       WAFEmergencyResult
	calls        int
	last         WAFSample
	exclude      []string
	// activeExclude is what EmergencyRulesActive was asked about.
	activeExclude []string
}

func (f *fakeWAFEmergency) EmergencyRulesActive(exclude []string) (bool, bool) {
	f.activeExclude = exclude
	return f.active, f.body
}

func (f *fakeWAFEmergency) CheckEmergency(s WAFSample, exclude []string) WAFEmergencyResult {
	f.calls++
	f.last, f.exclude = s, exclude
	return f.result
}

func emergencyMatch(mode string) WAFEmergencyMatch {
	return WAFEmergencyMatch{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: mode,
		RuleUUID: api.EdgeWAFEmergencyRuleUUID("GM-0001"), SecLangID: 10001}
}

func TestApplyWAFEmergency(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1", WAFEmergencyExclusions: []string{"GM-0007"}}
	for _, tc := range []struct {
		name        string
		checker     *fakeWAFEmergency
		wantHandled bool
		wantCalls   int
		wantEvent   string
	}{
		{name: "no active rule", checker: &fakeWAFEmergency{}, wantCalls: 0},
		{name: "clean", checker: &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineClean}}, wantCalls: 1},
		{name: "skipped passes", checker: &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineSkipped, SkipReason: WAFInlineSkipBudget}}, wantCalls: 1},
		{name: "observe records", checker: &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineDetected,
			Matches: []WAFEmergencyMatch{emergencyMatch(api.EdgeWAFEmergencyModeObserve)}}}, wantCalls: 1, wantEvent: EdgeRuleEventDetected},
		{name: "block refuses", checker: &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineDetected,
			Matches: []WAFEmergencyMatch{emergencyMatch(api.EdgeWAFEmergencyModeBlock)}}}, wantHandled: true, wantCalls: 1, wantEvent: EdgeRuleEventBlocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := &wafEventsRecorder{allowDetections: true}
			h := (&Handler{edgeRuleHits: events}).WithWAFEmergencyChecker(tc.checker)
			r := httptest.NewRequest(http.MethodGet, "http://app.example.test/api?x=1", nil)
			r.Header.Set("User-Agent", "${jndi:ldap://x/a}")
			w := httptest.NewRecorder()
			if got := h.applyWAFEmergency(w, r, app, &wafInlineBody{}); got != tc.wantHandled {
				t.Fatalf("handled = %v, want %v", got, tc.wantHandled)
			}
			if tc.checker.calls != tc.wantCalls {
				t.Fatalf("checks = %d, want %d", tc.checker.calls, tc.wantCalls)
			}
			if tc.wantCalls > 0 {
				if !slices.Equal(tc.checker.exclude, app.WAFEmergencyExclusions) || tc.checker.last.AppID != "app-1" || tc.checker.last.URI != "/api?x=1" {
					t.Errorf("checked %+v with exclusions %v", tc.checker.last, tc.checker.exclude)
				}
				if tc.checker.last.Body != nil {
					t.Error("read the body although no active rule needs it")
				}
			}
			if tc.wantHandled {
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "GM-0001") || !strings.Contains(w.Body.String(), "CVE-2021-44228") {
					t.Errorf("response = %d %s, want a 403 naming the rule", w.Code, w.Body.String())
				}
			}
			if tc.wantEvent == "" {
				if len(events.events) != 0 {
					t.Errorf("events = %+v, want none", events.events)
				}
				return
			}
			if len(events.events) != 1 {
				t.Fatalf("events = %+v, want one", events.events)
			}
			ev := events.events[0]
			if ev.Outcome != tc.wantEvent || ev.RuleID != api.EdgeWAFEmergencyRuleUUID("GM-0001") || ev.AppID != "app-1" || !slices.Equal(ev.WAFRuleIDs, []int{10001}) {
				t.Errorf("event = %+v", ev)
			}
		})
	}
}

// A skipped check is counted by reason, so operators can tell an app's spent
// budget from a node short of check slots.
// adr: 20261202210153 amendment 4 — a network over its share while a block
// rule applies gets 429 with Retry-After, counted as refused and as a
// network_budget skip.
func TestApplyWAFEmergencyRefusesNetworkOverShare(t *testing.T) {
	m := NewMetrics()
	checker := &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineSkipped, SkipReason: WAFInlineSkipNetworkBudget, Refuse: true}}
	h := (&Handler{metrics: m}).WithWAFEmergencyChecker(checker)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil)
	if !h.applyWAFEmergency(rec, r, App{ID: "app-1"}, &wafInlineBody{}) {
		t.Fatal("over-share network passed")
	}
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" ||
		!strings.Contains(rec.Body.String(), api.CodeWAFEmergencyNetworkLimited) {
		t.Fatalf("answer = %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	if got := testutil.ToFloat64(m.wafEmergencyChecks.WithLabelValues("refused")); got != 1 {
		t.Errorf("refused checks = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.wafEmergencySkips.WithLabelValues("app-1", WAFInlineSkipNetworkBudget)); got != 1 {
		t.Errorf("network_budget skips = %v, want 1", got)
	}
}

func TestApplyWAFEmergencyCountsSkipReason(t *testing.T) {
	for _, reason := range []string{WAFInlineSkipBudget, WAFInlineSkipBusy, WAFInlineSkipAccountShare, WAFInlineSkipNetworkBudget} {
		m := NewMetrics()
		checker := &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineSkipped, SkipReason: reason}}
		h := (&Handler{metrics: m}).WithWAFEmergencyChecker(checker)
		r := httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil)
		if h.applyWAFEmergency(httptest.NewRecorder(), r, App{ID: "app-1"}, &wafInlineBody{}) {
			t.Fatalf("%s: skipped check refused the request", reason)
		}
		if got := testutil.ToFloat64(m.wafEmergencySkips.WithLabelValues("app-1", reason)); got != 1 {
			t.Errorf("%s: skips = %v, want 1", reason, got)
		}
		if got := testutil.ToFloat64(m.wafEmergencyChecks.WithLabelValues(WAFInlineSkipped)); got != 1 {
			t.Errorf("%s: skipped checks = %v, want 1", reason, got)
		}
	}
}

// A phase-2 rule reads the body prefix once; the app's waf rules reuse it and
// the app still receives the whole body.
func TestApplyWAFEmergencyReadsBodyOnce(t *testing.T) {
	checker := &fakeWAFEmergency{active: true, body: true, result: WAFEmergencyResult{Outcome: WAFInlineClean}}
	h := (&Handler{}).WithWAFEmergencyChecker(checker)
	const body = "name=../../etc/passwd"
	r := httptest.NewRequest(http.MethodPost, "http://app.example.test/upload", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := newDeadlineRecorder()
	var shared wafInlineBody
	if h.applyWAFEmergency(w, r, App{ID: "app-1", AccountID: "acct-1"}, &shared) {
		t.Fatal("clean check refused the request")
	}
	if string(checker.last.Body) != body || !shared.started || string(shared.buf) != body {
		t.Fatalf("checked body %q (read %v, held %q), want the body read once", checker.last.Body, shared.started, shared.buf)
	}
	if got, err := io.ReadAll(r.Body); err != nil || string(got) != body {
		t.Errorf("app received %q (%v), want the body unchanged", got, err)
	}
}

// emergencyEventsRecorder also samples emergency events on their own budget.
type emergencyEventsRecorder struct {
	wafEventsRecorder
	allowEmergency bool
	sampled        []string
}

func (f *emergencyEventsRecorder) SampleWAFEmergencyEvent(ruleID, appID string) bool {
	f.sampled = append(f.sampled, ruleID+"/"+appID)
	return f.allowEmergency
}

// A recorder with an emergency budget decides alone: the per-rule
// detection budget customers' own rules use is not touched.
func TestApplyWAFEmergencyUsesEmergencyEventBudget(t *testing.T) {
	for _, allow := range []bool{true, false} {
		rec := &emergencyEventsRecorder{wafEventsRecorder: wafEventsRecorder{allowDetections: true}, allowEmergency: allow}
		checker := &fakeWAFEmergency{active: true, result: WAFEmergencyResult{Outcome: WAFInlineDetected,
			Matches: []WAFEmergencyMatch{emergencyMatch(api.EdgeWAFEmergencyModeObserve)}}}
		h := (&Handler{edgeRuleHits: rec}).WithWAFEmergencyChecker(checker)
		r := httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil)
		h.applyWAFEmergency(httptest.NewRecorder(), r, App{ID: "app-1"}, &wafInlineBody{})
		want := 0
		if allow {
			want = 1
		}
		if len(rec.events) != want || !slices.Equal(rec.sampled, []string{api.EdgeWAFEmergencyRuleUUID("GM-0001") + "/app-1"}) {
			t.Errorf("allow=%v: events %d sampled %v", allow, len(rec.events), rec.sampled)
		}
	}
}

// adr: 20261202210153 — the body decision takes the app's exclusions, and
// the body prefix is read only where edge_waf_inline_body is released, as
// for kind=waf rules.
func TestApplyWAFEmergencyBodyReadGates(t *testing.T) {
	const body = "name=../../etc/passwd"
	for _, tc := range []struct {
		name     string
		released bool
		wantBody bool
	}{
		{name: "released", released: true, wantBody: true},
		{name: "not released", released: false, wantBody: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checker := &fakeWAFEmergency{active: true, body: true, result: WAFEmergencyResult{Outcome: WAFInlineClean}}
			account := "other-acct"
			if tc.released {
				account = "acct-1"
			}
			h := (&Handler{}).WithWAFEmergencyChecker(checker)
			h.WithEdgeFeatureFlags(edgeFeatureSet(account, platformflags.EdgeWAFInlineBody))
			r := httptest.NewRequest(http.MethodPost, "http://app.example.test/upload", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			app := App{ID: "app-1", AccountID: "acct-1", WAFEmergencyExclusions: []string{"GM-0009"}}
			if h.applyWAFEmergency(newDeadlineRecorder(), r, app, &wafInlineBody{}) {
				t.Fatal("clean check refused the request")
			}
			if !slices.Equal(checker.activeExclude, app.WAFEmergencyExclusions) {
				t.Errorf("asked about exclusions %v, want the app's", checker.activeExclude)
			}
			if got := checker.last.Body != nil; got != tc.wantBody {
				t.Errorf("read body = %v, want %v", got, tc.wantBody)
			}
		})
	}
}
