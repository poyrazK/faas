package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/cronexpr"
)

// Batches and schedules of one-call browser runs (ADR-20261226110000).

// SandboxBrowserRunBatchRequest is POST /v1/browser-run-batches (§1): Run
// once for each of Inputs. With a recipe they are the recipe's inputs; without
// one, {{name}} in the goal and start_url is replaced by the input's value.
type SandboxBrowserRunBatchRequest struct {
	Run    SandboxBrowserRunRequest `json:"run"`
	Inputs []map[string]string      `json:"inputs"`
}

// SandboxBrowserRunBatchCounts is how a batch's runs stand.
type SandboxBrowserRunBatchCounts struct {
	// Waiting runs have not started: the plan's active runs are taken.
	Waiting   int `json:"waiting"`
	Active    int `json:"active"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	// GoalNotReached counts the succeeded runs whose model said that it did
	// not reach the goal.
	GoalNotReached int `json:"goal_not_reached,omitempty"`
}

// Batch states: finished once no run waits or is active.
const (
	SandboxBrowserRunBatchActive   = "active"
	SandboxBrowserRunBatchFinished = "finished"
)

// SandboxBrowserRunBatch is a batch; a list has it without run and items.
type SandboxBrowserRunBatch struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Schedule started the batch; empty for one a caller posted.
	Schedule    string                       `json:"schedule,omitempty"`
	Runs        SandboxBrowserRunBatchCounts `json:"runs"`
	Run         json.RawMessage              `json:"run,omitempty"`
	CreatedAt   time.Time                    `json:"created_at"`
	CancelledAt *time.Time                   `json:"cancelled_at,omitempty"`
	Items       []SandboxBrowserRunBatchItem `json:"items,omitempty"`
	// NextAfter is ?after= for the next page of items, 0 on the last.
	NextAfter int `json:"next_after,omitempty"`
}

// SandboxBrowserRunItemWaiting is an item whose run has not started. A
// started item has its run's state.
const SandboxBrowserRunItemWaiting = "waiting"

// SandboxBrowserRunBatchItem is one run of a batch, by its place in inputs
// from 1, with its result.
type SandboxBrowserRunBatchItem struct {
	N         int             `json:"n"`
	Inputs    json.RawMessage `json:"inputs"`
	State     string          `json:"state"`
	SandboxID string          `json:"sandbox_id,omitempty"`
	RunID     string          `json:"run_id,omitempty"`
	Answer    *string         `json:"answer,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	// GoalReached and GoalProblem are the run's (SandboxDesktopRun).
	GoalReached *bool                   `json:"goal_reached,omitempty"`
	GoalProblem string                  `json:"goal_problem,omitempty"`
	Error       *SandboxDesktopRunError `json:"error,omitempty"`
	FinishedAt  *time.Time              `json:"finished_at,omitempty"`
}

// SandboxBrowserRunBatchList is GET /v1/browser-run-batches, newest first.
type SandboxBrowserRunBatchList struct {
	Batches []SandboxBrowserRunBatch `json:"batches"`
}

// SandboxBrowserRunScheduleRequest is PUT /v1/browser-run-schedules/{name}
// (§2): Run at every time Cron names. Each is a batch of one.
type SandboxBrowserRunScheduleRequest struct {
	Cron     string                   `json:"cron"`
	Timezone string                   `json:"timezone,omitempty"`
	Paused   bool                     `json:"paused,omitempty"`
	Run      SandboxBrowserRunRequest `json:"run"`
}

// SandboxBrowserRunSchedule is a saved schedule.
type SandboxBrowserRunSchedule struct {
	Name     string          `json:"name"`
	Cron     string          `json:"cron"`
	Timezone string          `json:"timezone"`
	Paused   bool            `json:"paused"`
	Run      json.RawMessage `json:"run"`
	// NextRunAt is absent while the schedule is paused.
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
	// LastError is why the last due run did not start.
	LastError string    `json:"last_error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SandboxBrowserRunScheduleList is GET /v1/browser-run-schedules, by name.
type SandboxBrowserRunScheduleList struct {
	Schedules []SandboxBrowserRunSchedule `json:"schedules"`
}

// Why a due run did not start (§2).
const (
	SandboxBrowserRunScheduleMissed   = "missed"
	SandboxBrowserRunScheduleBusy     = "previous_run_active"
	SandboxBrowserRunScheduleInactive = "account_inactive"
	SandboxBrowserRunScheduleFull     = "too_many_waiting_runs"
	SandboxBrowserRunScheduleKeyEnded = "api_key_ended"
)

const (
	CodeBrowserRunBatchUnavailable  = "browser_run_batches_unavailable"
	CodeBrowserRunBatchNotFound     = "browser_run_batch_not_found"
	CodeBrowserRunScheduleNotFound  = "browser_run_schedule_not_found"
	CodeBrowserRunItemWaitExpired   = "browser_run_wait_expired"
	CodeBrowserRunItemKeyEnded      = "browser_run_key_ended"
	CodeBrowserRunItemRunNotStarted = "browser_run_not_started"
)

// ValidSandboxBrowserRunScheduleName reports whether name may name a schedule.
func ValidSandboxBrowserRunScheduleName(name string) bool {
	return sandboxBrowserRecipeName.MatchString(name)
}

// ValidateSandboxBrowserRunBatchInputs says why inputs are not a batch's, or
// "". Every run takes the same names.
func ValidateSandboxBrowserRunBatchInputs(inputs []map[string]string, maxItems int) string {
	switch {
	case len(inputs) == 0:
		return "inputs must have an object for each run"
	case len(inputs) > maxItems:
		return "inputs has " + strconv.Itoa(len(inputs)) + " runs; the plan allows " + strconv.Itoa(maxItems) + " waiting at once"
	}
	names := slices.Sorted(maps.Keys(inputs[0]))
	for i, in := range inputs {
		if refusal := ValidateSandboxBrowserRecipeInputs(in); refusal != "" {
			return "inputs[" + strconv.Itoa(i) + "]: " + refusal
		}
		if !slices.Equal(names, slices.Sorted(maps.Keys(in))) {
			return "inputs[" + strconv.Itoa(i) + "] must have the same names as inputs[0]"
		}
	}
	return ""
}

// FillSandboxBrowserRunInputs fills s's placeholders: {{name}} with the value
// as it is, {{name:query}} and {{name:path}} with it encoded for that part of
// a URL. It is one pass, so a value that looks like a placeholder stays as it
// is.
func FillSandboxBrowserRunInputs(s string, values map[string]string) string {
	pairs := make([]string, 0, len(values)*6)
	for _, name := range slices.Sorted(maps.Keys(values)) {
		v := values[name]
		pairs = append(pairs, "{{"+name+"}}", v, "{{"+name+":query}}", url.QueryEscape(v), "{{"+name+":path}}", url.PathEscape(v))
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// NextSandboxBrowserRun is the schedule's normalised timezone and its first
// time after now.
func NextSandboxBrowserRun(cron, timezone string, now time.Time) (string, time.Time, error) {
	timezone, err := cronexpr.NormalizeCustomerTimezone(timezone)
	if err != nil {
		return "", time.Time{}, err
	}
	schedule, err := cronexpr.Parse(cron, timezone)
	if err != nil {
		return "", time.Time{}, err
	}
	next := schedule.Next(now).UTC()
	if next.IsZero() {
		return "", time.Time{}, fmt.Errorf("%w: %q never fires", cronexpr.ErrInvalidSchedule, cron)
	}
	return timezone, next, nil
}

// ValidateSandboxBrowserRunCron refuses a cron and timezone no schedule takes.
func ValidateSandboxBrowserRunCron(cron, timezone string) *Problem {
	if len(cron) > SandboxJobScheduleCronMaxBytes {
		return ErrValidation(fmt.Sprintf("cron accepts at most %d bytes", SandboxJobScheduleCronMaxBytes))
	}
	if _, err := cronexpr.NormalizeCustomerTimezone(timezone); err != nil {
		return ErrValidation("timezone must be an IANA timezone such as Europe/Istanbul")
	}
	runs, err := cronexpr.RunsPerHour(cron)
	if err == nil {
		_, err = cronexpr.Parse(cron, timezone)
	}
	if err != nil {
		return ErrValidation("cron must be a five-field cron expression that can occur, such as 0 9 * * 1-5")
	}
	if runs > SandboxBrowserRunScheduleRunsPerHourMax {
		return ErrValidation(fmt.Sprintf("cron may run at most %d times an hour, this one runs up to %d times", SandboxBrowserRunScheduleRunsPerHourMax, runs)).
			WithLimit(SandboxBrowserRunScheduleRunsPerHourMax, int64(runs))
	}
	return nil
}

// ErrBrowserRunBatchUnavailable refuses batches and schedules while they are
// switched off on this installation (§6).
func ErrBrowserRunBatchUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeBrowserRunBatchUnavailable, "Browser run batches are not available",
		"batches and schedules of browser runs are not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}

// ErrBrowserRunBatchNotFound is an ID the account has no batch for.
func ErrBrowserRunBatchNotFound() *Problem {
	return NewProblem(http.StatusNotFound, CodeBrowserRunBatchNotFound, "Batch not found",
		"the account has no such browser run batch; a finished one is kept for "+strconv.Itoa(SandboxBrowserRunBatchKeepDays)+" days").
		WithDocs(SandboxBrowserDocsURL)
}

// ErrBrowserRunScheduleNotFound is a name the account has no schedule for.
func ErrBrowserRunScheduleNotFound(name string) *Problem {
	return NewProblem(http.StatusNotFound, CodeBrowserRunScheduleNotFound, "Schedule not found",
		"no browser run schedule named "+strconv.Quote(name)+"; GET /v1/browser-run-schedules lists them").WithDocs(SandboxBrowserDocsURL)
}
