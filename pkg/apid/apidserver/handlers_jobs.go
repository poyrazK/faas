// Package main — apid job-task handlers (issue #1184 Workstream A /
// ADR-099).
//
// Two-step IDOR-safe lookup pattern mirrors the cron handlers
// (handlers_ext.go::getCron at line 2509): resolve the job, verify
// account_id matches the authenticated account, then return. Both
// failure branches emit identical 404s so a probe cannot distinguish
// "missing" from "cross-account" — same security shape as the cron
// family. Routes are wired in cmd/apid/server.go alongside the cron
// / trigger / app families.
//
// Plan-tier gate (Free → 402 CodeJobsNotAllowed) lives in
// createJob/updateJob/createJobRun (write handlers); read endpoints
// return empty lists for Free accounts (the gate is on write, not
// read — same shape as the cron family's "Free has 0 cron:read but
// still 402 on cron:write" pattern).

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// jobResponse projects state.Job → api.JobResponse. Stable across
// all read endpoints so the SDK can decode with a single type. The
// handler family (listJobs / getJob / write responses) all funnel
// through this helper so a future column addition only needs to
// touch one projection site.
//
// env_overrides is the open-vocabulary jsonb map; decoded
// lazily here so a malformed row surfaces as an empty map (NOT a
// handler error — the handler treats a bad jsonb as a corruption
// signal that the operator CLI surfaces, not the customer-facing
// API).
func jobResponse(j state.Job) api.JobResponse {
	resp := api.JobResponse{
		SchedulePolicy: j.SchedulePolicy, FailureRules: j.FailureRules,
		ID:                         j.ID,
		AccountID:                  j.AccountID,
		Name:                       j.Name,
		Kind:                       j.Kind,
		Schedule:                   j.CronSchedule,
		ImageRef:                   j.ImageRef,
		ImageResolvedDigest:        j.ImageResolvedDigest,
		ImageStorageKey:            j.ImageStorageKey,
		ImageMaterializationStatus: j.ImageMaterializationStatus,
		ImageMaterializationError:  j.ImageMaterializationError,
		Command:                    j.Command,
		RAMMB:                      j.RAMMB,
		TaskTimeoutSec:             j.TaskTimeoutS,
		MaxParallelism:             j.MaxParallelism,
		RetryMax:                   j.RetryMax,
		Status:                     j.Status,
		CreatedAt:                  j.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:                  j.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if j.LastScheduledAt != nil && !j.LastScheduledAt.IsZero() {
		resp.LastScheduledAt = j.LastScheduledAt.UTC().Format(time.RFC3339)
	}
	if j.CronSchedule != "" {
		resp.Timezone = j.CronTimezone
	}
	if j.ImageMaterializedAt != nil && !j.ImageMaterializedAt.IsZero() {
		resp.ImageMaterializedAt = j.ImageMaterializedAt.UTC().Format(time.RFC3339)
	}
	if len(j.EnvOverrides) > 0 {
		var env map[string]string
		if err := json.Unmarshal(j.EnvOverrides, &env); err == nil {
			resp.EnvOverrides = env
		}
	}
	if resp.Command == nil {
		resp.Command = []string{}
	}
	return resp
}

// jobRunResponse projects state.JobRun → api.JobRunResponse.
// Aggregate counters come straight from the row (JobRunRecompute
// updates them after every terminal task transition); the wire
// shape stays stable across run lifecycle stages.
//
// RetryMax / TaskTimeoutSec are nullable overrides on the run. The public
// response always projects their effective values so inherited policy never
// appears as a misleading zero in list/detail output.
func jobRunResponse(r state.JobRun, job state.Job) api.JobRunResponse {
	resp := api.JobRunResponse{
		FailureRules: r.FailureRules, OccurrenceID: r.OccurrenceID, StartDeadlineAt: r.StartDeadlineAt,
		ID:                          r.ID,
		JobID:                       r.JobID,
		AccountID:                   r.AccountID,
		TriggerKind:                 r.TriggerKind,
		Tasks:                       r.Tasks,
		InputManifestVersion:        r.InputManifestVersion,
		InputDigest:                 r.InputDigest,
		InputManifestURI:            r.InputManifestURI,
		InputManifestSHA256:         r.InputManifestSHA256,
		Parallelism:                 r.Parallelism,
		ExecutionClass:              r.ExecutionClass,
		FailurePolicy:               r.FailurePolicy,
		AggregateStatus:             r.AggregateStatus,
		TasksSucceeded:              r.TasksSucceeded,
		TasksFailed:                 r.TasksFailed,
		TasksCancelled:              r.TasksCancelled,
		TasksRunning:                r.TasksRunning,
		DeadLetterCount:             r.DeadLetterCount,
		CreatedAt:                   r.CreatedAt.UTC().Format(time.RFC3339),
		RetryMax:                    job.RetryMax,
		TaskTimeoutSec:              job.TaskTimeoutS,
		Command:                     append([]string(nil), r.Command...),
		ImageRefSnapshot:            r.ImageRefSnapshot,
		ImageResolvedDigestSnapshot: r.ImageResolvedDigestSnapshot,
	}
	if r.RAMMBSnapshot != nil {
		resp.RAMMBSnapshot = *r.RAMMBSnapshot
	}
	if r.SourceRunID != nil {
		resp.SourceRunID = *r.SourceRunID
	}
	if len(r.EffectiveEnvSnapshot) > 0 {
		_ = json.Unmarshal(r.EffectiveEnvSnapshot, &resp.EffectiveEnvSnapshot)
	}
	if r.RetryMax != nil {
		resp.RetryMax = *r.RetryMax
	}
	if r.TaskTimeoutS != nil {
		resp.TaskTimeoutSec = *r.TaskTimeoutS
	}
	if r.Command == nil { // rows created before command snapshots
		resp.Command = append([]string{}, job.Command...)
	}
	if resp.Command == nil {
		resp.Command = []string{}
	}
	if r.EnvOverrides != nil {
		var env map[string]string
		if err := json.Unmarshal(r.EnvOverrides, &env); err == nil {
			resp.EnvOverrides = env
		}
	}
	if r.StartedAt != nil && !r.StartedAt.IsZero() {
		resp.StartedAt = r.StartedAt.UTC().Format(time.RFC3339)
	}
	if r.EligibleAt != nil {
		resp.EligibleAt = r.EligibleAt.UTC().Format(time.RFC3339)
	}
	if r.LatestStartAt != nil {
		resp.LatestStartAt = r.LatestStartAt.UTC().Format(time.RFC3339)
	}
	if r.FinishedAt != nil && !r.FinishedAt.IsZero() {
		resp.FinishedAt = r.FinishedAt.UTC().Format(time.RFC3339)
	}
	return resp
}

// jobTaskResponse projects state.JobTask → api.JobTaskResponse.
// LeaseToken is intentionally OMITTED — it is an internal
// dispatch primitive (see pkg/sched/lease.go); exposing it on the
// wire would let a customer probe the lease state for a task they
// don't own (cross-tenant enumeration). The error_class is the
// canonical mapped string (succeeded / failed / timeout / oom /
// cancelled / infra) so the dashboard can render the bucket
// without joining events.
//
// Nullable columns (InstanceID / ErrorClass / ErrorMessage /
// ExitCode / StartedAt / FinishedAt) are dereferenced here so
// the wire shape stays flat — the dashboard renders a missing
// error_class as "" (no chip) rather than a JSON null.
func jobTaskResponse(t state.JobTask) api.JobTaskResponse {
	resp := api.JobTaskResponse{
		WorkDecision: t.WorkDecision, OutcomeCode: t.OutcomeCode,
		RunID:           t.RunID,
		TaskIndex:       t.TaskIndex,
		InputID:         t.InputID,
		InputRef:        t.InputRef,
		SourceTaskIndex: t.SourceTaskIndex,
		OutputManifest:  t.OutputManifest,
		Status:          t.Status,
		Attempt:         t.Attempt,
		CreatedAt:       t.CreatedAt.UTC().Format(time.RFC3339),
	}
	if t.InstanceID != nil {
		resp.InstanceID = *t.InstanceID
	}
	if t.ErrorClass != nil {
		resp.ErrorClass = *t.ErrorClass
	}
	if t.ErrorMessage != nil {
		resp.ErrorMessage = *t.ErrorMessage
	}
	if t.ExitCode != nil {
		resp.ExitCode = *t.ExitCode
	}
	if t.StartedAt != nil && !t.StartedAt.IsZero() {
		resp.StartedAt = t.StartedAt.UTC().Format(time.RFC3339)
	}
	if t.FinishedAt != nil && !t.FinishedAt.IsZero() {
		resp.FinishedAt = t.FinishedAt.UTC().Format(time.RFC3339)
	}
	return resp
}

// resolveJob is the shared IDOR-safe two-step. Called by every
// per-job read/write handler. Returns:
//
//   - (job, true, nil)       when the slug exists AND the
//     account_id matches the caller.
//   - (state.Job{}, false, nil) when missing OR cross-account;
//     caller maps both to the same 404 so a probe cannot
//     distinguish the two.
//
// Mirrors the cron precedent at handlers_ext.go::getCron and
// updateCron/deleteCron. The boolean second return distinguishes
// "found" (true) from "absent" (false) for handlers that need
// to emit different audit shapes (e.g. deleteJob uses false to
// short-circuit the soft-delete noise).
func (s *server) resolveJob(ctx context.Context, name string, acct state.Account) (state.Job, bool, error) {
	j, err := s.store.JobGetByName(ctx, acct.ID, name)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.Job{}, false, nil
		}
		return state.Job{}, false, err
	}
	if j.AccountID != acct.ID {
		// Defense in depth: JobGetByName is already
		// scoped to (account_id, name), but a future
		// refactor that drops the scope still preserves
		// the cross-tenant guard.
		return state.Job{}, false, nil
	}
	return j, true, nil
}

// resolveJobRun resolves a run to its job+account chain. Two
// queries (run → job → account_id compare) to keep the IDOR
// shape uniform across the family.
func (s *server) resolveJobRun(ctx context.Context, runID string, acct state.Account) (state.Job, state.JobRun, bool, error) {
	return s.resolveJobRunWithLookup(ctx, runID, acct, s.store.JobGetByID)
}

func (s *server) resolveJobRunRead(ctx context.Context, runID string, acct state.Account) (state.Job, state.JobRun, bool, error) {
	lookup := s.store.JobGetByID
	if history, ok := s.store.(state.ImageRunHistoryStore); ok {
		lookup = history.JobGetByIDForRunHistory
	}
	return s.resolveJobRunWithLookup(ctx, runID, acct, lookup)
}

func (s *server) resolveJobRunWithLookup(ctx context.Context, runID string, acct state.Account, lookup func(context.Context, string) (state.Job, error)) (state.Job, state.JobRun, bool, error) {
	run, err := s.store.JobRunGetByID(ctx, runID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.Job{}, state.JobRun{}, false, nil
		}
		return state.Job{}, state.JobRun{}, false, err
	}
	job, err := lookup(ctx, run.JobID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.Job{}, state.JobRun{}, false, nil
		}
		return state.Job{}, state.JobRun{}, false, err
	}
	if job.AccountID != acct.ID {
		return state.Job{}, state.JobRun{}, false, nil
	}
	return job, run, true, nil
}

// parsePagination extracts ?limit= / ?offset= query parameters
// with the app-list / cron-list clamp (limit ∈ [1, 200], default
// 50; offset ≥ 0, default 0). Shared by listJobs / listJobRuns
// / listJobRunTasks.
func parsePagination(r *http.Request) (limit, offset int) {
	limit = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return limit, offset
}

// parseJobsPaginationStrict validates explicit pagination parameters for the
// public jobs list. The older shared parser intentionally preserves lenient
// defaults for job-run/task history; the top-level jobs endpoint must reject
// malformed values so an empty page cannot be mistaken for a valid filter.
func parseJobsPaginationStrict(r *http.Request) (limit, offset int, err error) {
	limit = 50
	q := r.URL.Query()
	if _, present := q["limit"]; present {
		raw := q.Get("limit")
		n, parseErr := strconv.Atoi(raw)
		if parseErr != nil || n < 1 || n > 200 {
			return 0, 0, fmt.Errorf("limit must be an integer between 1 and 200")
		}
		limit = n
	}
	if _, present := q["offset"]; present {
		raw := q.Get("offset")
		n, parseErr := strconv.Atoi(raw)
		if parseErr != nil || n < 0 {
			return 0, 0, fmt.Errorf("offset must be a non-negative integer")
		}
		offset = n
	}
	return limit, offset, nil
}

// --- 6 read handlers (Mega-1 M11.2) ----------------------------------

// listJobs handles GET /v1/jobs. Page-based pagination; the
// response's NextOffset=-1 indicates the last page (consistent
// with the apps list endpoint at handlers.go:79).
//
// Plan gating: Free accounts return an empty list (NOT 402 —
// the read gate is not in the plan; the customer is allowed to
// see "no jobs" on a Free plan, the same way a Free customer
// can GET /v1/apps and see an empty list when none are deployed
// below the limit). Write attempts (POST/PATCH/DELETE) hit 402.
//
// Total is computed from JobCountByAccount (cheap, single-row
// SELECT) so the dashboard can render "showing 1-50 of 247"
// without an unbounded count.
func (s *server) listJobs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, offset, err := parseJobsPaginationStrict(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	var (
		total int
		jobs  []state.Job
	)
	if resourcelabels.Requested(r.URL.Query()) {
		jobs, err = s.allJobs(r.Context(), acct.ID)
	} else {
		total, err = s.store.JobCountByAccount(r.Context(), acct.ID)
		if err == nil {
			jobs, err = s.store.JobListByAccount(r.Context(), acct.ID, limit, offset)
		}
	}
	if err != nil {
		s.log.Error("list jobs failed", "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list jobs"))
		return
	}
	out, problem := s.jobListResponse(r, acct, jobs)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if resourcelabels.Requested(r.URL.Query()) {
		// A selected list is filtered whole, then paged.
		total = len(out)
		out = out[min(offset, total):min(offset+limit, total)]
	}
	nextOffset := -1
	if offset+len(out) < total {
		nextOffset = offset + len(out)
	}
	writeJSON(w, http.StatusOK, api.ListJobsResponse{
		Jobs:       out,
		Limit:      limit,
		Offset:     offset,
		NextOffset: nextOffset,
		Total:      total,
	})
}

// allJobs reads every job of an account, page by page. A selector filters
// the whole list (ADR-20261031100025): JobMaxPerAccount bounds it, so a
// handful of pages at most.
func (s *server) allJobs(ctx context.Context, accountID string) ([]state.Job, error) {
	const page = 200
	var all []state.Job
	for {
		jobs, err := s.store.JobListByAccount(ctx, accountID, page, len(all))
		if err != nil {
			return nil, err
		}
		all = append(all, jobs...)
		if len(jobs) < page {
			return all, nil
		}
	}
}

// jobListResponse applies ?selector= and labels to a job list.
func (s *server) jobListResponse(r *http.Request, acct state.Account, jobs []state.Job) ([]api.JobResponse, *api.Problem) {
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	filter, problem := s.listLabels(r, acct, state.LabelKindJob, ids)
	if problem != nil {
		return nil, problem
	}
	out := make([]api.JobResponse, 0, len(jobs))
	for _, j := range jobs {
		if filter.keep(j.ID) {
			resp := jobResponse(j)
			resp.Labels = filter.labelsOf(j.ID)
			out = append(out, resp)
		}
	}
	return out, nil
}

// getJob handles GET /v1/jobs/{name}. Two-step IDOR-safe lookup:
// resolve by (account_id, name) which already enforces ownership;
// the explicit account_id check is defense in depth.
func (s *server) getJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	j, ok, err := s.resolveJob(r.Context(), name, acct)
	if err != nil {
		s.log.Error("get job failed", "name", name, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not get job"))
		return
	}
	if !ok {
		s.notFound(w, "no such job")
		return
	}
	resp := jobResponse(j)
	resp.Labels = s.resourceLabels(r, acct, state.LabelKindJob, j.ID)
	s.jobInputPrefixResponse(r.Context(), acct, &resp)
	writeJSON(w, http.StatusOK, resp)
}

// listJobRuns handles GET /v1/jobs/{name}/runs. Two-step: resolve
// the job (404 on missing/cross-account), then list runs scoped
// to the job_id. Returns an empty list when the job has no runs
// — distinct from 404 "no such job" — so a fresh job's dashboard
// view renders as "0 runs" rather than an error chip.
func (s *server) listJobRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	job, ok, err := s.resolveJob(r.Context(), name, acct)
	if err != nil {
		s.log.Error("list job runs: resolve failed", "name", name, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list runs"))
		return
	}
	if !ok {
		s.notFound(w, "no such job")
		return
	}
	limit, offset := parsePagination(r)
	runs, err := s.store.JobRunListByJob(r.Context(), job.ID, limit, offset)
	if err != nil {
		s.log.Error("list job runs failed", "job", job.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list runs"))
		return
	}
	out := make([]api.JobRunResponse, 0, len(runs))
	for _, run := range runs {
		out = append(out, jobRunResponse(run, job))
	}
	// Run count is per-job (not per-account); the dashboard
	// only needs the visible page + the next-offset hint. No
	// total computation — a job's runs are append-only so an
	// O(runs) count is cheap for hobby (<100) but bounded
	// for Pro (<1000) and Scale (<5000). Defer the unbounded
	// count until the dashboard asks for it.
	nextOffset := -1
	if len(out) == limit {
		nextOffset = offset + len(out)
	}
	total := offset + len(out)
	if len(out) < limit {
		total = offset + len(out)
	}
	merged, kept := s.mergeJobPrefixListings(r.Context(), acct, job, offset, limit, out)
	if kept < len(out) {
		nextOffset = offset + kept
	}
	total += len(merged) - len(out)
	out = merged
	writeJSON(w, http.StatusOK, api.ListJobRunsResponse{
		Runs:       out,
		Limit:      limit,
		Offset:     offset,
		NextOffset: nextOffset,
		Total:      total,
	})
}

// getJobRun handles GET /v1/jobs/{name}/runs/{id}. Two-step via
// resolveJobRun which walks run → job → account_id compare.
func (s *server) getJobRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	job, run, ok, err := s.resolveJobRunRead(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("get job run failed", "id", runID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not get run"))
		return
	}
	if !ok {
		if !s.jobPrefixListingRead(w, r, acct, runID) {
			s.notFound(w, "no such run")
		}
		return
	}
	resp := jobRunResponse(run, job)
	s.decorateJobRunListing(r.Context(), acct, &resp)
	writeJSON(w, http.StatusOK, resp)
}

// listJobRunTasks handles GET /v1/jobs/{name}/runs/{id}/tasks.
// Walks run → job → account, then lists tasks ordered by
// task_index (the dispatch tick's primary key).
func (s *server) listJobRunTasks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	job, _, ok, err := s.resolveJobRunRead(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("list run tasks: resolve failed", "id", runID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list tasks"))
		return
	}
	if !ok || job.Name != r.PathValue("name") {
		s.notFound(w, "no such run")
		return
	}
	limit, offset := parsePagination(r)
	tasks, err := s.store.JobTaskList(r.Context(), runID, limit, offset)
	if err != nil {
		s.log.Error("list run tasks failed", "run", runID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list tasks"))
		return
	}
	out := make([]api.JobTaskResponse, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, jobTaskResponse(t))
	}
	nextOffset := -1
	if len(out) == limit {
		nextOffset = offset + len(out)
	}
	total := offset + len(out)
	if len(out) < limit {
		total = offset + len(out)
	}
	writeJSON(w, http.StatusOK, api.ListJobTasksResponse{
		Tasks:      out,
		Limit:      limit,
		Offset:     offset,
		NextOffset: nextOffset,
		Total:      total,
	})
}

// getJobTaskLogs handles GET /v1/jobs/{name}/runs/{id}/tasks/
// {idx}/logs. Two-step: resolve run → account; then resolve
// task by (run_id, task_index), then read the durable combined
// stdout/stderr tail captured by schedd before it destroys the
// terminal task's microVM.
//
// Truncated=true means the tail was capped at MaxBytes;
// clients re-fetch with a larger limit to see more. Empty
// LogContent with Truncated=false means the task never produced
// output (process exited before writing anything — common for
// OOM-killed tasks).
func (s *server) getJobTaskLogs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	taskIdxStr := r.PathValue("idx")
	taskIdx, err := strconv.Atoi(taskIdxStr)
	if err != nil || taskIdx < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid task_index", "task_index must be a non-negative integer"))
		return
	}
	_, _, ok, err := s.resolveJobRunRead(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("get task logs: resolve failed", "id", runID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not get logs"))
		return
	}
	if !ok {
		s.notFound(w, "no such run")
		return
	}
	task, err := s.store.JobTaskGet(r.Context(), runID, taskIdx)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such task")
			return
		}
		s.log.Error("get task logs: task lookup failed", "run", runID, "task", taskIdx, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not get logs"))
		return
	}
	// MaxBytes is bounded at 1 MiB and defaults to a compact 64 KiB tail.
	maxBytes := api.DefaultJobTaskLogMaxBytes
	if v := r.URL.Query().Get("max_bytes"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.MaxJobTaskLogMaxBytes {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid max_bytes", fmt.Sprintf("max_bytes must be between 1 and %d", api.MaxJobTaskLogMaxBytes)))
			return
		}
		maxBytes = n
	}
	logContent := task.LogContent
	truncated := task.LogTruncated
	if len(logContent) > maxBytes {
		truncated = true
		logContent = logContent[len(logContent)-maxBytes:]
		for len(logContent) > 0 && !utf8.ValidString(logContent) {
			logContent = logContent[1:]
		}
	}
	writeJSON(w, http.StatusOK, api.JobTaskLogResponse{
		TaskStatus: task.Status,
		LogContent: logContent,
		Truncated:  truncated,
		MaxBytes:   maxBytes,
	})
}

func (s *server) listJobTaskAttempts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	taskIndex, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || taskIndex < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid task_index", "task_index must be a non-negative integer"))
		return
	}
	job, _, ok, err := s.resolveJobRunRead(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("list task attempts: resolve failed", "run", runID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list attempts"))
		return
	}
	if !ok || job.Name != r.PathValue("name") {
		s.notFound(w, "no such run")
		return
	}
	if _, err := s.store.JobTaskGet(r.Context(), runID, taskIndex); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such task")
		} else {
			s.log.Error("list task attempts: task lookup failed", "run", runID, "task", taskIndex, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not list attempts"))
		}
		return
	}
	limit, offset := parsePagination(r)
	attempts, err := s.store.JobTaskAttemptList(r.Context(), runID, taskIndex, limit, offset)
	if err != nil {
		s.log.Error("list task attempts failed", "run", runID, "task", taskIndex, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list attempts"))
		return
	}
	out := make([]api.JobTaskAttemptResponse, 0, len(attempts))
	for _, attempt := range attempts {
		item := api.JobTaskAttemptResponse{
			WorkDecision: attempt.WorkDecision, OutcomeCode: attempt.OutcomeCode,
			RunID: attempt.RunID, TaskIndex: attempt.TaskIndex,
			Attempt: attempt.Attempt, InputID: attempt.InputID, InputRef: attempt.InputRef,
			Status: attempt.Status, ErrorClass: stringValue(attempt.ErrorClass),
			ErrorMessage: stringValue(attempt.ErrorMessage), ExitCode: attempt.ExitCode,
			FinishedAt: attempt.FinishedAt.UTC().Format(time.RFC3339Nano),
			LogContent: attempt.LogContent, LogTruncated: attempt.LogTruncated,
			OutputManifest: attempt.OutputManifest,
		}
		if attempt.InstanceID != nil {
			item.InstanceID = *attempt.InstanceID
		}
		if attempt.StartedAt != nil {
			item.StartedAt = attempt.StartedAt.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, item)
	}
	next := -1
	if len(out) == limit {
		next = offset + len(out)
	}
	writeJSON(w, http.StatusOK, api.ListJobTaskAttemptsResponse{Attempts: out, Limit: limit, Offset: offset, NextOffset: next})
}

// replayFailedJobRun creates a linked run containing only non-successful
// inputs from a terminal run. Storage selects them atomically with creation.
func (s *server) replayFailedJobRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	// A prefix run is checked first: one whose listing never finished has
	// no job run to resolve, but is still a run the caller can see.
	if !s.allowJobPrefixReplay(w, r, acct, r.PathValue("id")) {
		return
	}
	job, source, ok, err := s.resolveJobRun(r.Context(), r.PathValue("id"), acct)
	if err != nil {
		s.log.Error("replay failed run: resolve failed", "run", r.PathValue("id"), "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not replay run"))
		return
	}
	if !ok || job.Name != r.PathValue("name") {
		s.notFound(w, "no such run")
		return
	}
	idx := acct.Plan.PlanIndex()
	if source.Tasks > api.JobMaxTasksPerRun[idx] {
		api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "tasks_per_run", api.JobMaxTasksPerRun[idx], source.Tasks))
		return
	}
	if source.RAMMBSnapshot != nil && *source.RAMMBSnapshot > api.JobRAMMB[idx] {
		api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "ram_mb", api.JobRAMMB[idx], *source.RAMMBSnapshot))
		return
	}
	if source.Parallelism > api.JobMaxParallelismPerRun[idx] ||
		(source.TaskTimeoutS != nil && *source.TaskTimeoutS > api.JobTaskTimeoutSec[idx]) ||
		(source.RetryMax != nil && *source.RetryMax > api.JobMaxRetries[idx]) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Run exceeds current plan", "the source execution policy exceeds the current plan limits"))
		return
	}
	run, _, err := s.store.JobRunReplayFailed(r.Context(), source.ID, acct.ID)
	if err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Run cannot be replayed", "the source must be terminal with failed inputs and the same ready image digest"))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such run")
			return
		}
		s.log.Error("replay failed run failed", "run", source.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not replay run"))
		return
	}
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"run_created","job_id":"%s","run_id":"%s","account_id":"%s"}`, job.ID, run.ID, acct.ID))
	writeJSON(w, http.StatusCreated, jobRunResponse(run, job))
}

// --- 5 write handlers (Mega-1 M11.3) ---------------------------------

// buildJob applies defaults and clamps the per-plan caps. Returns
// the Job to persist or a *Problem for the first violation.
//
// Plan gate fires BEFORE slug check so a Free customer's POST
// gets 402 with the upgrade copy the dashboard renders, not a
// generic validation error. caps lookups are explicit (no
// implicit "0 means plan default") so a Free customer's POST
// with ram_mb=0 still fails fast on JobsAllowed.
//
// Defaults:
//   - kind       → "batch" when empty
//   - RAMMB      → api.JobDefaultRAMMB when 0
//   - TaskTimeoutS → api.JobDefaultTaskTimeoutSec when 0
//   - MaxParallelism → api.JobDefaultParallelism when 0
//   - RetryMax   → api.JobDefaultRetryMax when 0
//
// Clamps:
//   - RAMMB / TaskTimeoutS / MaxParallelism / RetryMax cannot
//     exceed the per-plan cap (hard ceiling).
func (s *server) buildJob(acct state.Account, req api.CreateJobRequest) (state.Job, *api.Problem) {
	if prob := validateWorkPolicies(req.SchedulePolicy, req.FailureRules); prob != nil {
		return state.Job{}, prob
	}
	if req.SchedulePolicy != nil && strings.TrimSpace(req.Schedule) == "" {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Missing schedule", "schedule_policy requires a recurring schedule")
	}
	if !acct.Plan.JobsAllowed() {
		return state.Job{}, api.ErrPlanJobsNotAllowed(acct.Plan)
	}
	if !validSlug(req.Name) {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid slug", "slug must be 3–40 chars, lowercase letters, digits, and hyphens")
	}
	kind := req.Kind
	schedule := strings.TrimSpace(req.Schedule)
	timezone := "UTC"
	if schedule != "" {
		kind = "recurring"
		var err error
		timezone, err = cronexpr.NormalizeTimezone(req.Timezone)
		if err != nil {
			return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid timezone", "timezone must be a valid IANA location")
		}
		if _, err := cronexpr.Parse(schedule, timezone); err != nil {
			return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid schedule", "schedule must be a valid five-field cron expression")
		}
	} else if kind == "recurring" {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Missing schedule", "recurring jobs require a schedule")
	} else if req.Timezone != "" {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Timezone without schedule", "timezone can only be set for a recurring job")
	}
	if kind == "" {
		kind = "batch"
	}
	if kind != "batch" && kind != "recurring" {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid kind", "kind must be 'batch' or 'recurring'")
	}
	if strings.TrimSpace(req.ImageRef) == "" {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid image_ref", "image_ref is required")
	}
	if prob := validateJobImageDigest(req.ImageRef); prob != nil {
		return state.Job{}, prob
	}
	if len(req.Command) > 64 {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid command", "command array may contain at most 64 entries")
	}
	idx := acct.Plan.PlanIndex()
	ramMB := req.RAMMB
	if ramMB == 0 {
		ramMB = api.JobDefaultRAMMB
	}
	if prob := api.ValidateJobRAMMB(ramMB); prob != nil {
		return state.Job{}, prob
	}
	if cap := api.JobRAMMB[idx]; ramMB > cap {
		return state.Job{}, api.ErrJobQuota(acct.Plan, "ram_mb", cap, ramMB)
	}
	taskTimeoutS := req.TaskTimeoutSec
	if taskTimeoutS == 0 {
		taskTimeoutS = api.JobDefaultTaskTimeoutSec
	}
	if taskTimeoutS < 0 {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid task_timeout_s", "task_timeout_s must be positive")
	}
	if cap := api.JobTaskTimeoutSec[idx]; taskTimeoutS > cap {
		return state.Job{}, api.ErrJobQuota(acct.Plan, "task_timeout_s", cap, taskTimeoutS)
	}
	maxParallelism := req.MaxParallelism
	if maxParallelism == 0 {
		maxParallelism = api.JobDefaultParallelism
	}
	if maxParallelism < 0 {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid max_parallelism", "max_parallelism must be positive")
	}
	if cap := api.JobMaxParallelismPerRun[idx]; maxParallelism > cap {
		return state.Job{}, api.ErrJobQuota(acct.Plan, "max_parallelism", cap, maxParallelism)
	}
	retryMax := req.RetryMax
	if retryMax == 0 {
		retryMax = api.JobDefaultRetryMax
	}
	if retryMax < 0 {
		return state.Job{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid retry_max", "retry_max must be non-negative")
	}
	if cap := api.JobMaxRetries[idx]; retryMax > cap {
		return state.Job{}, api.ErrJobQuota(acct.Plan, "retry_max", cap, retryMax)
	}
	if prob := api.ValidateArgvNUL("command", req.Command); prob != nil {
		return state.Job{}, prob
	}
	envOverrides, prob := encodeEnvOverrides(req.EnvOverrides)
	if prob != nil {
		return state.Job{}, prob
	}
	return state.Job{
		SchedulePolicy: req.SchedulePolicy, FailureRules: req.FailureRules,
		AccountID:      acct.ID,
		Name:           req.Name,
		Kind:           kind,
		ImageRef:       req.ImageRef,
		Command:        req.Command,
		EnvOverrides:   envOverrides,
		RAMMB:          ramMB,
		TaskTimeoutS:   taskTimeoutS,
		MaxParallelism: maxParallelism,
		RetryMax:       retryMax,
		Status:         "active",
		CronSchedule:   schedule,
		CronTimezone:   timezone,
	}, nil
}

// encodeEnvOverrides marshals the env map to jsonb. nil map →
// nil bytes (the column is nullable, so a missing override is a
// no-op rather than an empty {}). Returns 400 on a marshal
// failure (the map contains a non-UTF-8 key — defensive).
func encodeEnvOverrides(env map[string]string) (json.RawMessage, *api.Problem) {
	if env == nil {
		return nil, nil
	}
	for key, value := range env {
		if strings.IndexByte(key, 0) >= 0 || strings.IndexByte(value, 0) >= 0 {
			return nil, api.ErrNULValue("env_overrides")
		}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid env_overrides", err.Error())
	}
	return b, nil
}

// createJob handles POST /v1/jobs. Plan-tier gate (JobsAllowed)
// precedes slug check + per-account quota. The per-account quota
// gate uses the optional JobCreateIfUnderQuota atomic store seam. Older
// adapters fall back to the count-then-insert pair for compatibility.
func (s *server) createJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateJobRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	job, prob := s.buildJob(acct, req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	prefixPatch, ok := s.prepareJobInputPrefix(w, r, acct, req.InputPrefix, false, false)
	if !ok {
		return
	}
	limit := api.JobMaxPerAccount[acct.Plan.PlanIndex()]
	var created state.Job
	var err error
	if job.CronSchedule != "" || job.SchedulePolicy != nil || job.FailureRules != nil {
		creator, ok := s.store.(state.JobScheduleCreateStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("scheduled jobs are unavailable"))
			return
		}
		created, err = creator.JobCreateScheduledIfUnderQuota(r.Context(), job, limit)
	} else if creator, ok := s.store.(state.JobQuotaCreator); ok {
		created, err = creator.JobCreateIfUnderQuota(r.Context(), acct.ID, job.Name, job.Kind,
			job.ImageRef, job.Command, job.RAMMB, job.TaskTimeoutS,
			job.MaxParallelism, job.RetryMax, job.EnvOverrides, limit)
	} else {
		// Compatibility path for lightweight Store adapters that have not
		// adopted the account-locking quota seam yet.
		count, countErr := s.store.JobCountByAccount(r.Context(), acct.ID)
		if countErr != nil {
			s.log.Error("create job: count failed", "account", acct.ID, "err", countErr)
			api.WriteProblem(w, api.ErrCapacity("could not create job"))
			return
		}
		if count >= limit {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "per_account", limit, count))
			return
		}
		created, err = s.store.JobCreate(r.Context(), acct.ID, job.Name, job.Kind,
			job.ImageRef, job.Command, job.RAMMB, job.TaskTimeoutS,
			job.MaxParallelism, job.RetryMax, job.EnvOverrides)
	}
	if err != nil {
		switch {
		case errors.Is(err, financial.ErrComputeUnavailable):
			api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "financial_compute_not_ready", "Job compute authority unavailable", "The compute authority could not be verified. Retry after native compute owners are ready."))
		case errors.Is(err, state.ErrJobQuotaExceeded):
			var qe *state.JobQuotaError
			if errors.As(err, &qe) {
				api.WriteProblem(w, api.ErrJobQuota(acct.Plan, string(qe.Scope), qe.Limit, qe.Observed))
			} else {
				api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "per_account", limit, limit))
			}
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Name taken", fmt.Sprintf("job name %q is already in use", job.Name)))
		default:
			s.log.Error("create job: insert failed", "account", acct.ID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not create job"))
		}
		return
	}
	// The prefix is stored before the job is announced: a job whose prefix
	// could not be stored is deleted again, so a retry can reuse the name.
	if prob := s.storeJobInputPrefix(r.Context(), acct, created.ID, prefixPatch); prob != nil {
		if _, _, derr := s.store.JobSoftDelete(context.WithoutCancel(r.Context()), created.ID); derr != nil {
			s.log.Error("create job: delete job whose prefix was not stored failed", "job", created.ID, "err", derr)
		}
		api.WriteProblem(w, prob)
		return
	}
	s.log.Info("job created", "job", created.ID, "name", logsanitize.Field(created.Name), "account", acct.ID)
	s.audit.Emit(r.Context(), "job.created", &acct.ID, map[string]any{
		"job_id":  created.ID,
		"name":    created.Name,
		"kind":    created.Kind,
		"ram_mb":  created.RAMMB,
		"command": created.Command,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"created","job_id":"%s","account_id":"%s"}`, created.ID, acct.ID))
	resp := jobResponse(created)
	s.jobInputPrefixResponse(r.Context(), acct, &resp)
	writeJSON(w, http.StatusCreated, resp)
}

// updateJob handles PATCH /v1/jobs/{name}. Two-step IDOR-safe
// lookup via resolveJob. nil pointer fields leave the column
// untouched. PATCH is the only path that lets a customer set
// status='paused' (soft-disable without losing the job).
func (s *server) updateJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	var req api.UpdateJobRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	j, ok, err := s.resolveJob(r.Context(), name, acct)
	if err != nil {
		s.log.Error("update job: resolve failed", "name", name, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not update job"))
		return
	}
	if !ok {
		s.notFound(w, "no such job")
		return
	}
	if j.Kind == state.JobKindImageRun {
		api.WriteProblem(w, api.ErrImageRunManaged(j.Name))
		return
	}
	// Re-clamp RAM / task_timeout / parallelism / retry against
	// the plan caps so a downgrade + PATCH can't escalate a
	// job's resource footprint above the current plan's
	// ceiling. JobUpdate is the only path through which a
	// customer can raise a field above the previous value.
	idx := acct.Plan.PlanIndex()
	if req.ImageRef != nil {
		if prob := validateJobImageDigest(*req.ImageRef); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if req.RAMMB != nil {
		if prob := api.ValidateJobRAMMB(*req.RAMMB); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if cap := api.JobRAMMB[idx]; *req.RAMMB > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "ram_mb", cap, *req.RAMMB))
			return
		}
	}
	if req.TaskTimeoutSec != nil {
		if *req.TaskTimeoutSec <= 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid task_timeout_s", "task_timeout_s must be positive"))
			return
		}
		if cap := api.JobTaskTimeoutSec[idx]; *req.TaskTimeoutSec > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "task_timeout_s", cap, *req.TaskTimeoutSec))
			return
		}
	}
	if req.MaxParallelism != nil {
		if *req.MaxParallelism <= 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid max_parallelism", "max_parallelism must be positive"))
			return
		}
		if cap := api.JobMaxParallelismPerRun[idx]; *req.MaxParallelism > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "max_parallelism", cap, *req.MaxParallelism))
			return
		}
	}
	if req.RetryMax != nil {
		if *req.RetryMax < 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid retry_max", "retry_max must be non-negative"))
			return
		}
		if cap := api.JobMaxRetries[idx]; *req.RetryMax > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "retry_max", cap, *req.RetryMax))
			return
		}
	}
	if req.Status != nil {
		if *req.Status != "active" && *req.Status != "paused" {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid status", "status must be 'active' or 'paused' (use DELETE for soft-delete)"))
			return
		}
	}
	var schedulePatch, timezonePatch *string
	if req.Schedule != nil {
		scheduleValue := strings.TrimSpace(*req.Schedule)
		if scheduleValue == "" {
			if req.Timezone != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Timezone without schedule", "timezone cannot be changed while removing the schedule"))
				return
			}
			schedulePatch = &scheduleValue
		} else {
			timezoneValue := j.CronTimezone
			if req.Timezone != nil {
				timezoneValue = *req.Timezone
			}
			normalizedTimezone, timezoneErr := cronexpr.NormalizeTimezone(timezoneValue)
			if timezoneErr != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid timezone", "timezone must be a valid IANA location"))
				return
			}
			if _, scheduleErr := cronexpr.Parse(scheduleValue, normalizedTimezone); scheduleErr != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid schedule", "schedule must be a valid five-field cron expression"))
				return
			}
			schedulePatch = &scheduleValue
			timezonePatch = &normalizedTimezone
		}
	} else if req.Timezone != nil {
		if j.CronSchedule == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Timezone without schedule", "timezone can only be set for a recurring job"))
			return
		}
		normalizedTimezone, timezoneErr := cronexpr.NormalizeTimezone(*req.Timezone)
		if timezoneErr != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid timezone", "timezone must be a valid IANA location"))
			return
		}
		if _, scheduleErr := cronexpr.Parse(j.CronSchedule, normalizedTimezone); scheduleErr != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid schedule", "schedule must be a valid five-field cron expression"))
			return
		}
		timezonePatch = &normalizedTimezone
	}
	if prob := api.ValidateArgvNUL("command", req.Command); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var envOverrides json.RawMessage
	if req.EnvOverrides != nil {
		var prob *api.Problem
		if envOverrides, prob = encodeEnvOverrides(req.EnvOverrides); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := validateWorkPolicies(req.SchedulePolicy, req.FailureRules); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	prefixPatch, ok := s.prepareJobInputPrefix(w, r, acct, req.InputPrefix, req.ClearInputPrefix, req.ResetCheckpoint)
	if !ok {
		return
	}
	if prefixPatch.spec != nil && s.jobScheduleBound(r.Context(), acct.ID, j.ID) {
		api.WriteProblem(w, errJobPrefixExclusive())
		return
	}
	var updated state.Job
	if jobUpdateOnlyPrefix(req) {
		// A prefix change leaves the job row alone, so it is allowed while
		// runs are active: runs already accepted keep the spec they listed.
		updated = j
	} else if schedulePatch != nil || timezonePatch != nil || req.SchedulePolicy != nil || req.FailureRules != nil {
		updater, ok := s.store.(state.JobScheduleUpdateStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("scheduled job updates are unavailable"))
			return
		}
		updated, err = updater.JobUpdateWithSchedule(r.Context(), j.ID, req.Command, req.ImageRef,
			req.RAMMB, req.TaskTimeoutSec, req.MaxParallelism, req.RetryMax,
			envOverrides, req.Status, schedulePatch, timezonePatch, state.JobPolicyOptions{SchedulePolicy: req.SchedulePolicy, FailureRules: req.FailureRules})
	} else {
		updated, err = s.store.JobUpdate(r.Context(), j.ID, req.Command, req.ImageRef,
			req.RAMMB, req.TaskTimeoutSec, req.MaxParallelism, req.RetryMax,
			envOverrides, req.Status)
	}
	if err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Job has active runs", "wait for active runs to finish or cancel them before updating this job"))
			return
		}
		s.log.Error("update job failed", "job", j.ID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not update job"))
		return
	}
	s.audit.Emit(r.Context(), "job.updated", &acct.ID, map[string]any{
		"job_id": updated.ID,
		"name":   updated.Name,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"updated","job_id":"%s","account_id":"%s"}`, updated.ID, acct.ID))
	if prob := s.storeJobInputPrefix(r.Context(), acct, updated.ID, prefixPatch); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	resp := jobResponse(updated)
	s.jobInputPrefixResponse(r.Context(), acct, &resp)
	writeJSON(w, http.StatusOK, resp)
}

// deleteJob handles DELETE /v1/jobs/{name}. Soft-delete via
// JobSoftDelete (status='active'|'paused' → status='deleted').
// Returns 409 CodeJobHasLiveInstances when at least one
// kind='job_task' AND status NOT IN ('parked','destroyed')
// instance still references the job (the helper enforces this
// atomically; the handler surfaces the conflict).
func (s *server) deleteJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	j, ok, err := s.resolveJob(r.Context(), name, acct)
	if err != nil {
		s.log.Error("delete job: resolve failed", "name", name, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not delete job"))
		return
	}
	if !ok {
		s.notFound(w, "no such job")
		return
	}
	deleted, hasLiveInstances, err := s.store.JobSoftDelete(r.Context(), j.ID)
	if err != nil {
		s.log.Error("delete job failed", "job", j.ID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not delete job"))
		return
	}
	if hasLiveInstances {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeJobHasLiveInstances,
			"Job has active work",
			fmt.Sprintf("job %q has queued or running tasks — cancel/wait before deleting", j.Name)))
		return
	}
	s.audit.Emit(r.Context(), "job.deleted", &acct.ID, map[string]any{
		"job_id": j.ID,
		"name":   j.Name,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"deleted","job_id":"%s","account_id":"%s"}`, j.ID, acct.ID))
	// deleted=true → first time; deleted=false → idempotent
	// re-call on an already-soft-deleted job. The 204
	// status is correct in both cases (REST convention for
	// DELETE on a soft-deleted resource).
	_ = deleted
	w.WriteHeader(http.StatusNoContent)
}

// createJobRun handles POST /v1/jobs/{name}/runs. Atomic fan-out
// via JobRunCreate (10k tasks via generate_series CTE in pgstore;
// equivalent in memstore). Tasks count clamped against
// JobMaxTasksPerRun; per-run overrides (parallelism / retry_max
// / task_timeout_s) inherit from the job when nil.
func (s *server) createJobRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	var req api.CreateJobRunRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if prob := validateWorkPolicies(nil, req.FailureRules); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	j, ok, err := s.resolveJob(r.Context(), name, acct)
	if err != nil {
		s.log.Error("create job run: resolve failed", "name", name, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not create run"))
		return
	}
	if !ok {
		s.notFound(w, "no such job")
		return
	}
	if j.Status == "paused" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Job paused", "job is paused — set status='active' via PATCH to run again"))
		return
	}
	if j.ImageMaterializationStatus == "failed" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Job image unavailable", "update image_ref to retry materialization before creating a run"))
		return
	}
	prefixSpec, prefixRun, ok := s.jobRunPrefix(w, r, acct, j, req)
	if !ok {
		return
	}
	if prefixRun {
		req.Tasks = 1 // the lister sets the real count; the shared checks below need one
	}
	if req.InputManifestURI != "" || req.InputManifestSHA256 != "" {
		if req.InputManifestURI == "" || req.InputManifestSHA256 == "" || len(req.Inputs) != 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid input manifest", "supply both input_manifest_uri and input_manifest_sha256, without inline inputs"))
			return
		}
		if principal, ok := principalFrom(r); ok && principal.Key != nil &&
			!httpkit.APIKeyCarriesScope(*principal.Key, api.ScopeAdmin) &&
			!httpkit.APIKeyCarriesScope(*principal.Key, api.ScopeStorageRead) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeValidation,
				"Storage read scope required", "external input manifests require storage:read"))
			return
		}
		bucket, provider, key, ok := s.loadJobManagedObject(w, r, acct, req.InputManifestURI)
		if !ok {
			return
		}
		reader, ok := provider.(objectstorage.ObjectReader)
		if !ok {
			object.BucketProblem(w, objectstorage.ErrUnsupported)
			return
		}
		req.Inputs, err = readJobInputManifest(r.Context(), reader, bucket.PhysicalName, key, req.InputManifestSHA256)
		if err != nil {
			if errors.Is(err, errJobInputManifestInvalid) {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid input manifest", err.Error()))
			} else {
				object.BucketProblem(w, err)
			}
			return
		}
	}
	inputs := make([]state.JobInput, 0, len(req.Inputs))
	if len(req.Inputs) > 0 {
		if req.Tasks != 0 && req.Tasks != len(req.Inputs) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid tasks", "tasks must equal the number of declared inputs"))
			return
		}
		req.Tasks = len(req.Inputs)
		seen := make(map[string]struct{}, len(req.Inputs))
		for _, input := range req.Inputs {
			if input.ID == "" || len(input.ID) > 128 || !utf8.ValidString(input.ID) || strings.TrimSpace(input.ID) != input.ID || strings.ContainsRune(input.ID, 0) ||
				input.Ref == "" || len(input.Ref) > 2048 || !utf8.ValidString(input.Ref) || strings.ContainsRune(input.Ref, 0) {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid input", "each input needs a nonempty input_id (up to 128 bytes) and input_ref (up to 2048 bytes)"))
				return
			}
			if _, duplicate := seen[input.ID]; duplicate {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Duplicate input_id", "input_id values must be unique within a run"))
				return
			}
			seen[input.ID] = struct{}{}
			inputs = append(inputs, state.JobInput{ID: input.ID, Ref: input.Ref})
		}
	}
	if req.Tasks < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid tasks", "tasks must be >= 1"))
		return
	}
	executionClass := req.ExecutionClass
	if executionClass == "" {
		executionClass = "standard"
	}
	var eligibleAt, latestStartAt *time.Time
	if executionClass == "flexible" {
		now := time.Now().UTC()
		eligible := now
		if req.EligibleAt != nil && req.EligibleAt.After(now) {
			eligible = req.EligibleAt.UTC()
		}
		if req.LatestStartAt == nil || !req.LatestStartAt.After(eligible) || req.LatestStartAt.Sub(eligible) > 24*time.Hour {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid flexible window", "latest_start_at must be after eligible_at and within 24 hours"))
			return
		}
		latest := req.LatestStartAt.UTC()
		eligibleAt, latestStartAt = &eligible, &latest
	} else if executionClass != "standard" || req.EligibleAt != nil || req.LatestStartAt != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid execution class", "standard runs cannot specify a start window"))
		return
	}
	failurePolicy := req.FailurePolicy
	if failurePolicy == "" {
		failurePolicy = "continue"
	}
	if failurePolicy != "continue" && failurePolicy != "fail_fast" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid failure policy", "failure_policy must be continue or fail_fast"))
		return
	}
	idx := acct.Plan.PlanIndex()
	if cap := api.JobMaxTasksPerRun[idx]; req.Tasks > cap {
		api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "tasks_per_run", cap, req.Tasks))
		return
	}
	// Per-run overrides inherit from the job when nil; a
	// non-nil override is clamped against the plan cap so a
	// single PATCH can't escalate above the plan ceiling.
	if req.Parallelism != nil {
		if *req.Parallelism <= 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid max_parallelism", "parallelism must be positive"))
			return
		}
		if cap := api.JobMaxParallelismPerRun[idx]; *req.Parallelism > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "max_parallelism", cap, *req.Parallelism))
			return
		}
	}
	if req.TaskTimeoutSec != nil {
		if *req.TaskTimeoutSec <= 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid task_timeout_s", "task_timeout_s must be positive"))
			return
		}
		if cap := api.JobTaskTimeoutSec[idx]; *req.TaskTimeoutSec > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "task_timeout_s", cap, *req.TaskTimeoutSec))
			return
		}
	}
	if req.RetryMax != nil {
		if *req.RetryMax < 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid retry_max", "retry_max must be non-negative"))
			return
		}
		if cap := api.JobMaxRetries[idx]; *req.RetryMax > cap {
			api.WriteProblem(w, api.ErrJobQuota(acct.Plan, "retry_max", cap, *req.RetryMax))
			return
		}
	}
	if req.Arguments != nil {
		if len(j.Command) == 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid arguments", "job command must have an executable to override arguments"))
			return
		}
		if len(*req.Arguments)+1 > 64 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid arguments", "command may contain at most 64 entries"))
			return
		}
		for _, arg := range *req.Arguments {
			if strings.ContainsRune(arg, 0) {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid arguments", "arguments cannot contain a NUL byte"))
				return
			}
		}
	}
	// Tasks are queued work, not live concurrency. A run may contain more
	// tasks than the account can execute at once; the atomic dispatch claim
	// enforces both the per-run parallelism and account live-instance cap.
	limits, _ := api.LimitsFor(acct.Plan)
	if len(req.EnvOverrides) > limits.EnvVarsMax {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid env_overrides", "too many per-run environment variables"))
		return
	}
	for key, value := range req.EnvOverrides {
		if prob := api.ValidateEnvKey(key); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if strings.HasPrefix(key, "GREGALE_") || !utf8.ValidString(value) || strings.ContainsRune(value, 0) || len(value) > limits.EnvValueMaxBytes {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid env_overrides", "run environment variables must use customer keys and fit the plan value limit"))
			return
		}
	}
	envOverrides, prob := encodeEnvOverrides(req.EnvOverrides)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// Store the fully resolved request so the scheduler never has to fetch an
	// input manifest again after the operation has been durably accepted.
	req.ExecutionClass = executionClass
	req.FailurePolicy = failurePolicy
	req.EligibleAt = eligibleAt
	req.LatestStartAt = latestStartAt
	if prefixRun {
		if _, managed := r.Context().Value(exclusiveJobSubmissionKey{}).(exclusiveJobSubmission); managed {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeJobPrefixInvalid, "Invalid input_prefix",
				"prefix runs cannot be submitted as exclusive operations"))
			return
		}
		s.acceptJobPrefixRun(w, r, acct, j, req, prefixSpec)
		return
	}
	if submission, managed := r.Context().Value(exclusiveJobSubmissionKey{}).(exclusiveJobSubmission); managed {
		limits, _ := api.LimitsFor(acct.Plan)
		if !limits.AsyncInvokeAllowed {
			api.WriteProblem(w, api.ErrPlanFeatureGated("exclusive_operations", acct.Plan))
			return
		}
		owners, ok := s.store.(state.ExclusiveWorkStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("managed operation store unavailable"))
			return
		}
		work, err := json.Marshal(struct {
			Kind string                  `json:"kind"`
			Run  api.CreateJobRunRequest `json:"run"`
		}{Kind: "job_run", Run: req})
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("encode managed Job run"))
			return
		}
		op, joined, err := owners.AdmitExclusiveOperation(r.Context(), state.ExclusiveAdmission{
			AccountID: acct.ID, JobID: j.ID, PolicyName: submission.policy,
			Key: submission.key, Request: work, EquivalenceKey: submission.equivalenceKey,
			IdempotencyKey: r.Header.Get("Idempotency-Key"),
		})
		s.observeExclusiveAdmission("manual_job", err, joined, op.Replayed)
		if err != nil {
			writeExclusiveError(w, err)
			return
		}
		s.audit.Emit(r.Context(), "job.operation.accepted", &acct.ID, map[string]any{
			"job_id": j.ID, "operation_id": op.ID, "joined": joined,
		})
		writeJSON(w, http.StatusAccepted, api.ExclusiveOperationAccepted{ID: op.ID, Joined: joined, StatusURL: "/v1/operations/" + op.ID})
		return
	}
	run, _, err := s.store.JobRunCreate(r.Context(), j.ID, acct.ID, "manual",
		req.Parallelism, req.RetryMax, req.TaskTimeoutSec, envOverrides, req.Tasks,
		state.JobRunOptions{FailureRules: req.FailureRules, CommandArgs: req.Arguments, Inputs: inputs,
			InputManifestURI: req.InputManifestURI, InputManifestSHA256: req.InputManifestSHA256,
			ExecutionClass: executionClass, EligibleAt: eligibleAt, LatestStartAt: latestStartAt,
			FailurePolicy: failurePolicy})
	if err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Job image unavailable", "update image_ref to retry materialization before creating a run"))
			return
		}
		if problem := trafficproblem.JobVolume(err); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		s.log.Error("create job run failed", "job", j.ID, "account", acct.ID, "err", logsanitize.FieldAny(err))
		api.WriteProblem(w, api.ErrCapacity("could not create run"))
		return
	}
	s.audit.Emit(r.Context(), "job.run.created", &acct.ID, map[string]any{
		"job_id": j.ID,
		"run_id": run.ID,
		"tasks":  run.Tasks,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"run_created","job_id":"%s","run_id":"%s","account_id":"%s"}`, j.ID, run.ID, acct.ID))
	writeJSON(w, http.StatusCreated, jobRunResponse(run, j))
}

// cancelJobRun handles POST /v1/jobs/{name}/runs/{id}/cancel.
// Two-step resolveJobRun → JobRunCancel. Returns the post-cancel
// run aggregate (jobRunResponse) plus the cancelled_at timestamp
// so the dashboard can re-render without a separate GET.
func (s *server) cancelJobRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	if s.cancelJobPrefixListing(w, r, acct, runID) {
		return
	}
	j, run, ok, err := s.resolveJobRun(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("cancel job run: resolve failed", "id", runID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not cancel run"))
		return
	}
	if !ok {
		s.notFound(w, "no such run")
		return
	}
	cancelled, err := s.store.JobRunCancel(r.Context(), run.ID)
	if err != nil {
		s.log.Error("cancel job run failed", "run", run.ID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not cancel run"))
		return
	}
	s.audit.Emit(r.Context(), "job.run.cancelled", &acct.ID, map[string]any{
		"job_id": j.ID,
		"run_id": cancelled.ID,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"run_cancelled","job_id":"%s","run_id":"%s","account_id":"%s"}`, j.ID, cancelled.ID, acct.ID))
	cancelledAt := time.Now().UTC().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, api.JobRunCancelledResponse{
		Run:         jobRunResponse(cancelled, j),
		CancelledAt: cancelledAt,
	})
}

// retryJobTask handles POST /v1/jobs/{name}/runs/{id}/tasks/{idx}/retry.
// Explicit retry is allowed for failed, timeout, OOM, and cancelled tasks
// while the task's configured retry budget remains. The task is re-queued
// with the same capped backoff used by schedd's automatic retry path.
func (s *server) retryJobTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runID := r.PathValue("id")
	taskIdx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || taskIdx < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid task_index", "task_index must be a non-negative integer"))
		return
	}
	if !acct.Plan.JobsAllowed() {
		api.WriteProblem(w, api.ErrPlanJobsNotAllowed(acct.Plan))
		return
	}
	job, run, ok, err := s.resolveJobRun(r.Context(), runID, acct)
	if err != nil {
		s.log.Error("retry job task: resolve failed", "id", runID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not retry task"))
		return
	}
	if !ok {
		s.notFound(w, "no such run")
		return
	}
	task, err := s.store.JobTaskGet(r.Context(), runID, taskIdx)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrJobTaskNotFound(runID, strconv.Itoa(taskIdx)))
			return
		}
		s.log.Error("retry job task: lookup failed", "run", runID, "task", taskIdx, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not retry task"))
		return
	}
	if task.Status != "failed" && task.Status != "timeout" && task.Status != "oom" && task.Status != "cancelled" {
		api.WriteProblem(w, api.ErrJobTaskNotRetriable(runID, strconv.Itoa(taskIdx), task.Status))
		return
	}
	if run.ImageStorageKeySnapshot != "" && (job.ImageMaterializationStatus != "ready" ||
		job.ImageStorageKey != run.ImageStorageKeySnapshot) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Run image changed", "create a linked replay after the image is ready"))
		return
	}
	retryMax := job.RetryMax
	if run.RetryMax != nil {
		retryMax = *run.RetryMax
	}
	if task.Attempt > retryMax {
		api.WriteProblem(w, api.ErrJobTaskMaxRetriesReached(runID, strconv.Itoa(taskIdx), task.Attempt, retryMax))
		return
	}
	now := time.Now().UTC()
	nextAttemptAt := now.Add(api.JobRetryDelay(task.Attempt))
	if run.ExecutionClass == "flexible" && (run.LatestStartAt == nil || !nextAttemptAt.Before(*run.LatestStartAt)) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Flexible start window expired", "retry this input in a new run with a new start window"))
		return
	}
	if err := s.store.JobTaskRetry(r.Context(), runID, taskIdx, nextAttemptAt); err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrJobTaskNotRetriable(runID, strconv.Itoa(taskIdx), task.Status))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrJobTaskNotFound(runID, strconv.Itoa(taskIdx)))
			return
		}
		s.log.Error("retry job task: store update failed", "run", runID, "task", taskIdx, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not retry task"))
		return
	}
	if run.DeadLetterCount > 0 {
		if err := s.store.JobRunReopenDeadLetter(r.Context(), runID); err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.Error("retry job task: reopen run failed", "run", runID, "task", taskIdx, "err", err)
		}
	}
	refreshedRun, err := s.store.JobRunRecompute(r.Context(), runID)
	if err != nil {
		s.log.Error("retry job task: recompute run failed", "run", runID, "task", taskIdx, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not retry task"))
		return
	}
	refreshedTask, err := s.store.JobTaskGet(r.Context(), runID, taskIdx)
	if err != nil {
		s.log.Error("retry job task: refreshed task lookup failed", "run", runID, "task", taskIdx, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not retry task"))
		return
	}
	s.audit.Emit(r.Context(), "job.task.retried", &acct.ID, map[string]any{
		"job_id": job.ID, "run_id": runID, "task_index": taskIdx,
		"attempt": refreshedTask.Attempt, "next_attempt_at": nextAttemptAt,
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"task_retried","job_id":"%s","run_id":"%s","task_index":%d,"account_id":"%s"}`, job.ID, runID, taskIdx, acct.ID))
	writeJSON(w, http.StatusOK, api.JobTaskRetryResponse{
		Task:          jobTaskResponse(refreshedTask),
		Run:           jobRunResponse(refreshedRun, job),
		RetriedAt:     now.Format(time.RFC3339),
		NextAttemptAt: nextAttemptAt.Format(time.RFC3339),
	})
}
