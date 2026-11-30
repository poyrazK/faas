// adr: 20261107122928 — amendment 8: app health and debug status suggest a
// smaller ram_mb from the app's measured memory peak, only at its current
// size, only with a day of evidence, and never while it is short of memory.
package apphealth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeResourceMinutes struct {
	rows []routeresources.InstanceMinute
	err  error
	from time.Time
}

func (f *fakeResourceMinutes) InstanceResourceMinutes(_ context.Context, _ uuid.UUID, from, _ time.Time, _ int) ([]routeresources.InstanceMinute, bool, error) {
	f.from = from
	return f.rows, false, f.err
}

func TestReadMemoryPeak(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	minute := func(ago time.Duration, peak, limit int) routeresources.InstanceMinute {
		return routeresources.InstanceMinute{Minute: now.Add(-ago), MemPeakMB: peak, MemLimitMB: limit}
	}
	appID := uuid.NewString()
	// Newest first, as the store returns them. The 900 MB minute ran at an
	// older size (limit 2008) and does not count.
	store := &fakeResourceMinutes{rows: []routeresources.InstanceMinute{
		minute(time.Minute, 12, 984),
		minute(2*time.Hour, 16, 984),
		minute(30*time.Hour, 9, 984),
		minute(40*time.Hour, 900, 2008),
	}}
	got := ReadMemoryPeak(context.Background(), store, appID, now)
	if !got.Known || got.PeakMB != 16 || got.GuestLimitMB != 984 || got.CoveredHours != 30 {
		t.Fatalf("peak = %+v, want known, 16 MB at limit 984 over 30 h", got)
	}
	if want := now.Add(-api.MemoryDownsizeWindowHours * time.Hour); !store.from.Equal(want) {
		t.Fatalf("read from %v, want %v", store.from, want)
	}

	if got := ReadMemoryPeak(context.Background(), &fakeResourceMinutes{err: errors.New("down")}, appID, now); got.Known {
		t.Fatalf("failed read = %+v, want unknown", got)
	}
	if got := ReadMemoryPeak(context.Background(), struct{}{}, appID, now); got.Known {
		t.Fatalf("store without resource minutes = %+v, want unknown", got)
	}
	if got := ReadMemoryPeak(context.Background(), store, "not-a-uuid", now); got.Known {
		t.Fatalf("bad app id = %+v, want unknown", got)
	}
	if got := ReadMemoryPeak(context.Background(), &fakeResourceMinutes{}, appID, now); !got.Known || got.PeakMB != 0 {
		t.Fatalf("no minutes = %+v, want known with no peak", got)
	}
}

func TestMemorySizeHealth(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	oversized := MemoryPeakEvidence{Known: true, PeakMB: 16, GuestLimitMB: 984, CoveredHours: 168}
	base := func() Evidence {
		return Evidence{App: state.App{ID: "app-1", RAMMB: 1024}, AssessMemory: true, Now: now,
			Memory: MemoryEvidence{Known: true}, MemoryPeak: oversized}
	}
	find := func(out api.AppHealthResponse) *api.AppHealthCheck {
		for i := range out.Checks {
			if out.Checks[i].Code == "memory_size" {
				return &out.Checks[i]
			}
		}
		return nil
	}

	out := Evaluate(base())
	c := find(out)
	if c == nil || c.Status != Pass || c.Reason != "memory_oversized" || c.Action != "configuration" ||
		!strings.Contains(c.Detail, "ram_mb 128 MB") {
		t.Fatalf("memory_size = %+v, want a passing suggestion of 128 MB", c)
	}

	off := base()
	off.AssessMemory = false
	if c := find(Evaluate(off)); c != nil {
		t.Fatalf("check off: memory_size = %+v, want none", c)
	}
	short := base()
	short.Memory = MemoryEvidence{Known: true, Recorded: true, Pressure: state.AppMemoryPressure{
		WindowStartedAt: now.Add(-5 * time.Hour), LastAt: now.Add(-time.Hour), Episodes: 1, TotalMB: 984, LowestAvailableMB: 50}}
	if c := find(Evaluate(short)); c != nil {
		t.Fatalf("under memory pressure: memory_size = %+v, want none", c)
	}
	unread := base()
	unread.Memory = MemoryEvidence{}
	if c := find(Evaluate(unread)); c != nil {
		t.Fatalf("pressure rollup unread: memory_size = %+v, want none", c)
	}
	young := base()
	young.MemoryPeak.CoveredHours = 5
	if c := find(Evaluate(young)); c != nil {
		t.Fatalf("5 h of evidence: memory_size = %+v, want none", c)
	}
}

func TestDebugMemorySize(t *testing.T) {
	peak := MemoryPeakEvidence{Known: true, PeakMB: 16, GuestLimitMB: 984, CoveredHours: 168}
	got := DebugMemorySize(peak, false, 1024)
	if got == nil || got.SuggestedMB != 128 || got.PeakMB != 16 || got.WindowHours != 168 || got.SavingPercent != 87 || got.Advice == "" {
		t.Fatalf("debug memory size = %+v", got)
	}
	if got := DebugMemorySize(peak, true, 1024); got != nil {
		t.Fatalf("recent pressure: %+v, want nil", got)
	}
	if got := DebugMemorySize(MemoryPeakEvidence{}, false, 1024); got != nil {
		t.Fatalf("unknown peak: %+v, want nil", got)
	}
}
