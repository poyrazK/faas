package insights

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// CorrectEventTimes moves the events' times by how far the sender's clock,
// sentAt, is from now, when it is off by more than AnalyticsClockTolerance.
// The time limits on events apply after it, so a visitor whose device runs
// fast or slow keeps their events, in order. Without a sentAt, or a time on
// the event, there is nothing to correct.
func CorrectEventTimes(events []api.IngestEvent, sentAt, now time.Time) {
	if sentAt.IsZero() {
		return
	}
	off := now.Sub(sentAt)
	if off.Abs() <= api.AnalyticsClockTolerance {
		return
	}
	for i := range events {
		if !events[i].At.IsZero() {
			events[i].At = events[i].At.Add(off)
		}
	}
}
