package alerts

// ADR-045 amendment 2: cron_missed_runs fires when a cron stops succeeding,
// whatever the cause: failing runs, a pause after failures, no live
// deployment, a budget hold, or runs that never start.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/state"
)

// cronMissedRunsStore is what the cron_missed_runs metric reads.
type cronMissedRunsStore interface {
	state.CronSuccessReader
	ListCronsForApp(ctx context.Context, appID string) ([]state.Cron, error)
}

// lateCron is one watched cron and its scheduled times since its last
// successful run.
type lateCron struct {
	cron        state.Cron
	missed      int
	lastSuccess time.Time // zero: never succeeded
}

// observeCronMissedRuns reports the rule's cron's missed scheduled times,
// or the most for any watched cron of the app without a cron filter. A
// store that cannot answer, a stage rule, or a filtered cron that is gone
// degrades the rule.
func (e *Evaluator) observeCronMissedRuns(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	late, ok := e.lateCrons(ctx, rule)
	if !ok {
		return 0, false, skipDegraded
	}
	worst := 0
	if len(late) > 0 {
		worst = late[0].missed
	}
	return float64(worst), compareFloat(float64(worst), rule.Comparison, rule.Threshold), ""
}

// lateCrons lists the crons the rule watches, most missed scheduled times
// first. ok is false when the rule cannot be evaluated.
func (e *Evaluator) lateCrons(ctx context.Context, rule state.AlertRule) ([]lateCron, bool) {
	reader, ok := e.store.(cronMissedRunsStore)
	if !ok || rule.AppID == "" || rule.EnvironmentID != "" || !e.failureFilterTargetLive(ctx, rule) {
		return nil, false
	}
	crons, err := reader.ListCronsForApp(ctx, rule.AppID)
	if err != nil {
		e.log.Warn("alerts: list crons", "rule", rule.ID, "err", err)
		return nil, false
	}
	successes, err := reader.CronLastSuccesses(ctx, rule.AppID)
	if err != nil {
		e.log.Warn("alerts: read cron successes", "rule", rule.ID, "err", err)
		return nil, false
	}
	now := e.now()
	var late []lateCron
	for _, c := range crons {
		if rule.CronID != "" && c.ID != rule.CronID || !cronWatched(c) {
			continue
		}
		missed, err := cronMissedRuns(c, successes[c.ID], now)
		if err != nil {
			e.log.Warn("alerts: cron schedule", "rule", rule.ID, "cron", c.ID, "err", err)
			continue
		}
		late = append(late, lateCron{cron: c, missed: missed, lastSuccess: successes[c.ID]})
	}
	slices.SortStableFunc(late, func(a, b lateCron) int { return b.missed - a.missed })
	return late, true
}

// cronWatched reports whether a missed-runs rule watches the cron: a
// production cron the customer has not turned off. A cron Gregale stopped
// (paused after failing runs, no live deployment) is still watched; that is
// what the alert is for. A deleted app's crons and a clone's paused copies
// are not.
func cronWatched(c state.Cron) bool {
	return c.Enabled && !c.ClonePaused && c.DeploymentScope == "" && c.SuspendedReason != state.CronSuspendedAppDeleted
}

// cronMissedRuns counts the cron's scheduled times after its last success
// (or after its schedule took effect, if later) that are older than the
// grace a run gets to finish, capped at api.CronMissedRunsMax.
func cronMissedRuns(c state.Cron, lastSuccess, now time.Time) (int, error) {
	sched, err := cronexpr.Parse(c.Schedule, c.Timezone)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", c.Schedule, err)
	}
	from := c.CreatedAt
	if c.ScheduleAnchorAt.After(from) {
		from = c.ScheduleAnchorAt
	}
	if lastSuccess.After(from) {
		from = lastSuccess
	}
	deadline := now.Add(-cronRunGrace(c))
	n := 0
	for t := sched.Next(from); !t.IsZero() && !t.After(deadline) && n < api.CronMissedRunsMax; t = sched.Next(t) {
		n++
	}
	return n, nil
}

// cronRunGrace is how long after a scheduled time a run may still succeed
// before the time counts as missed: delivery delay, plus a command cron's
// timeout.
func cronRunGrace(c state.Cron) time.Duration {
	grace := api.CronMissedRunGrace
	if len(c.Command) > 0 {
		grace += time.Duration(c.CommandTimeoutSeconds) * time.Second
	}
	return grace
}

// cronMissedNotes names the late crons of a firing rule, most missed first.
func (e *Evaluator) cronMissedNotes(ctx context.Context, rule state.AlertRule) []string {
	late, ok := e.lateCrons(ctx, rule)
	if !ok {
		return nil
	}
	var notes []string
	for _, l := range late {
		if l.missed == 0 || len(notes) == api.AlertFailureNotes {
			break
		}
		notes = append(notes, routeAlertNote(lateCronNote(l)))
	}
	return notes
}

// lateCronNote describes one late cron: what it runs, how many scheduled
// times it missed, its last success and why Gregale stopped it, if it did.
func lateCronNote(l lateCron) string {
	target := l.cron.Path
	if len(l.cron.Command) > 0 {
		target = strings.Join(l.cron.Command, " ")
	}
	tz := l.cron.Timezone
	if tz == "" {
		tz = "UTC"
	}
	times := "times"
	if l.missed == 1 {
		times = "time"
	}
	note := fmt.Sprintf("Cron %s (%s %s, %s) missed %d scheduled %s", target, l.cron.Schedule, tz, l.cron.ID, l.missed, times)
	if l.missed >= api.CronMissedRunsMax {
		note = fmt.Sprintf("Cron %s (%s %s, %s) missed %d+ scheduled times", target, l.cron.Schedule, tz, l.cron.ID, api.CronMissedRunsMax)
	}
	if l.lastSuccess.IsZero() {
		note += "; no successful run on record"
	} else {
		note += "; last success " + l.lastSuccess.UTC().Format(failureNoteTime)
	}
	switch l.cron.SuspendedReason {
	case state.CronSuspendedNoLiveDeployment:
		note += "; paused: the app has no live deployment"
	case state.CronSuspendedFailing:
		note += "; paused after its recent runs all failed: fix the handler, then update the cron or deploy to resume it"
	case "":
	default:
		note += "; paused (" + l.cron.SuspendedReason + "), see gregale cron status"
	}
	return note
}
