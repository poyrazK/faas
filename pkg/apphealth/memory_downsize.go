// adr: 20261107122928 — amendment 8: app health and debug status suggest a
// smaller ram_mb when the app's measured memory peak leaves most of it unused.
package apphealth

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
)

// MemoryPeakEvidence is an app's highest guest memory over the down-sizing
// window, at its current size. Known is false when the read failed or the
// store keeps no resource minutes.
type MemoryPeakEvidence struct {
	Known bool
	// PeakMB is the highest app memory measured; GuestLimitMB the guest's
	// app memory limit at that size; CoveredHours how long ago the oldest
	// minute at that size was measured.
	PeakMB, GuestLimitMB, CoveredHours int
}

// ResourceMinuteReader reads an app's per-minute guest resource samples
// (state.PgStore, ADR-20261121170000).
type ResourceMinuteReader interface {
	InstanceResourceMinutes(ctx context.Context, appID uuid.UUID, from, to time.Time, limit int) ([]routeresources.InstanceMinute, bool, error)
}

// ReadMemoryPeak reads appID's memory peak over the last
// api.MemoryDownsizeWindowHours. Only minutes at the newest minute's guest
// limit count, so a resize inside the window starts the evidence over.
func ReadMemoryPeak(ctx context.Context, store any, appID string, now time.Time) MemoryPeakEvidence {
	peak, _ := ReadResourceEvidence(ctx, store, appID, now)
	return peak
}

// ReadResourceEvidence reads appID's resource minutes over the last
// api.MemoryDownsizeWindowHours once and folds them into its memory peak and
// how much of the last api.AwakeShareWindowHours it was awake.
func ReadResourceEvidence(ctx context.Context, store any, appID string, now time.Time) (MemoryPeakEvidence, AwakeEvidence) {
	reader, ok := store.(ResourceMinuteReader)
	if !ok {
		return MemoryPeakEvidence{}, AwakeEvidence{}
	}
	id, err := uuid.Parse(appID)
	if err != nil {
		return MemoryPeakEvidence{}, AwakeEvidence{}
	}
	from := now.Add(-api.MemoryDownsizeWindowHours * time.Hour)
	rows, _, err := reader.InstanceResourceMinutes(ctx, id, from, now, api.MemoryDownsizeMaxRows)
	if err != nil {
		return MemoryPeakEvidence{}, AwakeEvidence{}
	}
	return memoryPeakFrom(rows, now), awakeFrom(rows, now)
}

// memoryPeakFrom folds resource minutes, newest first, into the evidence.
func memoryPeakFrom(rows []routeresources.InstanceMinute, now time.Time) MemoryPeakEvidence {
	out := MemoryPeakEvidence{Known: true}
	if len(rows) == 0 {
		return out
	}
	newest := rows[0]
	for _, r := range rows {
		if r.Minute.After(newest.Minute) {
			newest = r
		}
	}
	out.GuestLimitMB = newest.MemLimitMB
	oldest := newest.Minute
	for _, r := range rows {
		if r.MemLimitMB != out.GuestLimitMB {
			continue
		}
		out.PeakMB = max(out.PeakMB, r.MemPeakMB)
		if r.Minute.Before(oldest) {
			oldest = r.Minute
		}
	}
	out.CoveredHours = int(now.Sub(oldest).Hours())
	return out
}

// downsize is the suggestion the evidence supports for app RAM appRAMMB.
func (m MemoryPeakEvidence) downsize(appRAMMB int) (api.MemoryDownsizing, bool) {
	if !m.Known {
		return api.MemoryDownsizing{}, false
	}
	return api.RightSizeMemoryDown(appRAMMB, m.PeakMB, m.GuestLimitMB, m.CoveredHours)
}

// assessMemorySize adds a passing memory_size check that names a smaller
// ram_mb, when the app is known not to be short of memory and its peak
// supports one. Without the pressure rollup it says nothing, like debug
// status.
func assessMemorySize(out *api.AppHealthResponse, e Evidence) {
	if !e.AssessMemory || !e.Memory.Known || memoryUnderPressure(e) {
		return
	}
	d, ok := e.MemoryPeak.downsize(e.App.RAMMB)
	if !ok {
		return
	}
	add(out, "memory_size", Pass, d.Advice(), "configuration", "")
	out.Checks[len(out.Checks)-1].Reason = "memory_oversized"
}

// memoryUnderPressure reports whether the memory check warns: then the app
// needs more RAM, not less.
func memoryUnderPressure(e Evidence) bool {
	m, p := e.Memory, e.Memory.Pressure
	return m.Known && m.Recorded && e.Now.Sub(p.LastAt) <= api.AppHealthMemoryPressureWindow
}

// DebugMemorySize is the down-sizing suggestion `gregale debug status` shows:
// nil when the app was short of memory within the pressure window
// (pressureRecent) or its peak supports no smaller size.
func DebugMemorySize(peak MemoryPeakEvidence, pressureRecent bool, appRAMMB int) *api.DebugStatusMemorySize {
	if pressureRecent {
		return nil
	}
	d, ok := peak.downsize(appRAMMB)
	if !ok {
		return nil
	}
	return &api.DebugStatusMemorySize{
		CurrentMB: d.CurrentMB, SuggestedMB: d.SuggestedMB, PeakMB: d.PeakMB,
		WindowHours: d.WindowHours, SavingPercent: d.SavingPercent(), Advice: d.Advice(),
	}
}
