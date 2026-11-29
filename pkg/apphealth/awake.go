// adr: 20261107122928 — amendment 9: app health and debug status report how
// much of the last day an app was awake and, for one that rarely sleeps, what
// kept it awake.
package apphealth

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
)

// AwakeEvidence is how much of the last api.AwakeShareWindowHours an app had
// an instance awake. Known is false when the read failed, the store keeps no
// resource minutes, or the minutes do not reach back past the window (a new
// app, the flag turned on lately, or more rows than one read returns).
type AwakeEvidence struct {
	Known bool
	// AwakeMinutes counts the window's minutes with at least one instance
	// awake; Reasons counts instance-minutes by awake reason
	// (api.AwakeReason*), leaving out unmeasured ones.
	AwakeMinutes int
	Reasons      map[string]int
}

const awakeWindowMinutes = api.AwakeShareWindowHours * 60

// awakeFrom folds resource minutes, newest first, into the evidence. A guest
// reports no resource slots while paused, frozen or parked, so a minute
// with a row is a minute it was awake.
func awakeFrom(rows []routeresources.InstanceMinute, now time.Time) AwakeEvidence {
	from := now.Add(-api.AwakeShareWindowHours * time.Hour)
	oldest := now
	minutes := map[int64]bool{}
	reasons := map[string]int{}
	for _, r := range rows {
		if r.Minute.Before(oldest) {
			oldest = r.Minute
		}
		if r.Minute.Before(from) || !r.Minute.Before(now) {
			continue
		}
		minutes[r.Minute.Unix()] = true
		if r.AwakeReason != "" {
			reasons[r.AwakeReason]++
		}
	}
	// Without a minute from before the window, its start is not covered: the
	// app or its measurement may be younger, or the read stopped at its row
	// cap (rows come newest first, so a cut past the window loses nothing).
	if !oldest.Before(from) {
		return AwakeEvidence{}
	}
	return AwakeEvidence{Known: true, AwakeMinutes: min(len(minutes), awakeWindowMinutes), Reasons: reasons}
}

// Percent is the awake share of the window.
func (a AwakeEvidence) Percent() int {
	return a.AwakeMinutes * 100 / awakeWindowMinutes
}

// mainReason is the reason other than pausable with the most instance-minutes;
// ties go to the first in a fixed order. "" when none was measured.
func (a AwakeEvidence) mainReason() string {
	best, n := "", 0
	for _, r := range []string{api.AwakeReasonCPU, api.AwakeReasonNet, api.AwakeReasonNotPaused, api.AwakeReasonRequests} {
		if a.Reasons[r] > n {
			best, n = r, a.Reasons[r]
		}
	}
	// An app mostly idle and pausable is sleeping as it should.
	if n <= a.Reasons[api.AwakeReasonPausable] {
		return ""
	}
	return best
}

// neverSleeps is the reason an app awake at least
// api.AwakeShareNeverSleepsPercent of the window stayed awake, or "".
func (a AwakeEvidence) neverSleeps() string {
	if !a.Known || a.Percent() < api.AwakeShareNeverSleepsPercent {
		return ""
	}
	return a.mainReason()
}

// awakeAdvice says what kept the app awake and what would let it sleep.
func awakeAdvice(percent int, reason string) string {
	head := fmt.Sprintf("Awake %d%% of the last %d h", percent, api.AwakeShareWindowHours)
	switch reason {
	case api.AwakeReasonRequests:
		return head + ", mostly serving requests: steady traffic keeps it awake (an uptime monitor or health checker counts too). It sleeps when requests stop."
	case api.AwakeReasonCPU:
		return head + ", mostly idle but using CPU on its own (timers, background threads, polling), so the idle ladder cannot pause it. Move periodic work to a cron job to let it sleep."
	case api.AwakeReasonNet:
		return head + ", mostly idle but sending or receiving traffic on its own (keep-alive connections, polling, streams), so the idle ladder cannot pause it. Close idle connections or move polling to a cron job to let it sleep."
	case api.AwakeReasonNotPaused:
		return fmt.Sprintf("%s, mostly idle between requests: its pause setting keeps it running then. Set pause: %s if it does no work outside requests.", head, api.PauseBetweenRequests)
	}
	return ""
}

// assessAwake adds a passing sleep check that names what kept an app awake,
// when it was awake most of the window for a reason other than pausing.
func assessAwake(out *api.AppHealthResponse, e Evidence) {
	if !e.AssessMemory {
		return
	}
	reason := e.Awake.neverSleeps()
	if reason == "" {
		return
	}
	add(out, "sleep", Pass, awakeAdvice(e.Awake.Percent(), reason), "configuration", "")
	out.Checks[len(out.Checks)-1].Reason = "never_sleeps"
}

// DebugAwake is the awake share `gregale debug status` shows; nil when not
// known.
func DebugAwake(a AwakeEvidence) *api.DebugStatusAwake {
	if !a.Known {
		return nil
	}
	out := &api.DebugStatusAwake{Percent: a.Percent(), WindowHours: api.AwakeShareWindowHours, Reasons: a.Reasons}
	if reason := a.neverSleeps(); reason != "" {
		out.Reason, out.Advice = reason, awakeAdvice(out.Percent, reason)
	}
	return out
}
