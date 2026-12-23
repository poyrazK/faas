package analyticsrollup_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
)

func TestPreviousWindow(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	now := at("2026-12-21T15:30:00Z")
	day := 24 * time.Hour
	cases := []struct {
		name             string
		from, until      time.Time
		retention        time.Duration
		wantFrom, wantTo time.Time
		ok               bool
	}{
		{
			// The start is past the minute tier's horizon, so it widens to
			// the hour; the end stays where the current window starts.
			name: "last 24h within 7 days", from: now.Add(-day), until: now, retention: 7 * day,
			wantFrom: at("2026-12-19T15:00:00Z"), wantTo: at("2026-12-20T15:30:00Z"), ok: true,
		},
		{
			name: "last hour reads minutes", from: now.Add(-time.Hour), until: now, retention: 7 * day,
			wantFrom: at("2026-12-21T13:30:00Z"), wantTo: at("2026-12-21T14:30:00Z"), ok: true,
		},
		{name: "7 days on a 7 day plan has no previous", from: now.Add(-7 * day), until: now, retention: 7 * day},
		{name: "4 days on a 7 day plan has no previous", from: now.Add(-4 * day), until: now, retention: 7 * day},
		{
			name: "3 days on a 7 day plan", from: now.Add(-3 * day).Truncate(time.Hour), until: now, retention: 7 * day,
			wantFrom: at("2026-12-15T14:00:00Z"), wantTo: at("2026-12-18T15:00:00Z"), ok: true,
		},
		{name: "empty window", from: now, until: now, retention: 7 * day},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			from, until, ok := analyticsrollup.PreviousWindow(tc.from, tc.until, now, tc.retention)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			if !from.Equal(tc.wantFrom) || !until.Equal(tc.wantTo) {
				t.Fatalf("previous = [%s, %s), want [%s, %s)", from, until, tc.wantFrom, tc.wantTo)
			}
			if until.After(tc.from.Add(time.Hour)) {
				t.Fatalf("previous until %s runs into the current window from %s", until, tc.from)
			}
		})
	}
}

func TestPreviousGroupsLookup(t *testing.T) {
	g := func(dim, method string, requests int64) analyticsrollup.Group {
		return analyticsrollup.Group{Dimension: dim, Method: method, Requests: requests, LatencyHist: make([]int64, 3)}
	}
	whole := analyticsrollup.IndexPreviousGroups([]analyticsrollup.Group{g("GET /a", "GET", 5), g("GET /a", "GET", 2), g("POST /a", "POST", 1)})
	if got, known := whole.Lookup(analyticsrollup.GroupKey{Dimension: "GET /a", Method: "GET"}); !known || got.Requests != 7 {
		t.Fatalf("GET /a = %+v known=%v, want 7 known (hourly buckets merged)", got, known)
	}
	if got, known := whole.Lookup(analyticsrollup.GroupKey{Dimension: "GET /new", Method: "GET"}); !known || got.Requests != 0 {
		t.Fatalf("new route in an unfolded window = %+v known=%v, want 0 known", got, known)
	}
	folded := analyticsrollup.IndexPreviousGroups([]analyticsrollup.Group{g("GET /a", "GET", 5), g(analyticsrollup.OtherDimension, "", 9)})
	if _, known := folded.Lookup(analyticsrollup.GroupKey{Dimension: "GET /new", Method: "GET"}); known {
		t.Fatal("a group missing from a folded window must be unknown")
	}
	if got, known := folded.Lookup(analyticsrollup.GroupKey{Dimension: "GET /a", Method: "GET"}); !known || got.Requests != 5 {
		t.Fatalf("GET /a in a folded window = %+v known=%v", got, known)
	}
}
