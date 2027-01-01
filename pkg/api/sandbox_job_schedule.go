package api

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/cronexpr"
)

// SandboxJobSchedule runs a trigger's definition on the commit at the head of
// a branch at set times (ADR-20261223224611 amendment 3).
type SandboxJobSchedule struct {
	Cron     string `json:"cron" jsonschema:"Five-field cron expression that runs at most once an hour, such as 0 3 * * *"`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone such as Europe/Istanbul. Omit for UTC."`
	Branch   string `json:"branch" jsonschema:"Exact name of the branch to test"`
	// The server sets the rest and ignores them in a request.
	NextRunAt *time.Time `json:"next_run_at,omitempty" jsonschema:"Read only: when the next run is due"`
	LastError string     `json:"last_error,omitempty" jsonschema:"Read only: why the last due run did not start"`
}

func (s SandboxJobSchedule) Validate() *Problem {
	if !validTriggerBranch(s.Branch) {
		return ErrValidation("schedule.branch must be an exact branch name such as main, without refs/ or wildcards")
	}
	if len(s.Cron) > SandboxJobScheduleCronMaxBytes {
		return ErrValidation(fmt.Sprintf("schedule.cron accepts at most %d bytes", SandboxJobScheduleCronMaxBytes))
	}
	if _, err := cronexpr.NormalizeCustomerTimezone(s.Timezone); err != nil {
		return ErrValidation("schedule.timezone must be an IANA timezone such as Europe/Istanbul")
	}
	if _, err := cronexpr.Parse(s.Cron, s.Timezone); err != nil {
		return ErrValidation("schedule.cron must be a five-field cron expression that can occur, such as 0 3 * * *")
	}
	runs, err := cronexpr.RunsPerHour(s.Cron)
	if err != nil {
		return ErrValidation("schedule.cron must be a five-field cron expression, such as 0 3 * * *")
	}
	if runs > SandboxJobScheduleRunsPerHourMax {
		return ErrValidation(fmt.Sprintf("schedule.cron may run at most %d time an hour, this one runs up to %d times", SandboxJobScheduleRunsPerHourMax, runs)).
			WithLimit(SandboxJobScheduleRunsPerHourMax, int64(runs))
	}
	return nil
}

// After returns the schedule with its timezone filled in and its next run set
// to the first one later than now.
func (s SandboxJobSchedule) After(now time.Time) (SandboxJobSchedule, error) {
	timezone, err := cronexpr.NormalizeCustomerTimezone(s.Timezone)
	if err != nil {
		return s, err
	}
	schedule, err := cronexpr.Parse(s.Cron, timezone)
	if err != nil {
		return s, err
	}
	next := schedule.Next(now).UTC()
	if next.IsZero() {
		return s, fmt.Errorf("%w: %q never fires", cronexpr.ErrInvalidSchedule, s.Cron)
	}
	s.Timezone, s.NextRunAt, s.LastError = timezone, &next, ""
	return s, nil
}
