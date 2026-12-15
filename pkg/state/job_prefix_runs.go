package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// Jobs over a bucket prefix (ADR-20261211103408). A prefix run is requested
// as a listing with a reserved run ID; apid lists the prefix, writes the
// selection to job_run_objects, then creates the job run with that ID.

// Listing statuses.
const (
	JobPrefixListingListing   = "listing"
	JobPrefixListingListed    = "listed"
	JobPrefixListingEmpty     = "empty"
	JobPrefixListingFailed    = "failed"
	JobPrefixListingCancelled = "cancelled"
)

// JobPrefixSpec is a resolved prefix: the bucket it names and the filters a
// listing applies. It is stored as JSON on a job and on each listing.
type JobPrefixSpec struct {
	AppID         string     `json:"app_id"`
	BucketID      string     `json:"bucket_id"`
	Prefix        string     `json:"prefix"`
	Include       []string   `json:"include,omitempty"`
	MinSize       *int64     `json:"min_size,omitempty"`
	MaxSize       *int64     `json:"max_size,omitempty"`
	ModifiedAfter *time.Time `json:"modified_after,omitempty"`
	SkipIfExists  string     `json:"skip_if_exists,omitempty"`
	PerTask       int        `json:"per_task"`
	OutputPrefix  string     `json:"output_prefix,omitempty"`
	Presign       bool       `json:"presign,omitempty"`
	// Incremental is set on a listing of an incremental job: it selects only
	// objects modified at or after the job's checkpoint.
	Incremental bool `json:"incremental,omitempty"`
}

// JobInputPrefix is a job's stored prefix.
type JobInputPrefix struct {
	JobID             string
	AccountID         string
	Spec              JobPrefixSpec
	Incremental       bool
	CheckpointResetAt *time.Time
}

// JobPrefixListing is one prefix run before and after listing.
type JobPrefixListing struct {
	RunID       string
	JobID       string
	AccountID   string
	TriggerKind string
	Spec        JobPrefixSpec
	// ScheduledFor and ScheduleRevision name a scheduled listing's
	// occurrence (ADR-20261211103408 amendment 1); nil on other listings.
	ScheduledFor     *time.Time
	ScheduleRevision int64
	// RunRequest is the run's parameters (parallelism, retries, environment,
	// arguments, execution class) as the API accepted them.
	RunRequest       json.RawMessage
	Status           string
	Attempts         int
	ListedCount      int
	SelectedCount    int
	SkippedExisting  int
	Tasks            int
	ListingStartedAt *time.Time
	ListedAt         *time.Time
	BucketName       string
	Endpoint         string
	Region           string
	Versioned        bool
	ErrorCode        string
	ErrorDetail      string
	CreatedAt        time.Time
	FinishedAt       *time.Time
	// LeaseToken is set on a claimed listing only.
	LeaseToken string
}

// JobPrefixListingResult is what a finished listing records before its run
// is created.
type JobPrefixListingResult struct {
	Listed, Selected, SkippedExisting, Tasks int
	BucketName, Endpoint, Region             string
	Versioned                                bool
	ListedAt                                 time.Time
}

// JobRunObject is one selected object of a prefix run.
type JobRunObject struct {
	Ordinal      int        `json:"ordinal"`
	TaskIndex    int        `json:"task_index"`
	Key          string     `json:"key"`
	VersionID    string     `json:"version_id"`
	Size         int64      `json:"size"`
	ETag         string     `json:"etag"`
	LastModified *time.Time `json:"last_modified"`
}

// JobTaskRuntime is the live state of one task attempt, for runtime calls
// that present the attempt's capability.
type JobTaskRuntime struct {
	RunID          string
	TaskIndex      int
	Status         string
	Attempt        int
	InstanceID     string
	LeaseToken     string
	LeaseExpiresAt *time.Time
	AccountID      string
	JobID          string
	RunStatus      string
}

// Live reports whether the attempt still holds its lease in an unfinished run.
func (t JobTaskRuntime) Live(now time.Time) bool {
	return t.Status == "claimed" && t.InstanceID != "" && t.LeaseToken != "" && t.LeaseExpiresAt != nil &&
		t.LeaseExpiresAt.After(now) && (t.RunStatus == "queued" || t.RunStatus == "running")
}

// JobPrefixRunStore stores job prefixes, listings and their objects.
type JobPrefixRunStore interface {
	UpsertJobInputPrefix(ctx context.Context, p JobInputPrefix) error
	JobInputPrefix(ctx context.Context, accountID, jobID string) (JobInputPrefix, error)
	DeleteJobInputPrefix(ctx context.Context, accountID, jobID string) error
	ResetJobPrefixCheckpoint(ctx context.Context, accountID, jobID string) error
	// JobPrefixCheckpoint is an incremental job's checkpoint; the zero time
	// when it has none.
	JobPrefixCheckpoint(ctx context.Context, jobID string) (time.Time, error)

	CreateJobPrefixListing(ctx context.Context, l JobPrefixListing) error
	// ClaimJobPrefixListing leases the oldest due listing; ok is false when
	// none is due.
	ClaimJobPrefixListing(ctx context.Context, lease time.Duration) (l JobPrefixListing, ok bool, err error)
	// HoldJobPrefixListing extends lease by extend and reports whether it
	// still holds a listing that is still listing (a cancel ends it).
	HoldJobPrefixListing(ctx context.Context, runID, lease string, extend time.Duration) (bool, error)
	// ResetJobRunObjects and InsertJobRunObjects write a listing's objects
	// only while lease holds it, and return ErrConflict once it does not.
	ResetJobRunObjects(ctx context.Context, runID, lease string) error
	InsertJobRunObjects(ctx context.Context, runID, lease string, objects []JobRunObject) error
	RecordJobPrefixListingResult(ctx context.Context, runID, lease string, r JobPrefixListingResult) error
	FinishJobPrefixListing(ctx context.Context, runID, lease, status string) error
	FailJobPrefixListing(ctx context.Context, runID, lease, code, detail string) error
	RetryJobPrefixListing(ctx context.Context, runID, lease string, next time.Time, detail string) error
	// CancelJobPrefixListing ends a listing that has not finished; false when
	// it had already finished.
	CancelJobPrefixListing(ctx context.Context, accountID, runID string) (bool, error)
	JobPrefixListing(ctx context.Context, accountID, runID string) (JobPrefixListing, error)
	JobPrefixListingsForJob(ctx context.Context, accountID, jobID string, limit int) ([]JobPrefixListing, error)
	// JobPrefixListingForDispatch returns a prefix run's listing in any
	// status (only a listed one carries its bucket and endpoint), or
	// ErrNotFound for a run that is not a prefix run.
	JobPrefixListingForDispatch(ctx context.Context, runID string) (JobPrefixListing, error)
	JobRunObjectsForTask(ctx context.Context, runID string, taskIndex int) ([]JobRunObject, error)
	JobTaskRuntime(ctx context.Context, runID string, taskIndex int) (JobTaskRuntime, error)
	// RecordJobPrefixOccurrence records a scheduled listing's occurrence
	// once; it does nothing for a listing without one. Status queued links
	// it to the listing's run, which must exist.
	RecordJobPrefixOccurrence(ctx context.Context, o JobPrefixOccurrence) error
}

// JobPrefixOccurrence is the occurrence of a scheduled listing.
type JobPrefixOccurrence struct {
	Listing JobPrefixListing
	Policy  *workpolicy.SchedulePolicy
	// Status is queued (the run exists), succeeded (nothing to process),
	// failed or cancelled.
	Status string
	Reason string
}

func (o JobPrefixOccurrence) valid() bool {
	l := o.Listing
	return l.ScheduledFor != nil && l.ScheduleRevision >= 1 && l.TriggerKind == "scheduled" && validUUID(l.RunID) &&
		validUUID(l.JobID) && validUUID(l.AccountID) &&
		(o.Status == "queued" || o.Status == "succeeded" || o.Status == "failed" || o.Status == "cancelled")
}

func (o JobPrefixOccurrence) reason() string {
	if len(o.Reason) > 4096 {
		return strings.ToValidUTF8(o.Reason[:4096], "")
	}
	return o.Reason
}

func (o JobPrefixOccurrence) policy() workpolicy.SchedulePolicy {
	if o.Policy == nil {
		return workpolicy.SchedulePolicy{Version: workpolicy.Version, Overlap: "allow", MissedRuns: "skip"}
	}
	return *o.Policy
}

func validJobRunObjects(objects []JobRunObject) bool {
	for _, o := range objects {
		if o.Ordinal < 0 || o.TaskIndex < 0 || o.Key == "" || len(o.Key) > 1024 || len(o.VersionID) > 1024 || o.Size < 0 || len(o.ETag) > 256 {
			return false
		}
	}
	return true
}

// PgStore

func (s *PgStore) UpsertJobInputPrefix(ctx context.Context, p JobInputPrefix) error {
	if !validUUID(p.JobID) || !validUUID(p.AccountID) {
		return ErrInvalidArgument
	}
	spec, err := json.Marshal(p.Spec)
	if err != nil {
		return ErrInvalidArgument
	}
	return mapErr(sqlc.New().JobInputPrefixUpsert(ctx, s.pool, sqlc.JobInputPrefixUpsertParams{
		JobID: mustPgUUID(p.JobID), AccountID: mustPgUUID(p.AccountID), Spec: spec, Incremental: p.Incremental}))
}

func (s *PgStore) JobInputPrefix(ctx context.Context, accountID, jobID string) (JobInputPrefix, error) {
	if !validUUID(accountID) || !validUUID(jobID) {
		return JobInputPrefix{}, ErrNotFound
	}
	row, err := sqlc.New().JobInputPrefixGet(ctx, s.pool, sqlc.JobInputPrefixGetParams{JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID)})
	if err != nil {
		return JobInputPrefix{}, mapErr(err)
	}
	p := JobInputPrefix{JobID: jobID, AccountID: accountID, Incremental: row.Incremental, CheckpointResetAt: pgTimePtr(row.CheckpointResetAt)}
	if err := json.Unmarshal(row.Spec, &p.Spec); err != nil {
		return JobInputPrefix{}, err
	}
	return p, nil
}

func (s *PgStore) DeleteJobInputPrefix(ctx context.Context, accountID, jobID string) error {
	if !validUUID(accountID) || !validUUID(jobID) {
		return ErrNotFound
	}
	_, err := sqlc.New().JobInputPrefixDelete(ctx, s.pool, sqlc.JobInputPrefixDeleteParams{JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID)})
	return mapErr(err)
}

func (s *PgStore) ResetJobPrefixCheckpoint(ctx context.Context, accountID, jobID string) error {
	if !validUUID(accountID) || !validUUID(jobID) {
		return ErrNotFound
	}
	n, err := sqlc.New().JobInputPrefixResetCheckpoint(ctx, s.pool, sqlc.JobInputPrefixResetCheckpointParams{JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID)})
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) JobPrefixCheckpoint(ctx context.Context, jobID string) (time.Time, error) {
	if !validUUID(jobID) {
		return time.Time{}, ErrInvalidArgument
	}
	t, err := sqlc.New().JobPrefixCheckpoint(ctx, s.pool, mustPgUUID(jobID))
	if err != nil {
		return time.Time{}, mapErr(err)
	}
	if !t.Valid || t.Time.Unix() <= 0 {
		return time.Time{}, nil
	}
	return t.Time, nil
}

func (s *PgStore) CreateJobPrefixListing(ctx context.Context, l JobPrefixListing) error {
	if !validUUID(l.RunID) || !validUUID(l.JobID) || !validUUID(l.AccountID) || (l.TriggerKind != "manual" && l.TriggerKind != "scheduled") {
		return ErrInvalidArgument
	}
	spec, err := json.Marshal(l.Spec)
	if err != nil {
		return ErrInvalidArgument
	}
	request := l.RunRequest
	if len(request) == 0 {
		request = json.RawMessage("{}")
	}
	params := sqlc.JobPrefixListingInsertParams{
		RunID: mustPgUUID(l.RunID), JobID: mustPgUUID(l.JobID), AccountID: mustPgUUID(l.AccountID),
		TriggerKind: l.TriggerKind, Spec: spec, RunRequest: request}
	if l.ScheduledFor != nil {
		if l.TriggerKind != "scheduled" || l.ScheduleRevision < 1 || l.ScheduleRevision > math.MaxInt32 {
			return ErrInvalidArgument
		}
		params.ScheduledFor = pgtype.Timestamptz{Time: l.ScheduledFor.UTC(), Valid: true}
		params.ScheduleRevision = pgtype.Int4{Int32: int32(l.ScheduleRevision), Valid: true}
	}
	return mapErr(sqlc.New().JobPrefixListingInsert(ctx, s.pool, params))
}

func (s *PgStore) RecordJobPrefixOccurrence(ctx context.Context, o JobPrefixOccurrence) error {
	if o.Listing.ScheduledFor == nil {
		return nil
	}
	if !o.valid() {
		return ErrInvalidArgument
	}
	l, policy := o.Listing, o.policy()
	raw, err := json.Marshal(policy)
	if err != nil {
		return ErrInvalidArgument
	}
	params := sqlc.JobPrefixOccurrenceRecordParams{AccountID: mustPgUUID(l.AccountID), JobID: mustPgUUID(l.JobID),
		ScheduleRevision: l.ScheduleRevision, ScheduledFor: pgtype.Timestamptz{Time: l.ScheduledFor.UTC(), Valid: true},
		SchedulePolicy: raw, Status: o.Status, Reason: o.reason()}
	if deadline := policy.Deadline(l.ScheduledFor.UTC()); deadline != nil {
		params.StartDeadlineAt = pgtype.Timestamptz{Time: deadline.UTC(), Valid: true}
	}
	if o.Status == "queued" {
		params.JobRunID = mustPgUUID(l.RunID)
	} else {
		params.FinishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	return mapErr(sqlc.New().JobPrefixOccurrenceRecord(ctx, s.pool, params))
}

func (s *PgStore) ClaimJobPrefixListing(ctx context.Context, lease time.Duration) (JobPrefixListing, bool, error) {
	token := uuid.NewString()
	row, err := sqlc.New().JobPrefixListingClaim(ctx, s.pool, sqlc.JobPrefixListingClaimParams{
		LeaseToken: mustPgUUID(token), LeaseExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(lease).UTC(), Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return JobPrefixListing{}, false, nil
	}
	if err != nil {
		return JobPrefixListing{}, false, mapErr(err)
	}
	l := JobPrefixListing{RunID: pgUUIDString(row.RunID), JobID: pgUUIDString(row.JobID), AccountID: pgUUIDString(row.AccountID),
		TriggerKind: row.TriggerKind, RunRequest: append(json.RawMessage(nil), row.RunRequest...), Status: JobPrefixListingListing,
		Attempts: int(row.Attempts), CreatedAt: row.CreatedAt.Time, LeaseToken: token,
		ScheduledFor: pgTimePtr(row.ScheduledFor), ScheduleRevision: int64(row.ScheduleRevision.Int32)}
	if err := json.Unmarshal(row.Spec, &l.Spec); err != nil {
		return JobPrefixListing{}, false, err
	}
	return l, true, nil
}

func (s *PgStore) HoldJobPrefixListing(ctx context.Context, runID, lease string, extend time.Duration) (bool, error) {
	if !validUUID(runID) || !validUUID(lease) || extend <= 0 {
		return false, nil
	}
	held, err := sqlc.New().JobPrefixListingRenew(ctx, s.pool, sqlc.JobPrefixListingRenewParams{RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease),
		LeaseExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(extend).UTC(), Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return held, mapErr(err)
}

func (s *PgStore) ResetJobRunObjects(ctx context.Context, runID, lease string) error {
	if !validUUID(runID) || !validUUID(lease) {
		return ErrInvalidArgument
	}
	held, err := sqlc.New().JobRunObjectsDelete(ctx, s.pool, sqlc.JobRunObjectsDeleteParams{RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease)})
	return jobPrefixHeldErr(held, err)
}

func (s *PgStore) InsertJobRunObjects(ctx context.Context, runID, lease string, objects []JobRunObject) error {
	if !validUUID(runID) || !validUUID(lease) || !validJobRunObjects(objects) {
		return ErrInvalidArgument
	}
	if len(objects) == 0 {
		return nil
	}
	encoded, err := json.Marshal(objects)
	if err != nil {
		return ErrInvalidArgument
	}
	held, err := sqlc.New().JobRunObjectsInsertBatch(ctx, s.pool, sqlc.JobRunObjectsInsertBatchParams{RunID: mustPgUUID(runID),
		LeaseToken: mustPgUUID(lease), Objects: encoded})
	return jobPrefixHeldErr(held, err)
}

// jobPrefixHeldErr maps a lease-checked write: ErrConflict when the lease
// no longer holds the listing.
func jobPrefixHeldErr(held bool, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if !held {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) RecordJobPrefixListingResult(ctx context.Context, runID, lease string, r JobPrefixListingResult) error {
	if !validUUID(runID) || !validUUID(lease) || r.ListedAt.IsZero() {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().JobPrefixListingRecordResult(ctx, s.pool, sqlc.JobPrefixListingRecordResultParams{
		RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease),
		ListedCount: int32(r.Listed), SelectedCount: int32(r.Selected), SkippedExisting: int32(r.SkippedExisting), Tasks: int32(r.Tasks),
		BucketName: pgText(r.BucketName), Endpoint: pgText(r.Endpoint), Region: pgText(r.Region), Versioned: r.Versioned,
		ListedAt: pgtype.Timestamptz{Time: r.ListedAt.UTC(), Valid: true}})
	return jobPrefixListingRows(n, err)
}

func (s *PgStore) FinishJobPrefixListing(ctx context.Context, runID, lease, status string) error {
	if !validUUID(runID) || !validUUID(lease) || (status != JobPrefixListingListed && status != JobPrefixListingEmpty) {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().JobPrefixListingFinish(ctx, s.pool, sqlc.JobPrefixListingFinishParams{RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease), Status: status})
	return jobPrefixListingRows(n, err)
}

func (s *PgStore) FailJobPrefixListing(ctx context.Context, runID, lease, code, detail string) error {
	if !validUUID(runID) || !validUUID(lease) || code == "" {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().JobPrefixListingFail(ctx, s.pool, sqlc.JobPrefixListingFailParams{RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease),
		ErrorCode: pgText(code), ErrorDetail: pgText(truncateJobPrefixDetail(detail))})
	return jobPrefixListingRows(n, err)
}

func (s *PgStore) RetryJobPrefixListing(ctx context.Context, runID, lease string, next time.Time, detail string) error {
	if !validUUID(runID) || !validUUID(lease) {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().JobPrefixListingRetry(ctx, s.pool, sqlc.JobPrefixListingRetryParams{RunID: mustPgUUID(runID), LeaseToken: mustPgUUID(lease),
		NextAttemptAt: pgtype.Timestamptz{Time: next.UTC(), Valid: true}, ErrorDetail: pgText(truncateJobPrefixDetail(detail))})
	return jobPrefixListingRows(n, err)
}

func (s *PgStore) CancelJobPrefixListing(ctx context.Context, accountID, runID string) (bool, error) {
	if !validUUID(accountID) || !validUUID(runID) {
		return false, nil
	}
	n, err := sqlc.New().JobPrefixListingCancel(ctx, s.pool, sqlc.JobPrefixListingCancelParams{RunID: mustPgUUID(runID), AccountID: mustPgUUID(accountID)})
	return n > 0, mapErr(err)
}

func (s *PgStore) JobPrefixListing(ctx context.Context, accountID, runID string) (JobPrefixListing, error) {
	if !validUUID(accountID) || !validUUID(runID) {
		return JobPrefixListing{}, ErrNotFound
	}
	row, err := sqlc.New().JobPrefixListingGet(ctx, s.pool, sqlc.JobPrefixListingGetParams{RunID: mustPgUUID(runID), AccountID: mustPgUUID(accountID)})
	if err != nil {
		return JobPrefixListing{}, mapErr(err)
	}
	return jobPrefixListingFromRow(sqlc.JobPrefixListingsForJobRow(row))
}

func (s *PgStore) JobPrefixListingsForJob(ctx context.Context, accountID, jobID string, limit int) ([]JobPrefixListing, error) {
	if !validUUID(accountID) || !validUUID(jobID) {
		return nil, nil
	}
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rows, err := sqlc.New().JobPrefixListingsForJob(ctx, s.pool, sqlc.JobPrefixListingsForJobParams{JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID), RowLimit: int32(limit)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]JobPrefixListing, 0, len(rows))
	for _, row := range rows {
		l, err := jobPrefixListingFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (s *PgStore) JobPrefixListingForDispatch(ctx context.Context, runID string) (JobPrefixListing, error) {
	if !validUUID(runID) {
		return JobPrefixListing{}, ErrNotFound
	}
	row, err := sqlc.New().JobPrefixListingForDispatch(ctx, s.pool, mustPgUUID(runID))
	if err != nil {
		return JobPrefixListing{}, mapErr(err)
	}
	l := JobPrefixListing{RunID: runID, Status: row.Status, BucketName: row.BucketName.String, Endpoint: row.Endpoint.String, Region: row.Region.String, Versioned: row.Versioned}
	if err := json.Unmarshal(row.Spec, &l.Spec); err != nil {
		return JobPrefixListing{}, err
	}
	return l, nil
}

func (s *PgStore) JobRunObjectsForTask(ctx context.Context, runID string, taskIndex int) ([]JobRunObject, error) {
	if !validUUID(runID) || taskIndex < 0 {
		return nil, ErrNotFound
	}
	rows, err := sqlc.New().JobRunObjectsForTask(ctx, s.pool, sqlc.JobRunObjectsForTaskParams{RunID: mustPgUUID(runID), TaskIndex: int32(taskIndex)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]JobRunObject, 0, len(rows))
	for _, row := range rows {
		out = append(out, JobRunObject{Ordinal: int(row.Ordinal), TaskIndex: taskIndex, Key: row.Key, VersionID: row.VersionID.String,
			Size: row.Size, ETag: row.Etag.String, LastModified: pgTimePtr(row.LastModified)})
	}
	return out, nil
}

func (s *PgStore) JobTaskRuntime(ctx context.Context, runID string, taskIndex int) (JobTaskRuntime, error) {
	if !validUUID(runID) || taskIndex < 0 {
		return JobTaskRuntime{}, ErrNotFound
	}
	row, err := sqlc.New().JobTaskRuntimeAuthority(ctx, s.pool, sqlc.JobTaskRuntimeAuthorityParams{RunID: mustPgUUID(runID), TaskIndex: int32(taskIndex)})
	if err != nil {
		return JobTaskRuntime{}, mapErr(err)
	}
	return JobTaskRuntime{RunID: runID, TaskIndex: taskIndex, Status: row.Status, Attempt: int(row.Attempt), InstanceID: row.InstanceID,
		LeaseToken: row.LeaseToken, LeaseExpiresAt: pgTimePtr(row.LeaseExpiresAt), AccountID: pgUUIDString(row.AccountID),
		JobID: pgUUIDString(row.JobID), RunStatus: row.AggregateStatus}, nil
}

func jobPrefixListingFromRow(row sqlc.JobPrefixListingsForJobRow) (JobPrefixListing, error) {
	l := JobPrefixListing{RunID: pgUUIDString(row.RunID), JobID: pgUUIDString(row.JobID), AccountID: pgUUIDString(row.AccountID),
		TriggerKind: row.TriggerKind, Status: row.Status, Attempts: int(row.Attempts), ListedCount: int(row.ListedCount),
		SelectedCount: int(row.SelectedCount), SkippedExisting: int(row.SkippedExisting), Tasks: int(row.Tasks),
		ListingStartedAt: pgTimePtr(row.ListingStartedAt), ListedAt: pgTimePtr(row.ListedAt), BucketName: row.BucketName.String,
		Endpoint: row.Endpoint.String, Region: row.Region.String, Versioned: row.Versioned, ErrorCode: row.ErrorCode.String,
		ErrorDetail: row.ErrorDetail.String, CreatedAt: row.CreatedAt.Time, FinishedAt: pgTimePtr(row.FinishedAt),
		ScheduledFor: pgTimePtr(row.ScheduledFor), ScheduleRevision: int64(row.ScheduleRevision.Int32)}
	if err := json.Unmarshal(row.Spec, &l.Spec); err != nil {
		return JobPrefixListing{}, err
	}
	return l, nil
}

// jobPrefixListingRows maps a lease-fenced write that touched no row to
// ErrConflict: the lease lapsed, or a cancel ended the listing.
func jobPrefixListingRows(n int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

func truncateJobPrefixDetail(detail string) string {
	if len(detail) > 2048 {
		detail = strings.ToValidUTF8(detail[:2048], "")
	}
	return detail
}

// MemStore

type memJobPrefixState struct {
	prefixes map[string]JobInputPrefix
	listings map[string]JobPrefixListing
	leases   map[string]time.Time
	next     map[string]time.Time
	objects  map[string][]JobRunObject
}

func (m *MemStore) jobPrefixLocked() *memJobPrefixState {
	if m.jobPrefix == nil {
		m.jobPrefix = &memJobPrefixState{prefixes: map[string]JobInputPrefix{}, listings: map[string]JobPrefixListing{},
			leases: map[string]time.Time{}, next: map[string]time.Time{}, objects: map[string][]JobRunObject{}}
	}
	return m.jobPrefix
}

func (m *MemStore) UpsertJobInputPrefix(_ context.Context, p JobInputPrefix) error {
	if !validUUID(p.JobID) || !validUUID(p.AccountID) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if existing, ok := st.prefixes[p.JobID]; ok {
		if existing.AccountID != p.AccountID {
			return nil
		}
		p.CheckpointResetAt = existing.CheckpointResetAt
		if !reflect.DeepEqual(existing.Spec, p.Spec) {
			now := time.Now().UTC()
			p.CheckpointResetAt = &now
		}
	}
	st.prefixes[p.JobID] = p
	return nil
}

func (m *MemStore) JobInputPrefix(_ context.Context, accountID, jobID string) (JobInputPrefix, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.jobPrefixLocked().prefixes[jobID]
	if !ok || p.AccountID != accountID {
		return JobInputPrefix{}, ErrNotFound
	}
	return p, nil
}

func (m *MemStore) DeleteJobInputPrefix(_ context.Context, accountID, jobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if p, ok := st.prefixes[jobID]; ok && p.AccountID == accountID {
		delete(st.prefixes, jobID)
	}
	return nil
}

func (m *MemStore) ResetJobPrefixCheckpoint(_ context.Context, accountID, jobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	p, ok := st.prefixes[jobID]
	if !ok || p.AccountID != accountID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	p.CheckpointResetAt = &now
	st.prefixes[jobID] = p
	return nil
}

func (m *MemStore) JobPrefixCheckpoint(_ context.Context, jobID string) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	p, ok := st.prefixes[jobID]
	if !ok {
		return time.Time{}, nil
	}
	var reset time.Time
	if p.CheckpointResetAt != nil {
		reset = *p.CheckpointResetAt
	}
	var checkpoint time.Time
	for _, l := range st.listings {
		if l.JobID != jobID || l.ListedAt == nil || !l.ListedAt.After(reset) || !reflect.DeepEqual(l.Spec, p.Spec) {
			continue
		}
		done := l.Status == JobPrefixListingEmpty
		if l.Status == JobPrefixListingListed {
			if run, ok := m.jobRuns[l.RunID]; ok && run.AggregateStatus == "succeeded" {
				done = true
			}
		}
		if done && l.ListedAt.After(checkpoint) {
			checkpoint = *l.ListedAt
		}
	}
	return checkpoint, nil
}

func (m *MemStore) CreateJobPrefixListing(_ context.Context, l JobPrefixListing) error {
	if !validUUID(l.RunID) || !validUUID(l.JobID) || !validUUID(l.AccountID) || (l.TriggerKind != "manual" && l.TriggerKind != "scheduled") {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if _, exists := st.listings[l.RunID]; exists {
		return ErrConflict
	}
	if l.ScheduledFor != nil && (l.TriggerKind != "scheduled" || l.ScheduleRevision < 1) {
		return ErrInvalidArgument
	}
	l.Status, l.CreatedAt, l.LeaseToken = JobPrefixListingListing, time.Now().UTC(), ""
	if len(l.RunRequest) == 0 {
		l.RunRequest = json.RawMessage("{}")
	}
	st.listings[l.RunID] = l
	st.next[l.RunID] = l.CreatedAt
	return nil
}

func (m *MemStore) ClaimJobPrefixListing(_ context.Context, lease time.Duration) (JobPrefixListing, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	now := time.Now()
	var due []string
	for id, l := range st.listings {
		if l.Status == JobPrefixListingListing && !st.next[id].After(now) && (l.LeaseToken == "" || !st.leases[id].After(now)) {
			due = append(due, id)
		}
	}
	if len(due) == 0 {
		return JobPrefixListing{}, false, nil
	}
	sort.Slice(due, func(i, j int) bool { return st.next[due[i]].Before(st.next[due[j]]) })
	l := st.listings[due[0]]
	l.LeaseToken = uuid.NewString()
	l.Attempts++
	if l.ListingStartedAt == nil {
		started := now.UTC()
		l.ListingStartedAt = &started
	}
	st.listings[l.RunID] = l
	st.leases[l.RunID] = now.Add(lease)
	return l, true, nil
}

func (m *MemStore) HoldJobPrefixListing(_ context.Context, runID, lease string, extend time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if _, err := st.heldLocked(runID, lease); err != nil || extend <= 0 {
		return false, nil
	}
	st.leases[runID] = time.Now().Add(extend)
	return true, nil
}

func (m *MemStore) ResetJobRunObjects(_ context.Context, runID, lease string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if _, err := st.heldLocked(runID, lease); err != nil {
		return err
	}
	delete(st.objects, runID)
	return nil
}

func (m *MemStore) InsertJobRunObjects(_ context.Context, runID, lease string, objects []JobRunObject) error {
	if !validJobRunObjects(objects) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	if _, err := st.heldLocked(runID, lease); err != nil {
		return err
	}
	seen := map[int]bool{}
	for _, o := range st.objects[runID] {
		seen[o.Ordinal] = true
	}
	for _, o := range objects {
		if seen[o.Ordinal] {
			return ErrConflict
		}
	}
	st.objects[runID] = append(st.objects[runID], objects...)
	return nil
}

// heldLocked returns the listing lease still holds, or ErrConflict.
func (st *memJobPrefixState) heldLocked(runID, lease string) (JobPrefixListing, error) {
	l, ok := st.listings[runID]
	if !ok || l.Status != JobPrefixListingListing || l.LeaseToken != lease || lease == "" {
		return JobPrefixListing{}, ErrConflict
	}
	return l, nil
}

func (m *MemStore) RecordJobPrefixListingResult(_ context.Context, runID, lease string, r JobPrefixListingResult) error {
	if r.ListedAt.IsZero() {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	l, err := st.heldLocked(runID, lease)
	if err != nil {
		return err
	}
	listedAt := r.ListedAt.UTC()
	l.ListedCount, l.SelectedCount, l.SkippedExisting, l.Tasks = r.Listed, r.Selected, r.SkippedExisting, r.Tasks
	l.BucketName, l.Endpoint, l.Region, l.Versioned, l.ListedAt = r.BucketName, r.Endpoint, r.Region, r.Versioned, &listedAt
	st.listings[runID] = l
	return nil
}

func (m *MemStore) endJobPrefixListingLocked(st *memJobPrefixState, l JobPrefixListing, status string) {
	now := time.Now().UTC()
	l.Status, l.FinishedAt, l.LeaseToken = status, &now, ""
	st.listings[l.RunID] = l
	delete(st.leases, l.RunID)
}

func (m *MemStore) FinishJobPrefixListing(_ context.Context, runID, lease, status string) error {
	if status != JobPrefixListingListed && status != JobPrefixListingEmpty {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	l, err := st.heldLocked(runID, lease)
	if err != nil || l.ListedAt == nil {
		return ErrConflict
	}
	m.endJobPrefixListingLocked(st, l, status)
	return nil
}

func (m *MemStore) FailJobPrefixListing(_ context.Context, runID, lease, code, detail string) error {
	if code == "" {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	l, err := st.heldLocked(runID, lease)
	if err != nil {
		return err
	}
	l.ErrorCode, l.ErrorDetail = code, truncateJobPrefixDetail(detail)
	m.endJobPrefixListingLocked(st, l, JobPrefixListingFailed)
	return nil
}

func (m *MemStore) RetryJobPrefixListing(_ context.Context, runID, lease string, next time.Time, detail string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	l, err := st.heldLocked(runID, lease)
	if err != nil {
		return err
	}
	l.LeaseToken, l.ErrorDetail = "", truncateJobPrefixDetail(detail)
	st.listings[runID] = l
	delete(st.leases, runID)
	st.next[runID] = next
	return nil
}

func (m *MemStore) CancelJobPrefixListing(_ context.Context, accountID, runID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobPrefixLocked()
	l, ok := st.listings[runID]
	if !ok || l.AccountID != accountID || l.Status != JobPrefixListingListing {
		return false, nil
	}
	m.endJobPrefixListingLocked(st, l, JobPrefixListingCancelled)
	return true, nil
}

func (m *MemStore) JobPrefixListing(_ context.Context, accountID, runID string) (JobPrefixListing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.jobPrefixLocked().listings[runID]
	if !ok || l.AccountID != accountID {
		return JobPrefixListing{}, ErrNotFound
	}
	l.LeaseToken = ""
	return l, nil
}

func (m *MemStore) JobPrefixListingsForJob(_ context.Context, accountID, jobID string, limit int) ([]JobPrefixListing, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []JobPrefixListing
	for _, l := range m.jobPrefixLocked().listings {
		if l.JobID == jobID && l.AccountID == accountID {
			l.LeaseToken = ""
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) JobPrefixListingForDispatch(_ context.Context, runID string) (JobPrefixListing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.jobPrefixLocked().listings[runID]
	if !ok {
		return JobPrefixListing{}, ErrNotFound
	}
	l.LeaseToken = ""
	return l, nil
}

func (m *MemStore) JobRunObjectsForTask(_ context.Context, runID string, taskIndex int) ([]JobRunObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []JobRunObject
	for _, o := range m.jobPrefixLocked().objects[runID] {
		if o.TaskIndex == taskIndex {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ordinal < out[j].Ordinal })
	return out, nil
}

func (m *MemStore) JobTaskRuntime(_ context.Context, runID string, taskIndex int) (JobTaskRuntime, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.jobRuns[runID]
	task, taskOK := m.jobTasks[runID][taskIndex]
	if !ok || !taskOK {
		return JobTaskRuntime{}, ErrNotFound
	}
	rt := JobTaskRuntime{RunID: runID, TaskIndex: taskIndex, Status: task.Status, Attempt: task.Attempt, LeaseExpiresAt: task.LeaseExpiresAt,
		AccountID: run.AccountID, JobID: run.JobID, RunStatus: run.AggregateStatus}
	if task.InstanceID != nil {
		rt.InstanceID = *task.InstanceID
	}
	if task.LeaseToken != nil {
		rt.LeaseToken = *task.LeaseToken
	}
	return rt, nil
}

var (
	_ JobPrefixRunStore = (*PgStore)(nil)
	_ JobPrefixRunStore = (*MemStore)(nil)
)

// credTagJobPrefixTaskCapability binds a prefix run task's runtime
// capability (ADR-20261211103408 §5) to its own tag, so it is never valid as
// any other scheduler-family digest.
const credTagJobPrefixTaskCapability credhash.Tag = "job_prefix_runs.task_capability"

func jobPrefixTaskCapabilityMaterial(runID string, taskIndex int, instanceID, lease string) []byte {
	return []byte("gregale:job-prefix-run:task:v1\x00" + runID + "\x00" + strconv.Itoa(taskIndex) + "\x00" + instanceID + "\x00" + lease)
}

func legacyJobPrefixTaskCapability(material []byte) string {
	digest := sha256.Sum256(material)
	return hex.EncodeToString(digest[:])
}

// JobPrefixTaskCapability is the capability schedd hands a prefix run task's
// attempt: an HMAC under the scheduler key over the run, task, instance and
// the attempt's lease token.
func JobPrefixTaskCapability(runID string, taskIndex int, instanceID, lease string) string {
	material := jobPrefixTaskCapabilityMaterial(runID, taskIndex, instanceID, lease)
	return credhash.For(credhash.FamilyScheduler).Derive(credTagJobPrefixTaskCapability, material, legacyJobPrefixTaskCapability(material))
}

// JobPrefixTaskCapabilityMatches reports whether presented is the capability
// of rt's current attempt; a finished or reclaimed attempt has a different
// lease, so its capability no longer matches.
func JobPrefixTaskCapabilityMatches(rt JobTaskRuntime, presented string) bool {
	if rt.InstanceID == "" || rt.LeaseToken == "" {
		return false
	}
	material := jobPrefixTaskCapabilityMaterial(rt.RunID, rt.TaskIndex, rt.InstanceID, rt.LeaseToken)
	return credhash.For(credhash.FamilyScheduler).DerivedMatches(credTagJobPrefixTaskCapability, material, legacyJobPrefixTaskCapability(material), presented)
}

func (m *MemStore) RecordJobPrefixOccurrence(_ context.Context, o JobPrefixOccurrence) error {
	if o.Listing.ScheduledFor == nil {
		return nil
	}
	if !o.valid() {
		return ErrInvalidArgument
	}
	l, policy := o.Listing, o.policy()
	scheduledFor := l.ScheduledFor.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.scheduleOccurrences {
		if existing.JobID == l.JobID && existing.ScheduleRevision == l.ScheduleRevision && existing.ScheduledFor.Equal(scheduledFor) {
			return nil
		}
	}
	now := time.Now().UTC()
	occurrence := ScheduleOccurrence{ID: uuid.NewString(), AccountID: l.AccountID, JobID: l.JobID,
		ScheduleRevision: l.ScheduleRevision, ScheduledFor: scheduledFor, StartDeadlineAt: policy.Deadline(scheduledFor),
		SchedulePolicy: policy, Status: o.Status, Reason: o.reason(), CreatedAt: now, UpdatedAt: now}
	if o.Status == "queued" {
		run, ok := m.jobRuns[l.RunID]
		if !ok {
			return ErrNotFound
		}
		occurrence.JobRunID = run.ID
		m.scheduleOccurrences[occurrence.ID] = occurrence
		if run.OccurrenceID == "" {
			run.OccurrenceID = occurrence.ID
			m.jobRuns[run.ID] = run
			// A run cancelled before the link never changes status again:
			// start the occurrence at the run's current status.
			m.syncJobOccurrenceLocked(run, now)
		}
		return nil
	}
	occurrence.StartedAt, occurrence.FinishedAt = &now, &now
	m.scheduleOccurrences[occurrence.ID] = occurrence
	return nil
}

// replayJobPrefixRunTx gives a replay of a prefix run its listing and
// objects in the replay's transaction (ADR-20261211103408 amendment 2):
// the source's listing, finished as listed, and the objects of the replayed
// tasks under their new indexes. A source that isn't a prefix run needs
// nothing; one whose listing didn't finish listed is a conflict.
func replayJobPrefixRunTx(ctx context.Context, tx pgx.Tx, sourceRunID, runID string, sourceIndexes []int32) error {
	q := sqlc.New()
	status, err := q.JobPrefixListingStatusForReplay(ctx, tx, mustPgUUID(sourceRunID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return mapErr(err)
	}
	if status != JobPrefixListingListed {
		return ErrConflict
	}
	n, err := q.JobPrefixListingReplayCopy(ctx, tx, sqlc.JobPrefixListingReplayCopyParams{RunID: mustPgUUID(runID),
		SourceTaskIndexes: sourceIndexes, Tasks: int32(len(sourceIndexes)), SourceRunID: mustPgUUID(sourceRunID)}) //nolint:gosec // bounded by tasks per run
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	if _, err := q.JobRunObjectsReplayCopy(ctx, tx, sqlc.JobRunObjectsReplayCopyParams{RunID: mustPgUUID(runID),
		SourceTaskIndexes: sourceIndexes, SourceRunID: mustPgUUID(sourceRunID)}); err != nil {
		return mapErr(err)
	}
	return nil
}

// replayJobPrefixRunLocked is the in-memory store's form of
// replayJobPrefixRunTx; sourceIndexes[i] becomes the replay's task i.
func (m *MemStore) replayJobPrefixRunLocked(sourceRunID, runID string, sourceIndexes []int, now time.Time) error {
	st := m.jobPrefixLocked()
	source, ok := st.listings[sourceRunID]
	if !ok {
		return nil
	}
	if source.Status != JobPrefixListingListed {
		return ErrConflict
	}
	replayIndex := make(map[int]int, len(sourceIndexes))
	for i, index := range sourceIndexes {
		replayIndex[index] = i
	}
	var objects []JobRunObject
	for _, o := range st.objects[sourceRunID] {
		if i, ok := replayIndex[o.TaskIndex]; ok {
			o.TaskIndex = i
			o.LastModified = cloneTimePtr(o.LastModified)
			objects = append(objects, o)
		}
	}
	listing := source
	listing.RunID, listing.TriggerKind = runID, "manual"
	listing.ScheduledFor, listing.ScheduleRevision = nil, 0
	listing.RunRequest = append(json.RawMessage(nil), source.RunRequest...)
	listing.SelectedCount, listing.SkippedExisting, listing.Tasks = len(objects), 0, len(sourceIndexes)
	listing.Attempts, listing.ErrorCode, listing.ErrorDetail, listing.LeaseToken = 0, "", "", ""
	listing.ListingStartedAt, listing.ListedAt = cloneTimePtr(source.ListingStartedAt), cloneTimePtr(source.ListedAt)
	finished := now
	listing.CreatedAt, listing.FinishedAt = now, &finished
	st.listings[runID] = listing
	st.objects[runID] = objects
	return nil
}
