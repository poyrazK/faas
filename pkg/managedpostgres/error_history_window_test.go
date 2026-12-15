package managedpostgres

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/dbqueryerrors"
)

func TestRetainedPostgresErrorHistoryWindow(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	floor := now.Add(-dbqueryerrors.Retention)
	for _, tc := range []struct {
		name, status               string
		from, until, start, finish time.Time
	}{
		{"retained", "retained", now.Add(-time.Hour), now, now.Add(-time.Hour), now},
		{"retention clipped", "partial", floor.Add(-time.Hour), floor.Add(time.Hour), floor, floor.Add(time.Hour)},
		{"still open", "partial", now.Add(-time.Hour), now.Add(time.Hour), now.Add(-time.Hour), now},
		{"expired", "expired", floor.Add(-2 * time.Hour), floor, floor, floor},
		{"pending", "pending", now.Add(time.Hour), now.Add(2 * time.Hour), now.Add(time.Hour), now.Add(time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			window := retainedErrorHistoryWindow("database", tc.from, tc.until, now)
			if window.RetentionStatus != tc.status || !window.Since.Equal(tc.start) || window.Until == nil || !window.Until.Equal(tc.finish) {
				t.Fatalf("unexpected retained range %+v", window)
			}
		})
	}
}
