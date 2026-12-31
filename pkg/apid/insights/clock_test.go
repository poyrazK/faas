package insights_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
)

func TestCorrectEventTimes(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	ago := 10 * time.Second // the event happened this long before the batch left
	for _, tc := range []struct {
		name   string
		sentAt time.Time
		at     time.Time
		want   time.Time
	}{
		{"fast clock", now.Add(2 * time.Hour), now.Add(2*time.Hour - ago), now.Add(-ago)},
		{"slow clock", now.Add(-72 * time.Hour), now.Add(-72*time.Hour - ago), now.Add(-ago)},
		{"slow request", now.Add(-30 * time.Second), now.Add(-30*time.Second - ago), now.Add(-30*time.Second - ago)},
		{"no sent_at", time.Time{}, now.Add(2 * time.Hour), now.Add(2 * time.Hour)},
		{"no event time", now.Add(2 * time.Hour), time.Time{}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := []api.IngestEvent{{FlagEvent: api.FlagEvent{Name: "x", At: tc.at}}}
			insights.CorrectEventTimes(events, tc.sentAt, now)
			if !events[0].At.Equal(tc.want) {
				t.Fatalf("at = %s, want %s", events[0].At, tc.want)
			}
		})
	}
}
