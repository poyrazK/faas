package sched

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// jobPrefixOccurrenceNamespace derives a scheduled prefix run's ID from its
// occurrence, so a tick retried after the listing was recorded but before
// the cursor advanced finds the same listing instead of adding another.
var jobPrefixOccurrenceNamespace = uuid.MustParse("6f1c8c2e-5f0b-4f43-9d1a-2a3c1c7e0b11")

// scheduleJobPrefixRun handles a due occurrence of a job that stores a
// bucket prefix (ADR-20261211103408 §6): it records a listing for apid's
// lister and advances the schedule cursor. The job's schedule policy
// applies as to any scheduled run: a missed start deadline or, under
// overlap=skip, an earlier scheduled run or listing still active records
// the occurrence without a listing; under overlap=replace the caller has
// stopped earlier runs and earlier listings are cancelled here. handled is
// false for a job without a prefix, which takes the ordinary path.
func (l *Loop) scheduleJobPrefixRun(ctx context.Context, store state.JobScheduleStore, job state.Job, cursor *time.Time, now, occurrence time.Time) (handled bool) {
	st, ok := l.engine.Store().(state.JobPrefixRunStore)
	if !ok {
		return false
	}
	prefix, err := st.JobInputPrefix(ctx, job.AccountID, job.ID)
	if errors.Is(err, state.ErrNotFound) {
		return false
	}
	if err != nil {
		l.log.Warn("schedd: read job input prefix failed", "job_id", job.ID, "err", err)
		return true
	}
	runID := uuid.NewSHA1(jobPrefixOccurrenceNamespace,
		[]byte(job.ID+"\x00"+job.CronSchedule+"\x00"+job.CronTimezone+"\x00"+occurrence.UTC().Format(time.RFC3339Nano))).String()
	if policy := job.SchedulePolicy; policy != nil {
		if workpolicy.DeadlineMissed(policy.Deadline(occurrence), now) {
			l.recordJobPrefixOccurrence(ctx, store, job, cursor, now, occurrence, "missed_deadline",
				"start deadline expired before the scheduler could dispatch the occurrence")
			return true
		}
		if policy.Overlap == "skip" || policy.Overlap == "replace" {
			active, err := l.jobPrefixScheduledActive(ctx, st, job, runID, policy.Overlap == "replace")
			if err != nil {
				l.log.Warn("schedd: check prefix job overlap failed", "job_id", job.ID, "err", err)
				return true
			}
			if active && policy.Overlap == "skip" {
				l.recordJobPrefixOccurrence(ctx, store, job, cursor, now, occurrence, "skipped_overlap",
					"an earlier scheduled run for this job is still listing or active")
				return true
			}
		}
	}
	spec := prefix.Spec
	spec.Incremental = prefix.Incremental
	// Like an ordinary scheduled run, the run carries the job's environment
	// as its overrides; the occurrence is recorded when the run is created
	// (ADR-20261211103408 amendment 1).
	env := map[string]string{}
	if len(job.EnvOverrides) > 0 {
		_ = json.Unmarshal(job.EnvOverrides, &env)
	}
	request, _ := json.Marshal(api.CreateJobRunRequest{EnvOverrides: env})
	scheduledFor := occurrence.UTC()
	listing := state.JobPrefixListing{RunID: runID, JobID: job.ID, AccountID: job.AccountID,
		TriggerKind: "scheduled", Spec: spec, RunRequest: request}
	if job.ScheduleRevision >= 1 {
		listing.ScheduledFor, listing.ScheduleRevision = &scheduledFor, job.ScheduleRevision
	}
	err = st.CreateJobPrefixListing(ctx, listing)
	if err != nil && !errors.Is(err, state.ErrConflict) {
		l.log.Warn("schedd: record scheduled prefix run failed", "job_id", job.ID, "err", err)
		return true
	}
	if _, err := store.JobScheduleAdvanceOccurrence(ctx, job.ID, job.CronSchedule, job.CronTimezone, cursor, now); err != nil {
		l.log.Warn("schedd: advance prefix job schedule failed", "job_id", job.ID, "run_id", runID, "err", err)
		return true
	}
	l.log.Info("schedd: scheduled prefix run recorded", "job_id", job.ID, "run_id", runID)
	if l.engine.notif != nil {
		payload, _ := json.Marshal(map[string]string{"kind": "run_created", "job_id": job.ID, "run_id": runID, "account_id": job.AccountID})
		_ = l.engine.notif.Notify(ctx, db.NotifyJobChanged, string(payload))
	}
	return true
}

// jobPrefixScheduledActive reports whether an earlier scheduled run of job
// is still listing, queued or running; own is this occurrence's listing, a
// retried tick's own and never an overlap. With cancelListings it cancels
// the listings instead (overlap=replace; the caller stopped the runs).
func (l *Loop) jobPrefixScheduledActive(ctx context.Context, st state.JobPrefixRunStore, job state.Job, own string, cancelListings bool) (bool, error) {
	listings, err := st.JobPrefixListingsForJob(ctx, job.AccountID, job.ID, 100)
	if err != nil {
		return false, err
	}
	for _, listing := range listings {
		if listing.RunID == own || listing.TriggerKind != "scheduled" || listing.Status != state.JobPrefixListingListing {
			continue
		}
		if !cancelListings {
			return true, nil
		}
		cancelled, err := st.CancelJobPrefixListing(ctx, job.AccountID, listing.RunID)
		if err != nil {
			return false, err
		}
		if cancelled {
			if err := st.RecordJobPrefixOccurrence(ctx, state.JobPrefixOccurrence{Listing: listing, Policy: job.SchedulePolicy,
				Status: "cancelled", Reason: "replaced by a later occurrence"}); err != nil {
				l.log.Warn("schedd: record replaced prefix occurrence failed", "job_id", job.ID, "run_id", listing.RunID, "err", err)
			}
		}
	}
	if cancelListings {
		return false, nil
	}
	runs, err := l.engine.Store().JobRunListByJob(ctx, job.ID, 100, 0)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if run.ID != own && run.TriggerKind == "scheduled" && (run.AggregateStatus == "queued" || run.AggregateStatus == "running") {
			return true, nil
		}
	}
	return false, nil
}

// recordJobPrefixOccurrence records an occurrence that starts no listing
// and advances the schedule cursor past it.
func (l *Loop) recordJobPrefixOccurrence(ctx context.Context, store state.JobScheduleStore, job state.Job, cursor *time.Time, now, occurrence time.Time, disposition, reason string) {
	if occurrences, ok := l.engine.Store().(state.JobScheduleOccurrenceStore); ok {
		if _, _, err := occurrences.JobRunCreateScheduledOccurrence(ctx, job.ID, job.CronSchedule, job.CronTimezone, cursor, now,
			state.JobScheduledOccurrenceOptions{ScheduledFor: occurrence, ScheduleRevision: job.ScheduleRevision,
				Disposition: disposition, Reason: reason}); err != nil {
			l.log.Warn("schedd: record prefix job occurrence failed", "job_id", job.ID, "disposition", disposition, "err", err)
		}
		return
	}
	if _, err := store.JobScheduleAdvanceOccurrence(ctx, job.ID, job.CronSchedule, job.CronTimezone, cursor, now); err != nil {
		l.log.Warn("schedd: advance prefix job schedule failed", "job_id", job.ID, "err", err)
	}
}
