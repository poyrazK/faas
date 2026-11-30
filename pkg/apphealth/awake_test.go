// adr: 20261107122928 — amendment 9: app health and debug status report the
// share of the last day an app was awake, and what kept one awake that rarely
// slept.
package apphealth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
	"github.com/onebox-faas/faas/pkg/state"
)

// awakeRows is one instance-minute with samples (awake seconds) for each of
// the newest n minutes, newest first, each with reason, plus one minute from
// before the window.
func awakeRows(now time.Time, n, samples int, reason string) []routeresources.InstanceMinute {
	rows := make([]routeresources.InstanceMinute, 0, n+1)
	for i := 1; i <= n; i++ {
		rows = append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-time.Duration(i) * time.Minute),
			Samples: samples, AwakeReason: reason})
	}
	return append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-30 * time.Hour), Samples: 60})
}

func TestAwakeFrom(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	got := awakeFrom(awakeRows(now, 720, 60, api.AwakeReasonCPU), now)
	if !got.Known || got.AwakeSeconds != 720*60 || got.Percent() != 50 || got.Reasons[api.AwakeReasonCPU] != 720*60 {
		t.Fatalf("half a day awake = %+v", got)
	}
	// Quiet-paused between pings every 30 s: a row every minute, but about
	// 3 awake seconds in each.
	if got := awakeFrom(awakeRows(now, 1440, 3, api.AwakeReasonRequests), now); !got.Known || got.Percent() != 5 {
		t.Fatalf("pinged but paused = %+v (%d%%), want 5%%", got, got.Percent())
	}
	// Two instances in one minute count it once, by the busier; an untagged
	// minute counts as awake but adds no reason.
	rows := []routeresources.InstanceMinute{
		{InstanceID: "i1", Minute: now.Add(-time.Minute), Samples: 60, AwakeReason: api.AwakeReasonNet},
		{InstanceID: "i2", Minute: now.Add(-time.Minute), Samples: 20, AwakeReason: api.AwakeReasonNet},
		{InstanceID: "i1", Minute: now.Add(-2 * time.Minute), Samples: 30},
		{InstanceID: "i1", Minute: now.Add(-25 * time.Hour), Samples: 60},
	}
	if got := awakeFrom(rows, now); !got.Known || got.AwakeSeconds != 90 || got.InstanceSeconds != 110 || got.Reasons[api.AwakeReasonNet] != 80 || len(got.Reasons) != 1 {
		t.Fatalf("shared minute = %+v", got)
	}
	// Minutes that stopped before the window are not a day asleep: recording
	// may have stopped.
	stale := []routeresources.InstanceMinute{{InstanceID: "i1", Minute: now.Add(-72 * time.Hour), Samples: 60}}
	if got := awakeFrom(stale, now); got.Known {
		t.Fatalf("no minute in the window = %+v, want unknown", got)
	}
	// Minutes that do not reach back past the window are not evidence.
	if got := awakeFrom(awakeRows(now, 10, 60, "")[:10], now); got.Known {
		t.Fatalf("young evidence = %+v, want unknown", got)
	}
}

func TestReadResourceEvidenceAwake(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	store := &fakeResourceMinutes{rows: awakeRows(now, 1400, 60, api.AwakeReasonRequests)}
	_, awake := ReadResourceEvidence(context.Background(), store, uuid.NewString(), now)
	if !awake.Known || awake.Percent() != 97 {
		t.Fatalf("awake = %+v", awake)
	}
}

func TestAwakeHealth(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	evidence := func(rows []routeresources.InstanceMinute) Evidence {
		return Evidence{App: state.App{ID: "app-1", RAMMB: 512}, AssessMemory: true, Now: now,
			Memory: MemoryEvidence{Known: true}, Awake: awakeFrom(rows, now)}
	}
	find := func(out api.AppHealthResponse) *api.AppHealthCheck {
		for i := range out.Checks {
			if out.Checks[i].Code == "sleep" {
				return &out.Checks[i]
			}
		}
		return nil
	}
	for name, tc := range map[string]struct {
		rows []routeresources.InstanceMinute
		want string // a phrase in the detail; "" for no check
	}{
		"cpu":            {awakeRows(now, 1400, 60, api.AwakeReasonCPU), "using CPU on its own"},
		"net":            {awakeRows(now, 1400, 60, api.AwakeReasonNet), "traffic on its own"},
		"requests":       {awakeRows(now, 1400, 60, api.AwakeReasonRequests), "serving requests"},
		"not paused":     {awakeRows(now, 1400, 60, api.AwakeReasonNotPaused), "pause: between_requests"},
		"pausable":       {awakeRows(now, 1400, 60, api.AwakeReasonPausable), ""},
		"untagged":       {awakeRows(now, 1400, 60, ""), ""},
		"mostly asleep":  {awakeRows(now, 600, 60, api.AwakeReasonCPU), ""},
		"pinged, paused": {awakeRows(now, 1440, 3, api.AwakeReasonRequests), ""},
	} {
		c := find(Evaluate(evidence(tc.rows)))
		switch {
		case tc.want == "" && c != nil:
			t.Errorf("%s: sleep check = %+v, want none", name, c)
		case tc.want != "" && (c == nil || c.Status != Pass || c.Reason != "never_sleeps" || !strings.Contains(c.Detail, tc.want)):
			t.Errorf("%s: sleep check = %+v, want one naming %q", name, c, tc.want)
		}
	}
	off := evidence(awakeRows(now, 1400, 60, api.AwakeReasonCPU))
	off.AssessMemory = false
	if c := find(Evaluate(off)); c != nil {
		t.Fatalf("check off: sleep = %+v, want none", c)
	}
	// A worker does its work outside requests: pausing it is not advice.
	worker := evidence(awakeRows(now, 1400, 60, api.AwakeReasonNotPaused))
	worker.App.Manifest.ExecutionMode = api.ExecutionModeWorker
	worker.AssessWorkers = true
	if c := find(Evaluate(worker)); c != nil {
		t.Fatalf("worker: sleep = %+v, want none", c)
	}
}

func TestDebugAwake(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	got := DebugAwake(awakeFrom(awakeRows(now, 1400, 60, api.AwakeReasonNet), now), "")
	if got == nil || got.Percent != 97 || got.WindowHours != 24 || got.Reason != api.AwakeReasonNet ||
		got.Reasons[api.AwakeReasonNet] != 1400*60 || got.Advice == "" {
		t.Fatalf("debug awake = %+v", got)
	}
	low := DebugAwake(awakeFrom(awakeRows(now, 60, 60, api.AwakeReasonNet), now), "")
	if low == nil || low.Percent != 4 || low.Reason != "" || low.Advice != "" {
		t.Fatalf("mostly asleep = %+v", low)
	}
	worker := DebugAwake(awakeFrom(awakeRows(now, 1400, 60, api.AwakeReasonNotPaused), now), api.ExecutionModeWorker)
	if worker == nil || worker.Percent != 97 || worker.Reason != "" || worker.Advice != "" {
		t.Fatalf("worker = %+v, want the share without advice", worker)
	}
	if got := DebugAwake(AwakeEvidence{}, ""); got != nil {
		t.Fatalf("unknown = %+v, want nil", got)
	}
}
