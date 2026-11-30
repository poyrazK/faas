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
	// AwakeSeconds is how long in the window at least one instance was
	// awake; InstanceSeconds adds up every instance's awake seconds (two
	// instances awake for a minute count two minutes); Reasons weighs awake
	// reasons (api.AwakeReason*) by instance awake seconds, leaving out
	// unmeasured minutes.
	AwakeSeconds    int
	InstanceSeconds int
	Reasons         map[string]int
}

const awakeWindowSeconds = api.AwakeShareWindowHours * 3600

// awakeFrom folds resource minutes, newest first, into the evidence. guest-init
// samples once per api.RouteResourceSampleInterval (a second) and not while
// the guest is paused, frozen or parked, so a minute's samples are about the
// seconds its instance was awake: an app quiet-paused between pings has a row
// every minute but a few samples in each. Overlapping instances count once,
// by the most-sampled instance of each minute.
func awakeFrom(rows []routeresources.InstanceMinute, now time.Time) AwakeEvidence {
	from := now.Add(-api.AwakeShareWindowHours * time.Hour)
	oldest := now
	perMinute := map[int64]int{}
	reasons := map[string]int{}
	instanceSeconds := 0
	for _, r := range rows {
		if r.Minute.Before(oldest) {
			oldest = r.Minute
		}
		if r.Minute.Before(from) || !r.Minute.Before(now) || r.Samples <= 0 {
			continue
		}
		k := r.Minute.Unix()
		perMinute[k] = max(perMinute[k], r.Samples)
		instanceSeconds += r.Samples
		if r.AwakeReason != "" {
			reasons[r.AwakeReason] += r.Samples
		}
	}
	seconds := 0
	for _, s := range perMinute {
		seconds += s
	}
	// Without a minute from before the window, its start is not covered: the
	// app or its measurement may be younger, or the read stopped at its row
	// cap (rows come newest first, so a cut past the window loses nothing).
	// Without one inside it, recording may have stopped (the flag turned off,
	// an older vmmd): a day without rows is not a day asleep.
	if !oldest.Before(from) || len(perMinute) == 0 {
		return AwakeEvidence{}
	}
	return AwakeEvidence{Known: true, AwakeSeconds: min(seconds, awakeWindowSeconds), InstanceSeconds: instanceSeconds, Reasons: reasons}
}

// Percent is the awake share of the window.
func (a AwakeEvidence) Percent() int {
	return a.AwakeSeconds * 100 / awakeWindowSeconds
}

// mainReason is the reason other than pausable with the most awake seconds;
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
	if !e.AssessMemory || e.App.Manifest.ExecutionMode == api.ExecutionModeWorker {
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
// known. A worker serves no requests and does its work awake, so it gets the
// share without advice.
func DebugAwake(a AwakeEvidence, executionMode string) *api.DebugStatusAwake {
	if !a.Known {
		return nil
	}
	out := &api.DebugStatusAwake{Percent: a.Percent(), WindowHours: api.AwakeShareWindowHours, Reasons: a.Reasons}
	if executionMode == api.ExecutionModeWorker {
		return out
	}
	if reason := a.neverSleeps(); reason != "" {
		out.Reason, out.Advice = reason, awakeAdvice(out.Percent, reason)
	}
	return out
}
