package gateway

// adr: 831 — amendment 24: a block rule's off-path detection of a request
// it let through counts toward the rule's penalty box like a refusal.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

var sampledPenaltyFlags = []string{platformflags.EdgeWAFBlocking, platformflags.EdgePenaltyBox, platformflags.EdgeWAFSampledPenalty,
	platformflags.EdgeWAFStrictInspection, platformflags.EdgeWAFInlineBody}

// without returns sampledPenaltyFlags less flag.
func without(flag string) []string {
	var out []string
	for _, f := range sampledPenaltyFlags {
		if f != flag {
			out = append(out, f)
		}
	}
	return out
}

func TestSampledWAFDetectionCountsTowardPenalty(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	penalty := api.EdgeRulePenalty{Seconds: 600, After: 1, WithinSeconds: 60}
	for name, tc := range map[string]struct {
		mode        string
		noPenalty   bool
		flags       []string
		inline      string
		crossSite   bool
		cookiesOnly bool
		oversized   bool
		wantBoxed   bool
		wantMaxLeft time.Duration
	}{
		"block rule, clean in-path check":   {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, wantBoxed: true},
		"block rule, skipped in-path check": {mode: api.EdgeWAFModeBlock, inline: WAFInlineSkipped, wantBoxed: true},
		"cross-site request is boxed briefly": {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, crossSite: true, wantBoxed: true,
			wantMaxLeft: api.EdgePenaltyCrossSiteMaxSeconds * time.Second},
		"cookie-only detection never boxes":     {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, cookiesOnly: true},
		"oversized detection never boxes":       {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, oversized: true},
		"rule without a penalty":                {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, noPenalty: true},
		"warn rule never boxes":                 {mode: api.EdgeWAFModeWarn, inline: WAFInlineClean},
		"observe rule never boxes":              {mode: api.EdgeWAFModeObserve, inline: WAFInlineClean},
		"flag off":                              {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, flags: without(platformflags.EdgeWAFSampledPenalty)},
		"penalty box flag off":                  {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, flags: without(platformflags.EdgePenaltyBox)},
		"strict inspection off":                 {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, flags: without(platformflags.EdgeWAFStrictInspection)},
		"in-path body checks off":               {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, flags: without(platformflags.EdgeWAFInlineBody)},
		"blocking flag off inspects as observe": {mode: api.EdgeWAFModeBlock, inline: WAFInlineClean, flags: without(platformflags.EdgeWAFBlocking)},
	} {
		t.Run(name, func(t *testing.T) {
			rule := &EdgeRuleWAFResolved{ID: "rule-1", AccountID: "acct-1", ParanoiaLevel: 1, AnomalyThreshold: 5, Mode: tc.mode}
			var matcher EdgeRuleMatcher = wafPenaltyMatcher{wafRuleMatcher: wafRuleMatcher{rule: rule}, penalty: penalty}
			if tc.noPenalty {
				matcher = wafRuleMatcher{rule: rule}
			}
			flags := tc.flags
			if flags == nil {
				flags = sampledPenaltyFlags
			}
			box := NewPenaltyBox()
			inspector := &recordingWAFInspector{}
			events := &penaltyEventsRecorder{allowBoxes: true}
			h := (&Handler{
				edgeRules:    matcher,
				wafInline:    &fakeWAFInline{result: WAFInlineResult{Outcome: tc.inline}},
				wafInspector: inspector,
				penaltyBox:   box,
				edgeRuleHits: events,
			}).WithEdgeFeatureFlags(edgeFeatureSet("acct-1", flags...))

			r := httptest.NewRequest(http.MethodPost, "http://shop.example.test/api/orders", strings.NewReader(`{"a":1}`))
			r.Header.Set("Content-Type", "application/json")
			r.RemoteAddr = "198.51.100.23:51234"
			if tc.crossSite {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			}
			w := httptest.NewRecorder()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK, request: r}
			handled, submit := h.applyEdgeRuleWAF(rec, r, app, rec)
			if handled {
				t.Fatalf("the request was refused in-path (status %d)", w.Code)
			}
			if submit == nil {
				t.Fatal("a request with a body was not sampled")
			}
			submit()
			if len(inspector.samples) != 1 {
				t.Fatalf("submitted %d samples, want 1", len(inspector.samples))
			}
			// The off-path check detects an attack.
			inspector.samples[0].PenalizeDetection(tc.cookiesOnly, tc.oversized)

			ruleID, left, boxed := box.Boxed(app.ID, challengeClientIP(r))
			if boxed != tc.wantBoxed {
				t.Fatalf("boxed = %v, want %v", boxed, tc.wantBoxed)
			}
			if !boxed {
				if len(events.events) != 0 {
					t.Fatalf("recorded %d boxed events without a box", len(events.events))
				}
				return
			}
			if ruleID != rule.ID {
				t.Fatalf("boxed by %q, want %q", ruleID, rule.ID)
			}
			if tc.wantMaxLeft > 0 && left > tc.wantMaxLeft {
				t.Fatalf("cross-site box lasts %v, want at most %v", left, tc.wantMaxLeft)
			}
			if len(events.events) != 1 || events.events[0].Outcome != EdgeRuleEventBoxed || events.events[0].Path != "/api/orders" {
				t.Fatalf("boxed events = %+v, want one for /api/orders", events.events)
			}
		})
	}
}

// A refusal in-path already counts toward the penalty; the request is not
// sampled, so the same attack cannot count twice.
func TestBlockedWAFRequestIsNotSampledForPenalty(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	rule := &EdgeRuleWAFResolved{ID: "rule-1", AccountID: "acct-1", ParanoiaLevel: 1, AnomalyThreshold: 5, Mode: api.EdgeWAFModeBlock}
	inspector := &recordingWAFInspector{}
	box := NewPenaltyBox()
	h := (&Handler{
		edgeRules:    wafPenaltyMatcher{wafRuleMatcher: wafRuleMatcher{rule: rule}, penalty: api.EdgeRulePenalty{Seconds: 600, After: 2, WithinSeconds: 60}},
		wafInline:    &fakeWAFInline{result: WAFInlineResult{Outcome: WAFInlineDetected}},
		wafInspector: inspector,
		penaltyBox:   box,
	}).WithEdgeFeatureFlags(edgeFeatureSet("acct-1", sampledPenaltyFlags...))
	r := httptest.NewRequest(http.MethodPost, "http://shop.example.test/api/orders", strings.NewReader(`{"a":"<script>"}`))
	r.RemoteAddr = "198.51.100.23:51234"
	w := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK, request: r}
	handled, submit := h.applyEdgeRuleWAF(rec, r, app, rec)
	if !handled || w.Code != http.StatusForbidden || submit != nil {
		t.Fatalf("handled=%v status=%d sampled=%v, want a 403 and no sample", handled, w.Code, submit != nil)
	}
	// One refusal of a two-refusal penalty: not boxed yet.
	if _, _, boxed := box.Boxed(app.ID, challengeClientIP(r)); boxed {
		t.Fatal("one refusal boxed a client whose penalty needs two")
	}
}
