package api

import (
	"net/http"
	"strconv"
)

// Batches and schedules of one-call desktop runs (ADR-20261215080439
// amendment 10). They answer as a browser run's do (ADR-20261226110000).

// SandboxDesktopRunBatchRequest is POST /v1/desktop-run-batches: Run once for
// each of Inputs, whose values replace {{name}} in the goal.
type SandboxDesktopRunBatchRequest struct {
	Run    SandboxDesktopOneCallRunRequest `json:"run"`
	Inputs []map[string]string             `json:"inputs"`
}

// SandboxDesktopRunScheduleRequest is PUT /v1/desktop-run-schedules/{name}:
// Run at every time Cron names. Each is a batch of one.
type SandboxDesktopRunScheduleRequest struct {
	Cron     string                          `json:"cron"`
	Timezone string                          `json:"timezone,omitempty"`
	Paused   bool                            `json:"paused,omitempty"`
	Run      SandboxDesktopOneCallRunRequest `json:"run"`
}

const (
	CodeDesktopRunBatchUnavailable  = "desktop_run_batches_unavailable"
	CodeDesktopRunBatchNotFound     = "desktop_run_batch_not_found"
	CodeDesktopRunScheduleNotFound  = "desktop_run_schedule_not_found"
	CodeDesktopRunItemWaitExpired   = "desktop_run_wait_expired"
	CodeDesktopRunItemKeyEnded      = "desktop_run_key_ended"
	CodeDesktopRunItemRunNotStarted = "desktop_run_not_started"
	CodeRunScheduleNameTaken        = "run_schedule_name_taken"
)

// ErrDesktopRunBatchUnavailable refuses batches and schedules while they are
// switched off on this installation.
func ErrDesktopRunBatchUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeDesktopRunBatchUnavailable, "Desktop run batches are not available",
		"batches and schedules of desktop runs are not switched on for this installation yet").WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrDesktopRunBatchNotFound is an ID the account has no desktop batch for.
func ErrDesktopRunBatchNotFound() *Problem {
	return NewProblem(http.StatusNotFound, CodeDesktopRunBatchNotFound, "Batch not found",
		"the account has no such desktop run batch; a finished one is kept for "+strconv.Itoa(SandboxBrowserRunBatchKeepDays)+" days").
		WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrDesktopRunScheduleNotFound is a name the account has no desktop schedule
// for.
func ErrDesktopRunScheduleNotFound(name string) *Problem {
	return NewProblem(http.StatusNotFound, CodeDesktopRunScheduleNotFound, "Schedule not found",
		"no desktop run schedule named "+strconv.Quote(name)+"; GET /v1/desktop-run-schedules lists them").WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrRunScheduleNameTaken refuses a schedule whose name one of the other kind
// has: browser and desktop schedules share an account's names.
func ErrRunScheduleNameTaken(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeRunScheduleNameTaken, "Schedule name taken",
		"the account's browser and desktop run schedules share their names, and the other kind has "+strconv.Quote(name)+"; pick another").
		WithDocs(SandboxDesktopRunsDocsURL)
}

// ValidateSandboxDesktopRunBatchCall says why POST /v1/desktop-run-batches
// would refuse r before it reads the account, or "", with every run's inputs:
// apid checks only the first before it takes the batch.
func ValidateSandboxDesktopRunBatchCall(r SandboxDesktopRunBatchRequest) string {
	if problem := ValidateSandboxBrowserRunBatchInputs(r.Inputs, SandboxBrowserRunItemsWaitingMax[len(SandboxBrowserRunItemsWaitingMax)-1]); problem != "" {
		return problem
	}
	for i, inputs := range r.Inputs {
		run := r.Run
		run.Goal = FillSandboxBrowserRunInputs(run.Goal, inputs)
		if problem := ValidateSandboxDesktopOneCallRun(&run); problem != "" {
			return "inputs[" + strconv.Itoa(i) + "]: " + problem
		}
	}
	return ""
}
