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

const corruptionRepairControlTimeout = 30 * time.Second

var errCorruptionRepairUnavailable = errors.New("corruption repair requires a completed scrub mismatch and proof for the recorded replica")
var errCorruptionRepairSize = errors.New("corruption repair supports pilot objects up to 1 GiB")

type CorruptionRepairRequest struct {
	PolicyID, ScrubID, Key string
}

func (r CorruptionRepairRequest) Validate() error {
	if !immutableID(r.PolicyID) || !immutableID(r.ScrubID) || !validKey(r.Key) {
		return errors.New("provide canonical policy and scrub UUIDs and a valid object key")
	}
	return nil
}

type corruptionRepairCandidate struct {
	Policy
	Key, SourceVersion, SourceETag, DamagedVersion string
	Size                                           int64
	Proof                                          CorruptionRepairIdentity
}

func (r RepairRunner) PlanCorruption(ctx context.Context, req CorruptionRepairRequest, apply bool) (RepairResult, error) {
	if err := req.Validate(); err != nil {
		return RepairResult{}, err
	}
	return r.planCorruption(ctx, req, apply, nil, "")
}

func (r RepairRunner) planCorruption(ctx context.Context, req CorruptionRepairRequest, apply bool, remaining *int64, autoToken string) (RepairResult, error) {
	preflight, stopPreflight := context.WithTimeout(ctx, corruptionRepairControlTimeout)
	defer stopPreflight()
	existing, err := findCorruptionRepair(preflight, r.Store.Pool, req)
	if err == nil {
		return summarizeRepair(existing), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, err
	}
	candidate, err := readCorruptionRepairCandidate(preflight, r.Store.Pool, req)
	if err != nil {
		return RepairResult{}, err
	}
	if err := r.Placement.CheckVersioning(preflight, candidate.Policy); err != nil {
		return RepairResult{}, fmt.Errorf("check corruption repair placements: %w", err)
	}
	source, err := r.Placement.Current(preflight, candidate.App, candidate.SourceBucket, candidate.Key)
	if err != nil {
		return RepairResult{}, fmt.Errorf("read corruption repair source: %w", err)
	}
	if source.ID != candidate.SourceVersion || source.Deleted || source.ETag != candidate.SourceETag {
		return RepairResult{}, fmt.Errorf("%w: the source version has changed", ErrRepairConflict)
	}
	stopPreflight()
	if remaining != nil {
		// Stage can read one extra byte to detect an oversized response.
		reserved := candidate.Size + 1
		if reserved > *remaining {
			return RepairResult{}, &corruptionRepairReadBudgetExceeded{required: reserved}
		}
		*remaining -= reserved
	}
	readCtx, stopRead := context.WithTimeout(ctx, replicaReadTimeout(candidate.Size))
	staged, err := r.Placement.Stage(readCtx, Work{
		Policy: candidate.Policy, Key: candidate.Key, SourceVersion: candidate.SourceVersion,
		ETag: candidate.SourceETag, Size: candidate.Size,
	})
	stopRead()
	if err != nil {
		return RepairResult{}, fmt.Errorf("verify corruption repair source: %w", err)
	}
	defer staged.Close()
	if staged.Proof.SHA256 != candidate.Proof.SHA256 {
		return RepairResult{}, fmt.Errorf("%w: source SHA-256 differs from the saved replica proof", ErrRepairConflict)
	}

	admission, stopAdmission := context.WithTimeout(ctx, corruptionRepairControlTimeout)
	defer stopAdmission()
	target, err := r.Placement.Current(admission, candidate.App, candidate.TargetBucket, candidate.Key)
	if err != nil {
		return RepairResult{}, fmt.Errorf("read damaged replica head: %w", err)
	}
	if target.Deleted || target.ID != candidate.DamagedVersion || target.ETag != candidate.Proof.TargetETag {
		return RepairResult{}, fmt.Errorf("%w: the damaged replica must still be current", ErrRepairConflict)
	}
	if apply {
		return r.Store.enqueueCorruptionRepair(admission, req, candidate, autoToken)
	}
	return RepairResult{
		PolicyID: req.PolicyID, ScrubID: req.ScrubID, Key: candidate.Key, SourceVersion: candidate.SourceVersion,
		DamagedTargetVersion: candidate.DamagedVersion, Size: candidate.Size, State: "eligible",
	}, nil
}

func readCorruptionRepairCandidate(ctx context.Context, db workdb.DBTX, req CorruptionRepairRequest) (corruptionRepairCandidate, error) {
	q := workdb.New()
	row, err := q.ReadReplicationCorruptionRepairCandidate(ctx, db, workdb.ReadReplicationCorruptionRepairCandidateParams{
		PolicyID: req.PolicyID, ScrubID: req.ScrubID, ObjectKey: req.Key,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return corruptionRepairCandidate{}, errCorruptionRepairUnavailable
	}
	if err != nil {
		return corruptionRepairCandidate{}, err
	}
	if row.KeyBusy {
		return corruptionRepairCandidate{}, ErrRepairKeyBusy
	}
	if row.SizeBytes < 0 || row.SizeBytes > MaxPilotObjectBytes {
		return corruptionRepairCandidate{}, errCorruptionRepairSize
	}
	heads, err := q.ListReplicationScrubHeads(ctx, db, workdb.ListReplicationScrubHeadsParams{
		PolicyID: req.PolicyID, ExactKey: row.ObjectKey, PageSize: 1,
	})
	if err != nil {
		return corruptionRepairCandidate{}, err
	}
	if len(heads) != 1 || !hasScrubProof(heads[0]) || heads[0].SourceVersionID != row.SourceVersionID ||
		heads[0].TargetVersionID != row.DamagedTargetVersion || heads[0].TargetEtag != row.TargetEtag ||
		heads[0].SizeBytes != row.SizeBytes {
		return corruptionRepairCandidate{}, errCorruptionRepairUnavailable
	}
	return corruptionRepairCandidate{
		Policy: Policy{
			ID: req.PolicyID, APIBase: row.ApiBase, App: row.Slug, Prefix: row.Prefix,
			SourceBucket: row.SourceBucket, TargetBucket: row.TargetBucket,
		},
		Key: row.ObjectKey, SourceVersion: row.SourceVersionID, SourceETag: row.SourceEtag,
		DamagedVersion: row.DamagedTargetVersion, Size: row.SizeBytes,
		Proof: CorruptionRepairIdentity{TargetETag: row.TargetEtag, SHA256: heads[0].Sha256},
	}, nil
}

func findCorruptionRepair(ctx context.Context, db workdb.DBTX, req CorruptionRepairRequest) (workdb.ObjectReplicationRepair, error) {
	row, err := workdb.New().FindReplicationCorruptionRepair(ctx, db, workdb.FindReplicationCorruptionRepairParams{
		PolicyID: req.PolicyID, ScrubID: req.ScrubID, ObjectKey: req.Key,
	})
	return row.ObjectReplicationRepair, err
}

func (s Store) enqueueCorruptionRepair(ctx context.Context, req CorruptionRepairRequest, candidate corruptionRepairCandidate, autoToken string) (RepairResult, error) {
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
	existing, err := findCorruptionRepair(ctx, tx, req)
	if err == nil {
		return summarizeRepair(existing), tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, err
	}
	current, err := readCorruptionRepairCandidate(ctx, tx, req)
	if err != nil {
		return RepairResult{}, err
	}
	if current != candidate {
		return RepairResult{}, errCorruptionRepairUnavailable
	}
	var admission workdb.LockAutomaticReplicationRepairAdmissionRow
	if autoToken != "" {
		admission, err = q.LockAutomaticReplicationRepairAdmission(ctx, tx, workdb.LockAutomaticReplicationRepairAdmissionParams{
			PolicyID: req.PolicyID, ScrubID: req.ScrubID, Token: autoToken,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return RepairResult{}, errAutomaticRepairAdmissionClosed
		}
		if err != nil {
			return RepairResult{}, fmt.Errorf("check automatic repair admission: %w", err)
		}
		if used, limit := len(admission.RecentAdmissions), int(admission.HourlyLimit); used >= limit {
			return RepairResult{}, &automaticRepairRateWait{until: admission.RecentAdmissions[used-limit].Time.Add(time.Hour)}
		}
	}
	row, err := q.InsertReplicationCorruptionRepair(ctx, tx, workdb.InsertReplicationCorruptionRepairParams{
		ID: uuid.NewString(), PolicyID: req.PolicyID, ScrubID: req.ScrubID, ObjectKey: candidate.Key,
		SourceVersionID: candidate.SourceVersion, SourceEtag: candidate.SourceETag, SizeBytes: candidate.Size,
		DamagedTargetVersion: candidate.DamagedVersion, Sha256: candidate.Proof.SHA256, TargetEtag: candidate.Proof.TargetETag,
		Automatic: autoToken != "",
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RepairResult{}, ErrRepairKeyBusy
	}
	if err != nil {
		return RepairResult{}, err
	}
	if autoToken != "" {
		rows, err := q.RecordAutomaticReplicationRepairAdmission(ctx, tx, workdb.RecordAutomaticReplicationRepairAdmissionParams{
			PolicyID: req.PolicyID, Token: autoToken, RecentAdmissions: admission.RecentAdmissions,
		})
		if err != nil {
			return RepairResult{}, fmt.Errorf("record automatic repair admission: %w", err)
		}
		if rows != 1 {
			return RepairResult{}, errAutomaticRepairAdmissionClosed
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return RepairResult{}, err
	}
	result := summarizeRepair(row)
	result.enqueued = true
	return result, nil
}
