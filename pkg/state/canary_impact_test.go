package state

import (
	"testing"
	"time"
)

func TestCanaryImpactWindowUsesOnlySettledWholeStepMinutes(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 15, 20, 0, time.UTC)
	step := now.Add(-5*time.Minute - 10*time.Second)
	from, until := canaryImpactWindow(step, now)
	if !from.Equal(time.Date(2026, 11, 27, 10, 11, 0, 0, time.UTC)) ||
		!until.Equal(time.Date(2026, 11, 27, 10, 14, 0, 0, time.UTC)) {
		t.Fatalf("unexpected settled window [%s, %s)", from, until)
	}
	from, until = canaryImpactWindow(now.Add(-time.Hour), now)
	if until.Sub(from) != 30*time.Minute {
		t.Fatalf("old step exceeded 30-minute comparison: [%s, %s)", from, until)
	}
	from, until = canaryImpactWindow(now.Add(-time.Minute), now)
	if from.Before(until) {
		t.Fatalf("new step should still be settling: [%s, %s)", from, until)
	}
}
