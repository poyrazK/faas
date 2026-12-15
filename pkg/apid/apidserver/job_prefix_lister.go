package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/jobprefix"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// The prefix lister (ADR-20261211103408 §2) turns a listing row into a job
// run: it lists the bucket, records the selected objects, then creates the
// run under the reserved ID. The lister renews its lease for every page and
// every object write checks it, so only one lister writes a listing; every
// step is idempotent, so a listing whose lister stopped is listed again by
// the next claim.

const (
	jobPrefixListLease    = 10 * time.Minute
	jobPrefixListTick     = 2 * time.Second
	jobPrefixListPerTick  = 8
	jobPrefixMaxAttempts  = 5
	jobPrefixObjectsBatch = 1000
	jobPrefixPageSize     = 1000
)

// errJobPrefixTerminal marks a failure that a retry cannot fix. platform
// marks one the platform caused, not the customer's job, bucket or plan:
// it counts as failed, not refused, in apid_job_prefix_listings_total.
type errJobPrefixTerminal struct {
	code, detail string
	platform     bool
}

func (e errJobPrefixTerminal) Error() string { return e.code + ": " + e.detail }

func jobPrefixTerminal(code, detail string) error {
	return errJobPrefixTerminal{code: code, detail: detail}
}

func jobPrefixPlatformFailure(code, detail string) error {
	return errJobPrefixTerminal{code: code, detail: detail, platform: true}
}

// runJobPrefixLister claims and lists prefix runs until ctx ends.
func (s *server) runJobPrefixLister(ctx context.Context) {
	st, ok := s.jobPrefixStore()
	if !ok {
		return
	}
	tick := time.NewTicker(jobPrefixListTick)
	defer tick.Stop()
	for {
		for i := 0; i < jobPrefixListPerTick; i++ {
			if !s.listOneJobPrefix(ctx, st) {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// listOneJobPrefix lists one claimed listing; false when none was due.
func (s *server) listOneJobPrefix(ctx context.Context, st state.JobPrefixRunStore) bool {
	l, ok, err := st.ClaimJobPrefixListing(ctx, jobPrefixListLease)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("claim prefix listing failed", "err", err)
		}
		return false
	}
	if !ok {
		return false
	}
	if l.Attempts > jobPrefixMaxAttempts {
		// Each claim after a lapsed lease counts: a listing whose lister
		// keeps stopping mid-way fails instead of being claimed forever.
		s.countJobPrefixFailure(s.failJobPrefixListing(ctx, st, l, api.CodeJobPrefixListingFailed, "listing the bucket kept stopping before it finished; retry the run"), "failed")
		return true
	}
	claimed := time.Now()
	hold := &jobPrefixHold{}
	empty, err := s.listJobPrefix(context.WithValue(ctx, jobPrefixHoldKey{}, hold), st, l)
	var terminal errJobPrefixTerminal
	switch {
	case err == nil && empty:
		s.jobPrefixMetrics.listing("empty", time.Since(claimed))
	case err == nil:
		s.jobPrefixMetrics.listing("listed", time.Since(claimed))
	case ctx.Err() != nil:
		// apid is stopping: the lease lapses and another apid lists it. Not
		// a listing failure, so not counted.
	case errors.Is(err, jobprefix.ErrCancelled) && hold.err != nil:
		// This apid could not renew its lease: the lease lapses and a later
		// claim retries the listing.
		s.jobPrefixMetrics.listing("retrying", 0)
	case errors.Is(err, jobprefix.ErrCancelled), errors.Is(err, state.ErrConflict):
		// The lease is gone: the customer cancelled the listing, or another
		// apid took it over and counts its result.
		s.jobPrefixMetrics.listing(s.jobPrefixStopResult(ctx, st, l, "lease_lost"), 0)
	case errors.As(err, &terminal):
		result := "refused"
		if terminal.platform {
			result = "failed"
		}
		s.countJobPrefixFailure(s.failJobPrefixListing(ctx, st, l, terminal.code, terminal.detail), result)
	case l.Attempts >= jobPrefixMaxAttempts:
		s.countJobPrefixFailure(s.failJobPrefixListing(ctx, st, l, api.CodeJobPrefixListingFailed, "listing the bucket kept failing; retry the run"), "failed")
	default:
		backoff := time.Duration(1<<min(l.Attempts, 6)) * 5 * time.Second
		rerr := st.RetryJobPrefixListing(ctx, l.RunID, l.LeaseToken, time.Now().Add(backoff), err.Error())
		if rerr != nil && !errors.Is(rerr, state.ErrConflict) {
			s.log.Error("retry prefix listing failed", "run", l.RunID, "err", rerr)
		}
		if errors.Is(rerr, state.ErrConflict) {
			// the lease is gone: cancelled, or another apid counts it
			s.jobPrefixMetrics.listing(s.jobPrefixStopResult(ctx, st, l, "lease_lost"), 0)
		} else {
			s.jobPrefixMetrics.listing("retrying", 0)
		}
	}
	if err != nil && !errors.Is(err, jobprefix.ErrCancelled) {
		s.log.Warn("prefix listing did not finish", "run", l.RunID, "job", l.JobID, "attempt", l.Attempts, "err", err)
	}
	return true
}

// jobPrefixBucketStillReady reports whether the listing's bucket row still
// says ready; a lookup error answers true, so the failure stays the
// platform's.
func (s *server) jobPrefixBucketStillReady(ctx context.Context, l state.JobPrefixListing) bool {
	buckets, ok := s.store.(state.ObjectBucketStore)
	if !ok {
		return true
	}
	b, err := buckets.GetObjectBucket(ctx, l.AccountID, l.Spec.AppID, l.Spec.BucketID)
	if errors.Is(err, state.ErrNotFound) {
		return false
	}
	return err != nil || b.State == "ready"
}

// jobPrefixStopResult is "cancelled" when the customer cancelled the
// listing, and otherwise otherwise.
func (s *server) jobPrefixStopResult(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing, otherwise string) string {
	if cur, err := st.JobPrefixListing(ctx, l.AccountID, l.RunID); err == nil && cur.Status == state.JobPrefixListingCancelled {
		return "cancelled"
	}
	return otherwise
}

// countJobPrefixFailure counts a listing failJobPrefixListing tried to fail: result
// when it was marked failed, lease_lost when another apid holds it (that
// apid counts it), and retrying when the store failed: the lease lapses and
// a later claim retries the listing, so it is not finished here.
func (s *server) countJobPrefixFailure(failErr error, result string) {
	switch {
	case errors.Is(failErr, state.ErrConflict):
		result = "lease_lost"
	case failErr != nil:
		result = "retrying"
	}
	s.jobPrefixMetrics.listing(result, 0)
}

// failJobPrefixListing marks the listing failed and returns the store's
// error: ErrConflict when another apid holds the listing's lease.
func (s *server) failJobPrefixListing(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing, code, detail string) error {
	if err := st.FailJobPrefixListing(ctx, l.RunID, l.LeaseToken, code, detail); err != nil {
		if !errors.Is(err, state.ErrConflict) {
			s.log.Error("fail prefix listing failed", "run", l.RunID, "err", err)
		}
		return err
	}
	// A run created before the listing could be marked listed never gets
	// its task context (dispatch holds it back): cancel it with the listing.
	if _, err := s.store.JobRunGetByID(ctx, l.RunID); err == nil {
		if _, err := s.store.JobRunCancel(ctx, l.RunID); err != nil {
			s.log.Error("cancel run of a failed prefix listing failed", "run", l.RunID, "err", err)
		}
	}
	if err := s.recordJobPrefixOccurrence(ctx, st, l, "failed", code+": "+detail); err != nil {
		s.log.Error("record failed prefix occurrence failed", "run", l.RunID, "err", err)
	}
	s.audit.Emit(ctx, "job.run.input_listing_failed", &l.AccountID, map[string]any{"job_id": l.JobID, "run_id": l.RunID, "code": code})
	s.notifyJobRun(ctx, "run_finished", l)
	return nil
}

func (s *server) notifyJobRun(ctx context.Context, kind string, l state.JobPrefixListing) {
	_ = s.notif.Notify(ctx, db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"%s","job_id":"%s","run_id":"%s","account_id":"%s"}`, kind, l.JobID, l.RunID, l.AccountID))
}

// listJobPrefix runs one listing to its end. Errors other than
// errJobPrefixTerminal are retried.
func (s *server) listJobPrefix(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing) (bool, error) {
	j, acct, bucket, provider, err := s.jobPrefixListingTargets(ctx, l)
	if err != nil {
		return false, err
	}
	// A run created by an earlier attempt that stopped before marking the
	// listing listed keeps the objects that attempt recorded: listing again
	// would renumber them under a run whose tasks are already fixed.
	if _, err := s.store.JobRunGetByID(ctx, l.RunID); err == nil {
		return false, s.finishJobPrefixRun(ctx, st, l)
	} else if !errors.Is(err, state.ErrNotFound) {
		return false, fmt.Errorf("check run: %w", err)
	}
	versioned := s.jobPrefixBucketVersioned(ctx, bucket)
	var src jobprefix.Source = providerListing{provider: provider, physical: bucket.PhysicalName, before: s.object.CustomerObjectRequestRecorder(bucket)}
	if versioned {
		refs, _ := s.store.(state.ObjectVersionReferenceStore)
		src = versionListing{svc: objectstorage.VersionListingService{Provider: provider, References: refs,
			BeforeRequest: s.object.CustomerObjectRequestRecorder(bucket)}, bucket: bucket}
	}
	var since time.Time
	if l.Spec.Incremental {
		since, err = st.JobPrefixCheckpoint(ctx, j.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return false, fmt.Errorf("read checkpoint: %w", err)
		}
	}
	idx := acct.Plan.PlanIndex()
	started := time.Now().UTC()
	alive := func(ctx context.Context) bool { return jobPrefixListingAlive(ctx, st, l) }
	sel, err := jobprefix.Select(ctx, src, l.Spec, since, jobprefix.Limits{MaxObjects: api.JobPrefixMaxObjectsPerRun[idx],
		MaxTasks: api.JobMaxTasksPerRun[idx], MaxListed: api.JobPrefixMaxScannedPerRun}, alive)
	if err != nil {
		if errors.Is(err, objectstorage.ErrNotFound) && !s.jobPrefixBucketStillReady(ctx, l) {
			// The customer deleted the bucket while it was being listed.
			return false, jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the bucket is not ready or was deleted")
		}
		return false, jobPrefixSelectError(err)
	}
	if err := s.recordJobPrefixObjects(ctx, st, l, sel.Objects); err != nil {
		return false, err
	}
	if err := st.RecordJobPrefixListingResult(ctx, l.RunID, l.LeaseToken, state.JobPrefixListingResult{
		Listed: sel.Listed, Selected: len(sel.Objects), SkippedExisting: sel.SkippedExisting, Tasks: sel.Tasks,
		BucketName: bucket.Name, Endpoint: s.objectStorage.PublicEndpoint, Region: s.objectStorage.PublicRegion,
		Versioned: versioned, ListedAt: started,
	}); err != nil {
		return false, err
	}
	if sel.Tasks == 0 {
		if err := st.FinishJobPrefixListing(ctx, l.RunID, l.LeaseToken, state.JobPrefixListingEmpty); err != nil {
			return false, err
		}
		// Only a committed empty listing is a succeeded occurrence: one that
		// failed to finish may be retried and find objects.
		if err := s.recordJobPrefixOccurrence(ctx, st, l, "succeeded", "no objects to process"); err != nil {
			s.log.Error("record empty prefix occurrence failed", "run", l.RunID, "err", err)
		}
		s.notifyJobRun(ctx, "run_finished", l)
		return true, nil
	}
	return false, s.createJobPrefixRun(ctx, st, l, j, sel)
}

// jobPrefixListingTargets loads what a listing needs, refusing one whose
// job, account, capability or bucket went away.
func (s *server) jobPrefixListingTargets(ctx context.Context, l state.JobPrefixListing) (state.Job, state.Account, state.ObjectBucket, objectstorage.Provider, error) {
	var bucket state.ObjectBucket
	j, err := s.store.JobGetByID(ctx, l.JobID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (j.Status == "deleted" || j.AccountID != l.AccountID) {
		return j, state.Account{}, bucket, nil, jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the job was deleted")
	}
	if err != nil {
		return j, state.Account{}, bucket, nil, fmt.Errorf("load job: %w", err)
	}
	acct, err := s.store.AccountByID(ctx, l.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return j, acct, bucket, nil, jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the account was closed")
	} else if err != nil {
		return j, acct, bucket, nil, fmt.Errorf("load account: %w", err)
	}
	if s.capGate != nil && !s.capGate.Enabled(api.JobPrefixCapability, jobPrefixSubject(acct)) {
		return j, acct, bucket, nil, jobPrefixTerminal(api.CodeJobPrefixUnavailable, "jobs over a bucket prefix are not enabled for this account")
	}
	buckets, ok := s.store.(state.ObjectBucketStore)
	if !ok || !s.object.ObjectStorageEnabled() {
		return j, acct, bucket, nil, jobPrefixPlatformFailure(api.CodeJobPrefixUnavailable, "object storage is unavailable")
	}
	bucket, err = buckets.GetObjectBucket(ctx, acct.ID, l.Spec.AppID, l.Spec.BucketID)
	if errors.Is(err, state.ErrNotFound) || err == nil && bucket.State != "ready" {
		return j, acct, bucket, nil, jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the bucket is not ready or was deleted")
	}
	if err != nil {
		return j, acct, bucket, nil, fmt.Errorf("load bucket: %w", err)
	}
	backend, err := s.objectStorage.Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		return j, acct, bucket, nil, fmt.Errorf("resolve bucket backend: %w", err)
	}
	return j, acct, bucket, backend.Provider, nil
}

// jobPrefixBucketVersioned reports whether a listing pins versions: the
// bucket's versioning is observed Enabled and settled.
func (s *server) jobPrefixBucketVersioned(ctx context.Context, b state.ObjectBucket) bool {
	v, ok := s.store.(state.ObjectBucketVersioningStore)
	if !ok {
		return false
	}
	cfg, err := v.GetObjectBucketVersioning(ctx, b.AccountID, b.AppID, b.ID)
	return err == nil && cfg.ObservedStatus == "Enabled" && cfg.State == "ready"
}

func jobPrefixSelectError(err error) error {
	var tooLarge jobprefix.TooLargeError
	var tooMany jobprefix.TooManyTasksError
	var scan jobprefix.ScanLimitError
	switch {
	case errors.As(err, &tooLarge):
		return jobPrefixTerminal(api.CodeJobPrefixTooLarge, err.Error())
	case errors.As(err, &tooMany):
		return jobPrefixTerminal(api.CodeJobPrefixTooManyTasks, err.Error())
	case errors.As(err, &scan):
		return jobPrefixTerminal(api.CodeJobPrefixTooLarge, err.Error())
	case errors.Is(err, jobprefix.ErrCancelled), errors.Is(err, context.Canceled):
		return jobprefix.ErrCancelled
	case errors.Is(err, objectstorage.ErrNotFound):
		// The bucket's storage is gone while its row still says ready: the
		// platform's drift, not the customer's (a deleted bucket's row is
		// refused before listing).
		return jobPrefixPlatformFailure(api.CodeJobPrefixListingFailed, "the bucket's storage is missing; contact support")
	case errors.Is(err, state.ErrObjectBudget):
		return jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the account's object storage budget is reached")
	}
	return fmt.Errorf("list bucket: %w", err)
}

func (s *server) recordJobPrefixObjects(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing, objects []state.JobRunObject) error {
	if err := st.ResetJobRunObjects(ctx, l.RunID, l.LeaseToken); err != nil {
		return fmt.Errorf("reset run objects: %w", err)
	}
	for start := 0; start < len(objects); start += jobPrefixObjectsBatch {
		end := min(start+jobPrefixObjectsBatch, len(objects))
		if start > 0 && start%(100*jobPrefixObjectsBatch) == 0 && !jobPrefixListingAlive(ctx, st, l) {
			return jobprefix.ErrCancelled
		}
		if err := st.InsertJobRunObjects(ctx, l.RunID, l.LeaseToken, objects[start:end]); err != nil {
			return fmt.Errorf("record run objects: %w", err)
		}
	}
	return nil
}

// createJobPrefixRun creates the run the listing reserved, from the request
// apid accepted. A run that already exists (a retried listing) is kept.
func (s *server) createJobPrefixRun(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing, j state.Job, sel jobprefix.Selection) error {
	if _, err := s.store.JobRunGetByID(ctx, l.RunID); err == nil {
		return s.finishJobPrefixRun(ctx, st, l)
	} else if !errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("check run: %w", err)
	}
	var req api.CreateJobRunRequest
	if err := json.Unmarshal(l.RunRequest, &req); err != nil {
		return jobPrefixPlatformFailure(api.CodeJobPrefixListingFailed, "the run request could not be read")
	}
	envOverrides, prob := encodeEnvOverrides(req.EnvOverrides)
	if prob != nil {
		return jobPrefixTerminal(api.CodeJobPrefixListingFailed, prob.Detail)
	}
	opts := state.JobRunOptions{ID: l.RunID, FailureRules: req.FailureRules, CommandArgs: req.Arguments,
		ExecutionClass: req.ExecutionClass, EligibleAt: req.EligibleAt, LatestStartAt: req.LatestStartAt, FailurePolicy: req.FailurePolicy}
	if l.Spec.PerTask == 1 {
		opts.Inputs = jobPrefixRunInputs(l, sel.Objects)
	}
	if !jobPrefixListingAlive(ctx, st, l) {
		return jobprefix.ErrCancelled
	}
	run, _, err := s.store.JobRunCreate(ctx, j.ID, l.AccountID, l.TriggerKind, req.Parallelism, req.RetryMax, req.TaskTimeoutSec,
		envOverrides, sel.Tasks, opts)
	switch {
	case errors.Is(err, state.ErrConflict):
		return jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the job's image is unavailable; update image_ref and run again")
	case errors.Is(err, state.ErrNotFound):
		return jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the job was deleted")
	case errors.Is(err, state.ErrInvalidArgument):
		return jobPrefixTerminal(api.CodeJobPrefixListingFailed, "the run request is no longer valid for this job")
	}
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}
	s.audit.Emit(ctx, "job.run.input_listed", &l.AccountID, map[string]any{
		"job_id": j.ID, "run_id": run.ID, "tasks": run.Tasks, "objects": len(sel.Objects),
	})
	return s.finishJobPrefixRun(ctx, st, l)
}

// finishJobPrefixRun marks the listing listed. A listing cancelled while
// the run was created cancels the run.
func (s *server) finishJobPrefixRun(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing) error {
	// The occurrence is recorded first: dispatch holds the run's tasks until
	// the listing is listed, so the run can't move before it's linked.
	if err := s.recordJobPrefixOccurrence(ctx, st, l, "queued", ""); err != nil {
		return err
	}
	err := st.FinishJobPrefixListing(ctx, l.RunID, l.LeaseToken, state.JobPrefixListingListed)
	if errors.Is(err, state.ErrConflict) {
		if cur, gerr := st.JobPrefixListing(ctx, l.AccountID, l.RunID); gerr == nil && cur.Status == state.JobPrefixListingCancelled {
			if _, cerr := s.store.JobRunCancel(ctx, l.RunID); cerr != nil {
				return fmt.Errorf("cancel run of a cancelled listing: %w", cerr)
			}
		}
		return err
	}
	if err != nil {
		return err
	}
	s.notifyJobRun(ctx, "run_created", l)
	return nil
}

// jobPrefixListingAlive renews the listing's lease and reports whether it
// still holds it: the lister calls it for every page, so a long listing
// keeps its lease and another apid never lists it at the same time.
func jobPrefixListingAlive(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing) bool {
	held, err := st.HoldJobPrefixListing(ctx, l.RunID, l.LeaseToken, jobPrefixListLease)
	if h, ok := ctx.Value(jobPrefixHoldKey{}).(*jobPrefixHold); ok && err != nil {
		h.err = err
	}
	return err == nil && held
}

// jobPrefixHold carries, on one listing attempt's context, the store error
// a lease renewal hit: the attempt then stopped because this apid could not
// renew, not because the lease is gone (apid_job_prefix_listings_total).
type jobPrefixHold struct{ err error }

type jobPrefixHoldKey struct{}

// jobPrefixRunInputs names one object per task as the task's input: its
// ordinal and an obj:// reference that pins the version when there is one.
func jobPrefixRunInputs(l state.JobPrefixListing, objects []state.JobRunObject) []state.JobInput {
	inputs := make([]state.JobInput, len(objects))
	for i, o := range objects {
		inputs[i] = state.JobInput{ID: strconv.Itoa(o.Ordinal), Ref: jobprefix.ObjectRef(l.Spec.AppID, l.Spec.BucketID, o.Key, o.VersionID)}
	}
	return inputs
}

// providerListing lists an unversioned bucket.
type providerListing struct {
	provider objectstorage.Provider
	physical string
	before   func(context.Context) error
}

func (p providerListing) List(ctx context.Context, prefix, cursor string) (jobprefix.Page, error) {
	if p.before != nil {
		if err := p.before(ctx); err != nil {
			return jobprefix.Page{}, err
		}
	}
	page, err := p.provider.ListObjects(ctx, p.physical, prefix, cursor, jobPrefixPageSize)
	if err != nil {
		return jobprefix.Page{}, err
	}
	out := jobprefix.Page{Objects: make([]jobprefix.Object, 0, len(page.Items)), Next: page.NextCursor}
	for _, o := range page.Items {
		out.Objects = append(out.Objects, jobprefix.Object{Key: o.Key, ETag: o.ETag, Size: o.Size, LastModified: o.LastModified})
	}
	return out, nil
}

// versionListing lists a versioned bucket and keeps each key's current
// version, so the run reads exactly what was listed.
type versionListing struct {
	svc    objectstorage.VersionListingService
	bucket state.ObjectBucket
}

func (v versionListing) List(ctx context.Context, prefix, cursor string) (jobprefix.Page, error) {
	req := api.ObjectVersionListRequest{Prefix: prefix, Limit: api.MaxObjectS3ListItems}
	if cursor != "" {
		var markers [2]string
		if err := json.Unmarshal([]byte(cursor), &markers); err != nil {
			return jobprefix.Page{}, fmt.Errorf("version cursor: %w", err)
		}
		req.KeyMarker, req.VersionIDMarker = markers[0], markers[1]
	}
	list, err := v.svc.Do(ctx, v.bucket, req)
	if err != nil {
		return jobprefix.Page{}, err
	}
	out := jobprefix.Page{Objects: make([]jobprefix.Object, 0, len(list.Items))}
	for _, o := range list.Items {
		if o.IsLatest && !o.DeleteMarker {
			out.Objects = append(out.Objects, jobprefix.Object{Key: o.Key, VersionID: o.VersionID, ETag: o.ETag, Size: o.SizeBytes, LastModified: o.LastModified})
		}
	}
	if list.NextKeyMarker != "" {
		next, _ := json.Marshal([2]string{list.NextKeyMarker, list.NextVersionIDMarker})
		out.Next = string(next)
	}
	return out, nil
}

// recordJobPrefixOccurrence records a scheduled listing's occurrence
// (ADR-20261211103408 amendment 1) under the job's schedule policy; a
// listing that isn't scheduled has none.
func (s *server) recordJobPrefixOccurrence(ctx context.Context, st state.JobPrefixRunStore, l state.JobPrefixListing, status, reason string) error {
	if l.ScheduledFor == nil {
		return nil
	}
	o := state.JobPrefixOccurrence{Listing: l, Status: status, Reason: reason}
	if j, err := s.store.JobGetByID(ctx, l.JobID); err == nil {
		o.Policy = j.SchedulePolicy
	}
	if err := st.RecordJobPrefixOccurrence(ctx, o); err != nil {
		return fmt.Errorf("record occurrence: %w", err)
	}
	return nil
}
