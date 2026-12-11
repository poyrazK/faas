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
)

// jobPrefixOccurrenceNamespace derives a scheduled prefix run's ID from its
// occurrence, so a tick retried after the listing was recorded but before
// the cursor advanced finds the same listing instead of adding another.
var jobPrefixOccurrenceNamespace = uuid.MustParse("6f1c8c2e-5f0b-4f43-9d1a-2a3c1c7e0b11")

// scheduleJobPrefixRun handles a due occurrence of a job that stores a
// bucket prefix (ADR-20261211103408 §6): it records a listing for apid's
// lister and advances the schedule cursor. handled is false for a job
// without a prefix, which takes the ordinary path.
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
	spec := prefix.Spec
	spec.Incremental = prefix.Incremental
	request, _ := json.Marshal(api.CreateJobRunRequest{})
	runID := uuid.NewSHA1(jobPrefixOccurrenceNamespace,
		[]byte(job.ID+"\x00"+job.CronSchedule+"\x00"+job.CronTimezone+"\x00"+occurrence.UTC().Format(time.RFC3339Nano))).String()
	err = st.CreateJobPrefixListing(ctx, state.JobPrefixListing{RunID: runID, JobID: job.ID, AccountID: job.AccountID,
		TriggerKind: "scheduled", Spec: spec, RunRequest: request})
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
