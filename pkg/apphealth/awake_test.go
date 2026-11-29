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

// awakeRows is one instance-minute per minute for the newest n minutes,
// newest first, each with reason, plus one minute from before the window.
func awakeRows(now time.Time, n int, reason string) []routeresources.InstanceMinute {
	rows := make([]routeresources.InstanceMinute, 0, n+1)
	for i := 1; i <= n; i++ {
		rows = append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-time.Duration(i) * time.Minute), AwakeReason: reason})
	}
	return append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-30 * time.Hour)})
}

func TestAwakeFrom(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	got := awakeFrom(awakeRows(now, 720, api.AwakeReasonCPU), now)
	if !got.Known || got.AwakeMinutes != 720 || got.Percent() != 50 || got.Reasons[api.AwakeReasonCPU] != 720 {
		t.Fatalf("half a day awake = %+v", got)
	}
	// Two instances in one minute count that minute once; an untagged
	// minute counts as awake but adds no reason.
	rows := []routeresources.InstanceMinute{
		{InstanceID: "i1", Minute: now.Add(-time.Minute), AwakeReason: api.AwakeReasonNet},
		{InstanceID: "i2", Minute: now.Add(-time.Minute), AwakeReason: api.AwakeReasonNet},
		{InstanceID: "i1", Minute: now.Add(-2 * time.Minute)},
		{InstanceID: "i1", Minute: now.Add(-25 * time.Hour)},
	}
	if got := awakeFrom(rows, now); !got.Known || got.AwakeMinutes != 2 || got.Reasons[api.AwakeReasonNet] != 2 || len(got.Reasons) != 1 {
		t.Fatalf("shared minute = %+v", got)
	}
	// Minutes that do not reach back past the window are not evidence.
	if got := awakeFrom(awakeRows(now, 10, "")[:10], now); got.Known {
		t.Fatalf("young evidence = %+v, want unknown", got)
	}
}

func TestReadResourceEvidenceAwake(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	store := &fakeResourceMinutes{rows: awakeRows(now, 1400, api.AwakeReasonRequests)}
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
		"cpu":           {awakeRows(now, 1400, api.AwakeReasonCPU), "using CPU on its own"},
		"net":           {awakeRows(now, 1400, api.AwakeReasonNet), "traffic on its own"},
		"requests":      {awakeRows(now, 1400, api.AwakeReasonRequests), "serving requests"},
		"not paused":    {awakeRows(now, 1400, api.AwakeReasonNotPaused), "pause: between_requests"},
		"pausable":      {awakeRows(now, 1400, api.AwakeReasonPausable), ""},
		"untagged":      {awakeRows(now, 1400, ""), ""},
		"mostly asleep": {awakeRows(now, 600, api.AwakeReasonCPU), ""},
	} {
		c := find(Evaluate(evidence(tc.rows)))
		switch {
		case tc.want == "" && c != nil:
			t.Errorf("%s: sleep check = %+v, want none", name, c)
		case tc.want != "" && (c == nil || c.Status != Pass || c.Reason != "never_sleeps" || !strings.Contains(c.Detail, tc.want)):
			t.Errorf("%s: sleep check = %+v, want one naming %q", name, c, tc.want)
		}
	}
	off := evidence(awakeRows(now, 1400, api.AwakeReasonCPU))
	off.AssessMemory = false
	if c := find(Evaluate(off)); c != nil {
		t.Fatalf("check off: sleep = %+v, want none", c)
	}
}

func TestDebugAwake(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	got := DebugAwake(awakeFrom(awakeRows(now, 1400, api.AwakeReasonNet), now))
	if got == nil || got.Percent != 97 || got.WindowHours != 24 || got.Reason != api.AwakeReasonNet ||
		got.Reasons[api.AwakeReasonNet] != 1400 || got.Advice == "" {
		t.Fatalf("debug awake = %+v", got)
	}
	low := DebugAwake(awakeFrom(awakeRows(now, 60, api.AwakeReasonNet), now))
	if low == nil || low.Percent != 4 || low.Reason != "" || low.Advice != "" {
		t.Fatalf("mostly asleep = %+v", low)
	}
	if got := DebugAwake(AwakeEvidence{}); got != nil {
		t.Fatalf("unknown = %+v, want nil", got)
	}
}
