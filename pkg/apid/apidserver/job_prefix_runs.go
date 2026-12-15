package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/jobprefix"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Jobs over a bucket prefix (ADR-20261211103408): run creation, run reads
// and the job's stored prefix. The lister and the runtime routes live in
// job_prefix_lister.go and job_prefix_runtime.go.

func (s *server) jobPrefixStore() (state.JobPrefixRunStore, bool) {
	st, ok := s.store.(state.JobPrefixRunStore)
	return st, ok
}

func jobPrefixProblem(status int, code, title, detail string) *api.Problem {
	return api.NewProblem(status, code, title, detail)
}

// jobPrefixAllowed reports whether the caller may use prefix runs.
func (s *server) jobPrefixAllowed(r *http.Request, acct state.Account) *api.Problem {
	if _, ok := s.jobPrefixStore(); !ok || !s.object.ObjectStorageEnabled() ||
		(s.capGate != nil && !s.capGate.Enabled(api.JobPrefixCapability, flagSubject(r, acct))) {
		return jobPrefixProblem(http.StatusForbidden, api.CodeJobPrefixUnavailable, "Prefix runs unavailable",
			"jobs over a bucket prefix are not available to this account (they need the Hobby plan or higher)")
	}
	return nil
}

// authorizeJobPrefixBucket checks the caller may read the prefix's bucket,
// and write it when the spec has an output prefix. It writes the problem.
func (s *server) authorizeJobPrefixBucket(w http.ResponseWriter, r *http.Request, acct state.Account, spec state.JobPrefixSpec) bool {
	st, ok := s.store.(state.ObjectBucketStore)
	if !ok {
		object.BucketProblem(w, objectstorage.ErrUnavailable)
		return false
	}
	bucket, err := st.GetObjectBucket(r.Context(), acct.ID, spec.AppID, spec.BucketID)
	if err != nil {
		object.BucketProblem(w, err)
		return false
	}
	if bucket.State != "ready" {
		object.BucketProblem(w, state.ErrConflict)
		return false
	}
	if !s.object.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionRead) {
		return false
	}
	return spec.OutputPrefix == "" || s.object.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionWrite)
}

// resolveJobPrefixInput validates a prefix from a request and authorizes its
// bucket. It writes the problem and returns false on failure.
func (s *server) resolveJobPrefixInput(w http.ResponseWriter, r *http.Request, acct state.Account, in api.JobPrefixInput, job bool) (state.JobPrefixSpec, bool) {
	if prob := s.jobPrefixAllowed(r, acct); prob != nil {
		api.WriteProblem(w, prob)
		return state.JobPrefixSpec{}, false
	}
	spec, err := jobprefix.Resolve(in, job)
	if err != nil {
		api.WriteProblem(w, jobPrefixProblem(http.StatusBadRequest, api.CodeJobPrefixInvalid, "Invalid input_prefix", err.Error()))
		return state.JobPrefixSpec{}, false
	}
	if !s.authorizeJobPrefixBucket(w, r, acct, spec) {
		return state.JobPrefixSpec{}, false
	}
	return spec, true
}

// jobRunPrefix decides whether a run request is a prefix run: it names a
// prefix, or it names no inputs, manifest or task count and its job stores a
// prefix. ok is false once a problem has been written.
func (s *server) jobRunPrefix(w http.ResponseWriter, r *http.Request, acct state.Account, j state.Job, req api.CreateJobRunRequest) (spec state.JobPrefixSpec, prefixRun, ok bool) {
	if req.InputPrefix != nil {
		if len(req.Inputs) > 0 || req.InputManifestURI != "" || req.InputManifestSHA256 != "" || req.Tasks != 0 {
			api.WriteProblem(w, jobPrefixProblem(http.StatusBadRequest, api.CodeJobPrefixInvalid, "Invalid input_prefix",
				"input_prefix cannot be combined with tasks, inputs or an input manifest"))
			return spec, false, false
		}
		spec, ok = s.resolveJobPrefixInput(w, r, acct, *req.InputPrefix, false)
		return spec, ok, ok
	}
	if len(req.Inputs) > 0 || req.InputManifestURI != "" || req.Tasks != 0 {
		return spec, false, true
	}
	st, has := s.jobPrefixStore()
	if !has {
		return spec, false, true
	}
	stored, err := st.JobInputPrefix(r.Context(), acct.ID, j.ID)
	if errors.Is(err, state.ErrNotFound) {
		return spec, false, true
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the job's input prefix"))
		return spec, false, false
	}
	if prob := s.jobPrefixAllowed(r, acct); prob != nil {
		api.WriteProblem(w, prob)
		return spec, false, false
	}
	spec = stored.Spec
	spec.Incremental = stored.Incremental
	if !s.authorizeJobPrefixBucket(w, r, acct, spec) {
		return spec, false, false
	}
	return spec, true, true
}

// acceptJobPrefixRun records a prefix run for the lister and answers 201
// with the run in status listing.
func (s *server) acceptJobPrefixRun(w http.ResponseWriter, r *http.Request, acct state.Account, j state.Job, req api.CreateJobRunRequest, spec state.JobPrefixSpec) {
	st, _ := s.jobPrefixStore()
	req.InputPrefix, req.Tasks = nil, 0
	request, err := json.Marshal(req)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not record run"))
		return
	}
	listing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: j.ID, AccountID: acct.ID, TriggerKind: "manual", Spec: spec, RunRequest: request}
	if err := st.CreateJobPrefixListing(r.Context(), listing); err != nil {
		s.log.Error("create prefix run failed", "job", j.ID, "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not create run"))
		return
	}
	s.audit.Emit(r.Context(), "job.run.created", &acct.ID, map[string]any{
		"job_id": j.ID, "run_id": listing.RunID, "input_prefix": jobprefix.URI(spec.AppID, spec.BucketID, spec.Prefix),
	})
	_ = s.notif.Notify(r.Context(), db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"run_created","job_id":"%s","run_id":"%s","account_id":"%s"}`, j.ID, listing.RunID, acct.ID))
	listing.Status, listing.CreatedAt = state.JobPrefixListingListing, time.Now().UTC()
	writeJSON(w, http.StatusCreated, jobPrefixListingRunResponse(listing, j))
}

// jobRunInputListing is a listing's wire report.
func jobRunInputListing(l state.JobPrefixListing) *api.JobRunInputListing {
	return &api.JobRunInputListing{
		URI: jobprefix.URI(l.Spec.AppID, l.Spec.BucketID, l.Spec.Prefix), Status: l.Status, Listed: l.ListedCount,
		Selected: l.SelectedCount, SkippedExisting: l.SkippedExisting, Tasks: l.Tasks, PerTask: l.Spec.PerTask,
		Versioned: l.Versioned, Incremental: l.Spec.Incremental, ListedAt: l.ListedAt, ErrorCode: l.ErrorCode, ErrorDetail: l.ErrorDetail,
	}
}

// jobPrefixListingRunResponse projects a prefix run whose job run does not
// exist (yet, or ever): listing, failed, cancelled, or empty (succeeded with
// no tasks).
func jobPrefixListingRunResponse(l state.JobPrefixListing, j state.Job) api.JobRunResponse {
	// A run still listing reports queued: aggregate_status keeps the values
	// released clients know, and input_listing.status says it is listing.
	status := "queued"
	switch l.Status {
	case state.JobPrefixListingEmpty:
		status = "succeeded"
	case state.JobPrefixListingFailed:
		status = "failed"
	case state.JobPrefixListingCancelled:
		status = "cancelled"
	}
	resp := api.JobRunResponse{ID: l.RunID, JobID: l.JobID, AccountID: l.AccountID, TriggerKind: l.TriggerKind,
		AggregateStatus: status, ExecutionClass: "standard", FailurePolicy: "continue", Parallelism: j.MaxParallelism,
		RetryMax: j.RetryMax, TaskTimeoutSec: j.TaskTimeoutS, CreatedAt: l.CreatedAt.UTC().Format(time.RFC3339), InputListing: jobRunInputListing(l)}
	if l.FinishedAt != nil {
		resp.FinishedAt = l.FinishedAt.UTC().Format(time.RFC3339)
	}
	return resp
}

// decorateJobRunListing adds a listed prefix run's report to its run.
func (s *server) decorateJobRunListing(ctx context.Context, acct state.Account, resp *api.JobRunResponse) {
	if st, ok := s.jobPrefixStore(); ok {
		if l, err := st.JobPrefixListing(ctx, acct.ID, resp.ID); err == nil {
			resp.InputListing = jobRunInputListing(l)
		}
	}
}

// jobPrefixListingRead answers GET for a prefix run that has no job run.
func (s *server) jobPrefixListingRead(w http.ResponseWriter, r *http.Request, acct state.Account, runID string) bool {
	st, ok := s.jobPrefixStore()
	if !ok {
		return false
	}
	l, err := st.JobPrefixListing(r.Context(), acct.ID, runID)
	if err != nil {
		return false
	}
	j, err := s.store.JobGetByID(r.Context(), l.JobID)
	if err != nil || j.AccountID != acct.ID || (r.PathValue("name") != "" && j.Name != r.PathValue("name")) {
		return false
	}
	writeJSON(w, http.StatusOK, jobPrefixListingRunResponse(l, j))
	return true
}

// mergeJobPrefixListings decorates listed runs and, on the first page,
// merges in prefix runs without a job run (still listing, failed,
// cancelled or empty) by creation time. The page stays at limit: a listing
// older than the page's oldest run is left out of a full page, and kept is
// how many of runs the page shows, so the next page's offset (which counts
// runs only) starts after them. At least one run stays on a full page so
// paging always moves on.
func (s *server) mergeJobPrefixListings(ctx context.Context, acct state.Account, job state.Job, offset, limit int, runs []api.JobRunResponse) (merged []api.JobRunResponse, kept int) {
	st, ok := s.jobPrefixStore()
	if !ok {
		return runs, len(runs)
	}
	listings, err := st.JobPrefixListingsForJob(ctx, acct.ID, job.ID, 100)
	if err != nil || len(listings) == 0 {
		return runs, len(runs)
	}
	byRun := make(map[string]state.JobPrefixListing, len(listings))
	for _, l := range listings {
		byRun[l.RunID] = l
	}
	for i := range runs {
		if l, ok := byRun[runs[i].ID]; ok {
			runs[i].InputListing = jobRunInputListing(l)
			delete(byRun, runs[i].ID)
		}
	}
	if offset > 0 {
		return runs, len(runs)
	}
	full := len(runs) >= limit
	var oldest time.Time
	if full && len(runs) > 0 {
		oldest = jobRunCreatedAt(runs[len(runs)-1])
	}
	var pending []api.JobRunResponse
	for _, l := range listings {
		if _, unlisted := byRun[l.RunID]; !unlisted || l.Status == state.JobPrefixListingListed {
			continue
		}
		if full && l.CreatedAt.Before(oldest) {
			continue
		}
		pending = append(pending, jobPrefixListingRunResponse(l, job))
	}
	if len(pending) == 0 {
		return runs, len(runs)
	}
	merged = append(pending, runs...)
	sort.SliceStable(merged, func(a, b int) bool { return jobRunCreatedAt(merged[a]).After(jobRunCreatedAt(merged[b])) })
	maxPending := limit
	if len(runs) > 0 {
		maxPending = max(limit-1, 0)
	}
	out := make([]api.JobRunResponse, 0, limit)
	shown := 0
	for _, run := range merged {
		if len(out) == limit {
			break
		}
		if _, isListing := byRun[run.ID]; isListing {
			if shown == maxPending {
				continue
			}
			shown++
		} else {
			kept++
		}
		out = append(out, run)
	}
	return out, kept
}

func jobRunCreatedAt(run api.JobRunResponse) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, run.CreatedAt)
	return t
}

// cancelJobPrefixListing cancels a prefix run that is still listing.
func (s *server) cancelJobPrefixListing(w http.ResponseWriter, r *http.Request, acct state.Account, runID string) bool {
	st, ok := s.jobPrefixStore()
	if !ok {
		return false
	}
	l, err := st.JobPrefixListing(r.Context(), acct.ID, runID)
	if err != nil {
		return false
	}
	j, err := s.store.JobGetByID(r.Context(), l.JobID)
	if err != nil || j.AccountID != acct.ID {
		return false
	}
	if _, err := st.CancelJobPrefixListing(r.Context(), acct.ID, runID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not cancel run"))
		return true
	}
	if l, err = st.JobPrefixListing(r.Context(), acct.ID, runID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not cancel run"))
		return true
	}
	if l.Status == state.JobPrefixListingListed {
		return false // the run exists now; the caller cancels it
	}
	if _, err := s.store.JobRunGetByID(r.Context(), runID); err == nil {
		// The lister created the run but had not marked the listing listed:
		// the listing is cancelled now, and the caller cancels the run.
		return false
	}
	if l.Status == state.JobPrefixListingCancelled && l.ScheduledFor != nil {
		if err := st.RecordJobPrefixOccurrence(r.Context(), state.JobPrefixOccurrence{Listing: l, Policy: j.SchedulePolicy,
			Status: "cancelled", Reason: "the run was cancelled while its prefix was listing"}); err != nil {
			s.log.Error("record cancelled prefix occurrence failed", "run", runID, "err", err)
		}
	}
	s.audit.Emit(r.Context(), "job.run.cancelled", &acct.ID, map[string]any{"job_id": j.ID, "run_id": runID})
	writeJSON(w, http.StatusOK, api.JobRunCancelledResponse{Run: jobPrefixListingRunResponse(l, j), CancelledAt: time.Now().UTC().Format(time.RFC3339)})
	return true
}

// allowJobPrefixReplay checks a replay of runID when it is a prefix run
// (ADR-20261211103408 amendment 2): the capability must be on, the caller must
// still reach the listing's bucket, and the listing must have finished
// listed, so the replay has the source's objects to copy. It writes the
// problem and returns false on refusal; other runs pass.
func (s *server) allowJobPrefixReplay(w http.ResponseWriter, r *http.Request, acct state.Account, runID string) bool {
	st, ok := s.jobPrefixStore()
	if !ok {
		return true
	}
	l, err := st.JobPrefixListing(r.Context(), acct.ID, runID)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrInvalidArgument) {
		return true
	}
	if err != nil {
		s.log.Error("replay failed run: prefix listing lookup failed", "run", runID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not replay run"))
		return false
	}
	if prob := s.jobPrefixAllowed(r, acct); prob != nil {
		api.WriteProblem(w, prob)
		return false
	}
	if l.Status != state.JobPrefixListingListed {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeJobPrefixReplayUnsupported, "Replay unsupported",
			"this prefix run's listing did not finish, so it has no inputs to replay; start a new run over the prefix"))
		return false
	}
	// The replay doesn't list, so the lister's object cap is checked here,
	// against the source's selection, as tasks_per_run is for any replay.
	if limit := api.JobPrefixMaxObjectsPerRun[acct.Plan.PlanIndex()]; l.SelectedCount > limit {
		api.WriteProblem(w, jobPrefixProblem(http.StatusForbidden, api.CodeJobPrefixTooLarge, "Run exceeds current plan",
			fmt.Sprintf("this prefix run selected %d objects; the %s plan allows %d per run. Start a new run over a narrower prefix.",
				l.SelectedCount, acct.Plan, limit)).WithLimit(int64(limit), int64(l.SelectedCount)))
		return false
	}
	return s.authorizeJobPrefixBucket(w, r, acct, l.Spec)
}

// jobPrefixPatch is a validated change to a job's stored prefix.
type jobPrefixPatch struct {
	spec  *state.JobPrefixSpec
	clear bool
	reset bool
}

func (p jobPrefixPatch) empty() bool { return p.spec == nil && !p.clear && !p.reset }

// prepareJobInputPrefix validates a job create or update's prefix fields
// before anything is written. It writes the problem and returns false.
func (s *server) prepareJobInputPrefix(w http.ResponseWriter, r *http.Request, acct state.Account, in *api.JobPrefixInput, clear, reset bool) (jobPrefixPatch, bool) {
	p := jobPrefixPatch{clear: clear, reset: reset}
	if p.empty() && in == nil {
		return p, true
	}
	if clear && (in != nil || reset) {
		api.WriteProblem(w, jobPrefixProblem(http.StatusBadRequest, api.CodeJobPrefixInvalid, "Invalid input_prefix",
			"clear_input_prefix cannot be combined with input_prefix or reset_checkpoint"))
		return p, false
	}
	if _, ok := s.jobPrefixStore(); !ok {
		api.WriteProblem(w, jobPrefixProblem(http.StatusForbidden, api.CodeJobPrefixUnavailable, "Prefix runs unavailable", "this server cannot store prefixes"))
		return p, false
	}
	if in != nil {
		spec, ok := s.resolveJobPrefixInput(w, r, acct, *in, true)
		if !ok {
			return p, false
		}
		spec.Incremental = in.Incremental
		p.spec = &spec
	}
	return p, true
}

// storeJobInputPrefix applies a prepared change.
func (s *server) storeJobInputPrefix(ctx context.Context, acct state.Account, jobID string, p jobPrefixPatch) *api.Problem {
	if p.empty() {
		return nil
	}
	st, _ := s.jobPrefixStore()
	var err error
	switch {
	case p.clear:
		err = st.DeleteJobInputPrefix(ctx, acct.ID, jobID)
		if errors.Is(err, state.ErrNotFound) {
			err = nil
		}
	case p.spec != nil:
		err = st.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: jobID, AccountID: acct.ID, Spec: *p.spec, Incremental: p.spec.Incremental})
	}
	if err == nil && p.reset {
		err = st.ResetJobPrefixCheckpoint(ctx, acct.ID, jobID)
		if errors.Is(err, state.ErrNotFound) {
			return jobPrefixProblem(http.StatusBadRequest, api.CodeJobPrefixInvalid, "No input prefix", "the job has no stored input prefix to reset")
		}
	}
	if err != nil {
		s.log.Error("store job input prefix failed", "job", jobID, "account", acct.ID, "err", err)
		return api.ErrCapacity("could not store the job's input prefix")
	}
	return nil
}

// jobUpdateOnlyPrefix reports whether a job update changes only the stored
// prefix or its checkpoint.
func jobUpdateOnlyPrefix(req api.UpdateJobRequest) bool {
	return (req.InputPrefix != nil || req.ClearInputPrefix || req.ResetCheckpoint) &&
		req.SchedulePolicy == nil && req.FailureRules == nil && req.ImageRef == nil && req.Command == nil &&
		req.EnvOverrides == nil && req.RAMMB == nil && req.TaskTimeoutSec == nil && req.MaxParallelism == nil &&
		req.RetryMax == nil && req.Status == nil && req.Schedule == nil && req.Timezone == nil
}

// jobInputPrefixResponse adds a job's stored prefix to its response.
func (s *server) jobInputPrefixResponse(ctx context.Context, acct state.Account, resp *api.JobResponse) {
	st, ok := s.jobPrefixStore()
	if !ok {
		return
	}
	if p, err := st.JobInputPrefix(ctx, acct.ID, resp.ID); err == nil {
		in := jobprefix.Input(p.Spec, p.Incremental)
		resp.InputPrefix = &in
	}
}

// jobPrefixSubject is the flag subject of background work for an account.
func jobPrefixSubject(acct state.Account) platformflags.Subject {
	return platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}
}

// jobScheduleBound reports whether the job's schedule is bound to an
// exclusive operation policy. Such a job's cron runs go through the policy
// as one-task submissions, which cannot list a prefix, so a bound job
// cannot store one (and a job with a stored prefix cannot be bound).
func (s *server) jobScheduleBound(ctx context.Context, accountID, jobID string) bool {
	bindings, ok := s.store.(state.ExclusiveTriggerBindingStore)
	if !ok {
		return false
	}
	_, err := bindings.ExclusiveTriggerBinding(ctx, accountID, "job_schedule", jobID)
	return err == nil
}

// jobHasStoredPrefix reports whether the job stores an input prefix.
func (s *server) jobHasStoredPrefix(ctx context.Context, accountID, jobID string) bool {
	st, ok := s.jobPrefixStore()
	if !ok {
		return false
	}
	_, err := st.JobInputPrefix(ctx, accountID, jobID)
	return err == nil
}

func errJobPrefixExclusive() *api.Problem {
	return jobPrefixProblem(http.StatusConflict, api.CodeJobPrefixInvalid, "Prefix jobs cannot be exclusive",
		"a job whose schedule is bound to an exclusive operation policy cannot store an input prefix; remove one of the two")
}
