package diagnosticspb

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

func TestTargetSessionSampleRoundTrip(t *testing.T) {
	now := time.Now().UTC().Round(0)
	start := now.Add(-time.Minute)
	sample := &dbguest.SessionSample{SampledAt: now, SelectedPID: 789, Sessions: []dbguest.SessionRow{{
		PID: 789, State: "idle", BackendStart: &start,
	}}}
	wire := EncodeSessions(sample)
	got := DecodeSessions(wire)
	if !got.MatchesPID(789) || got.Sessions[0].BackendStart == nil || !got.Sessions[0].BackendStart.Equal(start) {
		t.Fatalf("targeted session identity was lost: %+v", got)
	}
	wire.SelectedPid = 0
	if DecodeSessions(wire).MatchesPID(789) {
		t.Fatal("a legacy session sample looked like targeted evidence")
	}
}
