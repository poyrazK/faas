// adr: 20261107122928 — amendment 10: the weekly saving an app would make by
// sleeping when idle or running at the suggested smaller ram_mb, for alert
// rules and the weekly digest.
package apphealth

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// mbSecondsPerGBHour converts billed MB-seconds to GB-hours.
const mbSecondsPerGBHour = 1024 * 3600

// SavingsInput is what EstimateSavings reads: the app's size and mode, its
// resource evidence, and whether memory pressure is known (MemoryKnown) and
// recent (PressureRecent).
type SavingsInput struct {
	RAMMB          int
	ExecutionMode  string
	Peak           MemoryPeakEvidence
	Awake          AwakeEvidence
	MemoryKnown    bool
	PressureRecent bool
}

// Savings is what an app would bill less per week. SleepKnown and RAMKnown
// are false when the evidence cannot tell (no awake share, a worker, unread
// memory pressure); a known zero means nothing to save.
type Savings struct {
	SleepKnown bool
	// SleepMBSeconds is billed RAM per week spent awake while idle for a
	// fixable reason; SleepReason the largest of those reasons.
	SleepMBSeconds int64
	SleepReason    string
	RAMKnown       bool
	// RAMMBSeconds is billed RAM per week above the suggested size, when
	// the app has a suggestion (Downsize).
	RAMMBSeconds int64
	Downsize     *api.MemoryDownsizing
}

// SleepGBHours is the weekly sleep saving in GB-hours.
func (s Savings) SleepGBHours() float64 { return float64(s.SleepMBSeconds) / mbSecondsPerGBHour }

// RAMGBHours is the weekly RAM saving in GB-hours.
func (s Savings) RAMGBHours() float64 { return float64(s.RAMMBSeconds) / mbSecondsPerGBHour }

// fixableAwakeReasons keep an idle app awake for a reason its owner can
// change. requests is the app's work, pausable the ladder's own grace.
var fixableAwakeReasons = []string{api.AwakeReasonCPU, api.AwakeReasonNet, api.AwakeReasonNotPaused}

// SleepFix says what keeps an idle app awake for a fixable reason and what
// would let it sleep; "" for any other reason.
func SleepFix(reason string) string {
	switch reason {
	case api.AwakeReasonCPU:
		return "It uses CPU on its own while idle (timers, background threads, polling), so it cannot pause. Move periodic work to a cron job."
	case api.AwakeReasonNet:
		return "It sends or receives traffic on its own while idle (keep-alive connections, polling, streams), so it cannot pause. Close idle connections or move polling to a cron job."
	case api.AwakeReasonNotPaused:
		return "Its pause setting keeps it running between requests. Set pause: " + api.PauseBetweenRequests + " if it does no work outside requests."
	}
	return ""
}

// EstimateSavings scales the last api.AwakeShareWindowHours to a week. A
// worker does its work awake, so it has no sleep saving to offer; an app
// short of memory needs more RAM, not less.
func EstimateSavings(in SavingsInput) Savings {
	var out Savings
	if !in.Awake.Known || in.RAMMB <= 0 {
		return out
	}
	if in.ExecutionMode != api.ExecutionModeWorker {
		out.SleepKnown = true
		best := 0
		for _, r := range fixableAwakeReasons {
			n := in.Awake.Reasons[r]
			out.SleepMBSeconds += int64(n)
			if n > best {
				best, out.SleepReason = n, r
			}
		}
		out.SleepMBSeconds *= int64(in.RAMMB+api.PerVMOverheadMB) * api.IdleSavingWeekDays
	}
	if !in.MemoryKnown || in.PressureRecent || !in.Peak.Known {
		return out
	}
	out.RAMKnown = true
	if d, ok := in.Peak.downsize(in.RAMMB); ok {
		out.Downsize = &d
		out.RAMMBSeconds = int64(in.Awake.InstanceSeconds) * int64(d.CurrentMB-d.SuggestedMB) * api.IdleSavingWeekDays
	}
	return out
}

// ReadSavings reads app's resource minutes and memory pressure and estimates
// its weekly savings. A store without either leaves that saving unknown.
func ReadSavings(ctx context.Context, store any, app state.App, now time.Time) Savings {
	peak, awake := ReadResourceEvidence(ctx, store, app.ID, now)
	in := SavingsInput{RAMMB: app.RAMMB, ExecutionMode: app.Manifest.ExecutionMode, Peak: peak, Awake: awake}
	if ps, ok := store.(state.AppMemoryPressureStore); ok {
		if p, recorded, err := ps.AppMemoryPressure(ctx, app.ID); err == nil {
			in.MemoryKnown = true
			in.PressureRecent = recorded && now.Sub(p.LastAt) <= api.AppHealthMemoryPressureWindow
		}
	}
	return EstimateSavings(in)
}
