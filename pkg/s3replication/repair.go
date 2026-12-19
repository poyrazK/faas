package s3replication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

var (
	ErrRepairUnavailable = errors.New("repair requires a missing data version from a completed audit that still matches the recorded replica")
	ErrRepairKeyBusy     = errors.New("replication work already owns this key")
	ErrRepairConflict    = errors.New("replication repair conflicts with the current bucket state")
	errRepairSizeLimit   = errors.New("replication repair supports objects up to 1 GiB")
)

type RepairRequest struct {
	PolicyID, AuditID, Key string
}

func (r RepairRequest) Validate() error {
	if !immutableID(r.PolicyID) || !immutableID(r.AuditID) || !validKey(r.Key) {
		return errors.New("provide canonical policy and audit UUIDs and a valid object key")
	}
	return nil
}

type RepairResult struct {
	ID                   string     `json:"id,omitempty"`
	PolicyID             string     `json:"policy_id"`
	AuditID              string     `json:"audit_id,omitempty"`
	ScrubID              string     `json:"scrub_id,omitempty"`
	Key                  string     `json:"key"`
	SourceVersion        string     `json:"source_version_id"`
	MissingTargetVersion string     `json:"missing_target_version_id,omitempty"`
	DamagedTargetVersion string     `json:"damaged_target_version_id,omitempty"`
	TargetVersion        string     `json:"target_version_id,omitempty"`
	Size                 int64      `json:"size_bytes"`
	State                string     `json:"state"`
	Code                 string     `json:"code,omitempty"`
	Attempts             int32      `json:"attempts"`
	ConfirmedFailures    int32      `json:"confirmed_failures"`
	NextRetryAt          *time.Time `json:"next_retry_at,omitempty"`
	Automatic            bool       `json:"automatic,omitempty"`
	enqueued             bool
}

type RepairRunner struct {
	Store     Store
	Placement Placement
}

type repairCandidate struct {
	Policy
	Key, SourceVersion, ETag, MissingTargetVersion string
	Size                                           int64
}

func (r RepairRunner) Plan(ctx context.Context, req RepairRequest, apply bool) (RepairResult, error) {
	if err := req.Validate(); err != nil {
		return RepairResult{}, err
	}
	existing, err := findRepair(ctx, r.Store.Pool, req)
	if err == nil {
		return summarizeRepair(existing), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, err
	}
	candidate, err := readRepairCandidate(ctx, r.Store.Pool, req)
	if err != nil {
		return RepairResult{}, err
	}
	if err := r.Placement.CheckVersioning(ctx, candidate.Policy); err != nil {
		return RepairResult{}, fmt.Errorf("check repair placements: %w", err)
	}
	source, err := r.Placement.Current(ctx, candidate.App, candidate.SourceBucket, candidate.Key)
	if err != nil {
		return RepairResult{}, fmt.Errorf("read repair source: %w", err)
	}
	if source.ID != candidate.SourceVersion || source.Deleted || source.ETag != candidate.ETag {
		return RepairResult{}, fmt.Errorf("%w: source version is no longer current", ErrRepairConflict)
	}
	work := Work{Policy: candidate.Policy, Key: candidate.Key, Repair: &RepairIdentity{MissingTargetVersion: candidate.MissingTargetVersion}}
	if outcome := checkRepairDestination(ctx, r.Placement, work); outcome.State != "" {
		if outcome.State == "blocked" {
			return RepairResult{}, fmt.Errorf("%w: destination has a current version or retains the recorded copy", ErrRepairConflict)
		}
		return RepairResult{}, errors.New("could not verify that the repair destination is empty")
	}
	if apply {
		return r.Store.enqueueRepair(ctx, req, candidate)
	}
	return RepairResult{PolicyID: req.PolicyID, AuditID: req.AuditID, Key: candidate.Key, SourceVersion: candidate.SourceVersion,
		MissingTargetVersion: candidate.MissingTargetVersion, Size: candidate.Size, State: "eligible"}, nil
}

func checkRepairDestination(ctx context.Context, placement Placement, work Work) Outcome {
	target, err := placement.Current(ctx, work.App, work.TargetBucket, work.Key)
	if err != nil {
		return retry("destination_unavailable")
	}
	if target.ID != "" || target.Deleted || target.ETag != "" {
		return blocked("destination_conflict")
	}
	exists, err := placement.HasVersion(ctx, work.App, work.TargetBucket, work.Key, work.Repair.MissingTargetVersion, false)
	if err != nil {
		return retry("destination_unavailable")
	}
	if exists {
		return blocked("destination_conflict")
	}
	return Outcome{}
}

func readRepairCandidate(ctx context.Context, db workdb.DBTX, req RepairRequest) (repairCandidate, error) {
	row, err := workdb.New().ReadReplicationRepairCandidate(ctx, db, workdb.ReadReplicationRepairCandidateParams{
		PolicyID: req.PolicyID, AuditID: req.AuditID, ObjectKey: req.Key,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return repairCandidate{}, ErrRepairUnavailable
	}
	if err != nil {
		return repairCandidate{}, err
	}
	if row.KeyBusy {
		return repairCandidate{}, ErrRepairKeyBusy
	}
	if row.SizeBytes < 0 || row.SizeBytes > MaxPilotObjectBytes {
		return repairCandidate{}, errRepairSizeLimit
	}
	return repairCandidate{
		Policy: Policy{ID: req.PolicyID, APIBase: row.ApiBase, App: row.Slug, SourceBucket: row.SourceBucket, TargetBucket: row.TargetBucket},
		Key:    row.ObjectKey, SourceVersion: row.SourceVersionID, ETag: row.SourceEtag,
		MissingTargetVersion: row.MissingTargetVersion, Size: row.SizeBytes,
	}, nil
}

func findRepair(ctx context.Context, db workdb.DBTX, req RepairRequest) (workdb.ObjectReplicationRepair, error) {
	row, err := workdb.New().FindReplicationRepair(ctx, db, workdb.FindReplicationRepairParams{
		PolicyID: req.PolicyID, AuditID: req.AuditID, ObjectKey: req.Key,
	})
	return row.ObjectReplicationRepair, err
}

func summarizeRepair(row workdb.ObjectReplicationRepair) RepairResult {
	job := RepairResult{
		ID: row.ID.String(), PolicyID: row.PolicyID.String(), AuditID: row.AuditID.String(), Key: row.ObjectKey,
		SourceVersion: row.SourceVersionID.String(), MissingTargetVersion: row.MissingTargetVersionID.String(),
		TargetVersion: row.TargetVersionID.String(), Size: row.SizeBytes, State: row.State, Code: row.ErrorCode,
		Attempts: row.Attempts, ConfirmedFailures: row.ConfirmedFailures, Automatic: row.Automatic,
	}
	available := row.AvailableAt
	if row.ScrubID.Valid {
		job.ScrubID = row.ScrubID.String()
		job.DamagedTargetVersion, job.MissingTargetVersion = job.MissingTargetVersion, ""
		available = row.CorruptionAvailableAt
	}
	if row.MultipartSizeBytes.Valid {
		job.Size = row.MultipartSizeBytes.Int64
		available = row.MultipartAvailableAt
	}
	if row.MultipartCorruptionSizeBytes.Valid {
		job.Size = row.MultipartCorruptionSizeBytes.Int64
		available = row.MultipartCorruptionAvailableAt
	}
	if row.State == "pending" && available.Valid {
		job.NextRetryAt = &available.Time
	}
	return job
}

func (s Store) enqueueRepair(ctx context.Context, req RepairRequest, candidate repairCandidate) (RepairResult, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return RepairResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := workdb.New()
	if _, err := q.LockReplicationRepairPolicy(ctx, tx, req.PolicyID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrPolicyUnavailable
		}
		return RepairResult{}, err
	}
	existing, err := findRepair(ctx, tx, req)
	if err == nil {
		return summarizeRepair(existing), tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, err
	}
	current, err := readRepairCandidate(ctx, tx, req)
	if err != nil {
		return RepairResult{}, err
	}
	if current != candidate {
		return RepairResult{}, ErrRepairUnavailable
	}
	row, err := q.InsertReplicationRepair(ctx, tx, workdb.InsertReplicationRepairParams{
		ID: uuid.NewString(), PolicyID: req.PolicyID, AuditID: req.AuditID, ObjectKey: candidate.Key,
		SourceVersionID: candidate.SourceVersion, SourceEtag: candidate.ETag, SizeBytes: candidate.Size,
		MissingTargetVersionID: candidate.MissingTargetVersion,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, ErrRepairKeyBusy
	}
	if err != nil {
		return RepairResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RepairResult{}, err
	}
	result := summarizeRepair(row)
	result.enqueued = true
	return result, nil
}
