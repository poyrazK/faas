// adr: 20261225110748 — a scheduled time is missed when no run of it can
// still succeed: skipped, failed, never started or without a release.
package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func agentClock(hhmm string) time.Time {
	at, err := time.Parse("2006-01-02 15:04", "2026-12-25 "+hhmm)
	if err != nil {
		panic(err)
	}
	return at
}

func TestAgentScheduleMissed(t *testing.T) {
	// Hourly with a 30 minute timeout: a time is missed after 45 minutes.
	hourly := state.AgentSchedule{Schedule: "0 * * * *", Since: agentClock("06:30"), Timeout: 30 * time.Minute}
	for _, tc := range []struct {
		name   string
		now    time.Time
		change func(*state.AgentSchedule)
		want   int
	}{
		{"never succeeded", agentClock("12:00"), func(*state.AgentSchedule) {}, 5},
		{"a new schedule is not late", agentClock("12:00"), func(s *state.AgentSchedule) { s.Since = agentClock("11:30") }, 0},
		{"the last run may still finish", agentClock("12:44"), func(s *state.AgentSchedule) { s.SucceededRunAt = agentClock("11:00") }, 0},
		{"the last run is too late", agentClock("12:45"), func(s *state.AgentSchedule) { s.SucceededRunAt = agentClock("11:00") }, 1},
		{"a run that waits for an approval", agentClock("12:00"), func(s *state.AgentSchedule) {
			s.SucceededRunAt = agentClock("09:00")
			s.ActiveRunTimes = []time.Time{agentClock("10:00").Add(4 * time.Second)}
		}, 1},
		{"an unknown version gets the longest timeout", agentClock("12:00"), func(s *state.AgentSchedule) { s.Timeout = 0 },
			max(0, int(5-time.Duration(api.AgentRunTimeoutMaxSec[len(api.AgentRunTimeoutMaxSec)-1])*time.Second/time.Hour))},
		{"the count stops", agentClock("12:00"), func(s *state.AgentSchedule) {
			s.Schedule, s.Since = "* * * * *", agentClock("12:00").AddDate(0, 0, -7)
		}, api.CronMissedRunsMax},
		{"times older than the runs kept do not count", agentClock("12:00"), func(s *state.AgentSchedule) {
			s.Schedule, s.Since = "0 0 1 1 *", agentClock("12:00").AddDate(-1, 0, 0)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := hourly
			tc.change(&s)
			if got, err := s.Missed(tc.now); err != nil || got != tc.want {
				t.Fatalf("missed %d %v, want %d", got, err, tc.want)
			}
		})
	}
	if _, err := (state.AgentSchedule{Schedule: "often"}).Missed(agentClock("12:00")); err == nil {
		t.Fatal("a schedule that does not parse counted")
	}
}

func TestAgentScheduleLastRunFailed(t *testing.T) {
	failed := state.AgentSchedule{Since: agentClock("06:00"), EndedUnsuccessful: true, EndedAt: agentClock("09:00"), FailedRunState: "timed_out"}
	for _, tc := range []struct {
		name   string
		change func(*state.AgentSchedule)
		want   bool
	}{
		{"failed", func(*state.AgentSchedule) {}, true},
		{"the workflow failed before a run", func(s *state.AgentSchedule) { s.FailedRunState = "" }, true},
		{"succeeded", func(s *state.AgentSchedule) { s.EndedUnsuccessful = false }, false},
		{"someone cancelled the run", func(s *state.AgentSchedule) { s.FailedRunState = "cancelled" }, false},
		{"failed before the schedule changed", func(s *state.AgentSchedule) { s.Since = agentClock("10:00") }, false},
	} {
		s := failed
		tc.change(&s)
		if got := s.LastRunFailed(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAgentScheduleMissedReason(t *testing.T) {
	runs := state.AgentSchedule{Released: true, Plan: api.PlanPro, Status: state.WorkflowScheduleStarted}
	for _, tc := range []struct {
		want   string
		change func(*state.AgentSchedule)
	}{
		{"", func(*state.AgentSchedule) {}},
		{"the app has no live release", func(s *state.AgentSchedule) { s.Released = false }},
		{"the app is in maintenance mode", func(s *state.AgentSchedule) { s.Maintenance = true }},
		{"the run before it was still going", func(s *state.AgentSchedule) { s.Status = state.WorkflowScheduleSkippedOverlap }},
		{"the app was at its limit of concurrent workflow runs", func(s *state.AgentSchedule) { s.Status = state.WorkflowScheduleSkippedQuota }},
	} {
		s := runs
		tc.change(&s)
		if got := s.MissedReason(); got != tc.want {
			t.Errorf("reason %q, want %q", got, tc.want)
		}
	}
}
