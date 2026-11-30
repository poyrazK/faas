package apidserver

import (
	"net/url"
	"testing"
	"time"
)

func TestDebugTelemetryExactWindow(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	retention := 72 * time.Hour
	for _, tc := range []struct {
		name       string
		query      string
		wantStart  time.Time
		wantEnd    time.Time
		wasClamped bool
		wantError  bool
	}{
		{"rolling", "since=1h", time.Time{}, time.Time{}, false, false},
		{"fixed", "from=2026-11-26T11:25:49Z&until=2026-11-26T11:30:51Z",
			now.Add(-34*time.Minute - 11*time.Second), now.Add(-29*time.Minute - 9*time.Second), false, false},
		{"clamped", "from=2026-11-23T10:00:00Z&until=2026-11-23T13:00:00Z",
			now.Add(-retention), now.Add(-retention + time.Hour), true, false},
		{"expired", "from=2026-11-22T10:00:00Z&until=2026-11-22T13:00:00Z", time.Time{}, time.Time{}, false, true},
		{"future", "from=2026-11-26T11:00:00Z&until=2026-11-26T12:00:01Z", time.Time{}, time.Time{}, false, true},
		{"mixed", "since=1h&from=2026-11-26T11:00:00Z&until=2026-11-26T11:30:00Z", time.Time{}, time.Time{}, false, true},
		{"missing end", "from=2026-11-26T11:00:00Z", time.Time{}, time.Time{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			from, until, clamped, err := debugTelemetryExactWindow(query, now, retention)
			if (err != nil) != tc.wantError ||
				!from.Equal(tc.wantStart) || !until.Equal(tc.wantEnd) || clamped != tc.wasClamped {
				t.Fatalf("bounds = [%v, %v), clamped=%v, error=%v", from, until, clamped, err)
			}
		})
	}
}
