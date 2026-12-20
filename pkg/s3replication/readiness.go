package s3replication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/metricsdb"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const DefaultReplicaAuditMaxAge = 24 * time.Hour
const MaxReplicaReadinessKeys = 25
const replicaOpenChecksumFinding = "open_checksum_finding"
const replicaIntegrityUnavailable = "integrity_evidence_unavailable"

type ReplicaReadinessRequest struct {
	PolicyID    string
	Keys        []string
	MaxAuditAge time.Duration
	MaxBytes    int64
}

func (r ReplicaReadinessRequest) Validate() error {
	if !immutableID(r.PolicyID) {
		return errors.New("provide a canonical replication policy UUID")
	}
	if r.MaxAuditAge < time.Second || r.MaxAuditAge%time.Second != 0 || r.MaxBytes < 1 {
		return errors.New("readiness requires a positive whole-second audit age and a positive read budget")
	}
	if len(r.Keys) > MaxReplicaReadinessKeys {
		return fmt.Errorf("readiness accepts up to %d exact object keys", MaxReplicaReadinessKeys)
	}
	seen := make(map[string]bool, len(r.Keys))
	for _, key := range r.Keys {
		if !validKey(key) || seen[key] {
			return fmt.Errorf("invalid or repeated readiness key %q", key)
		}
		seen[key] = true
	}
	return nil
}

type ReplicaReadinessSample struct {
	Key                  string  `json:"key"`
	SourceVersionID      string  `json:"source_version_id,omitempty"`
	TargetVersionID      string  `json:"target_version_id,omitempty"`
	CurrentTargetVersion string  `json:"current_target_version_id,omitempty"`
	ExpectedSHA256       string  `json:"expected_sha256,omitempty"`
	ObservedSHA256       string  `json:"observed_sha256,omitempty"`
	SizeBytes            int64   `json:"size_bytes"`
	BytesRead            int64   `json:"bytes_read"`
	RequiredReadBytes    int64   `json:"required_read_bytes,omitempty"`
	ElapsedSeconds       float64 `json:"elapsed_seconds"`
	Outcome              string  `json:"outcome"`
}

type ReplicaReadinessReceipt struct {
	ReceiptVersion       int                      `json:"receipt_version"`
	PolicyID             string                   `json:"policy_id"`
	SourceBucket         string                   `json:"source_bucket_id"`
	TargetBucket         string                   `json:"target_bucket_id"`
	Prefix               string                   `json:"prefix"`
	PolicyEnabled        bool                     `json:"policy_enabled"`
	DeleteMarkersEnabled bool                     `json:"delete_markers_enabled"`
	SnapshotAt           time.Time                `json:"snapshot_at"`
	FinishedAt           time.Time                `json:"finished_at"`
	MaxAuditAgeSeconds   int64                    `json:"max_audit_age_seconds"`
	CoverageState        string                   `json:"coverage_state"`
	CoverageReasons      []string                 `json:"coverage_reasons"`
	TargetConfigured     bool                     `json:"target_configured"`
	Backfill             *BackfillStatus          `json:"backfill,omitempty"`
	SourceAudit          *SourceAuditSummary      `json:"source_audit,omitempty"`
	PendingCopies        int64                    `json:"pending_copies"`
	BlockedCopies        int64                    `json:"blocked_copies"`
	OldestCopyAt         *time.Time               `json:"oldest_copy_at,omitempty"`
	RepairQueue          RepairQueueStatus        `json:"repair_queue"`
	Integrity            *IntegritySummary        `json:"integrity,omitempty"`
	DrillState           string                   `json:"drill_state"`
	MaxReadBytes         int64                    `json:"max_read_bytes"`
	BytesRead            int64                    `json:"bytes_read"`
	Samples              []ReplicaReadinessSample `json:"samples"`
}

type ReplicaReadinessRunner struct {
	Store     Store
	Placement APIPlacement
}

type replicaReadinessHead struct {
	workdb.ListReplicationScrubHeadsRow
	openChecksumFinding bool
}

// Run gathers a read-only database snapshot and tests selected versions using
// only the destination placement. Coverage and sample results are independent.
func (r ReplicaReadinessRunner) Run(ctx context.Context, req ReplicaReadinessRequest) (ReplicaReadinessReceipt, error) {
	if err := req.Validate(); err != nil {
		return ReplicaReadinessReceipt{}, err
	}
	snapshotCtx, stopSnapshot := context.WithTimeout(ctx, 30*time.Second)
	report, target, heads, err := r.Store.replicaReadinessSnapshot(snapshotCtx, req)
	stopSnapshot()
	if err != nil {
		return ReplicaReadinessReceipt{}, err
	}
	report.evaluateCoverage(req.MaxAuditAge)
	if len(req.Keys) == 0 {
		report.FinishedAt = time.Now().UTC()
		return report, nil
	}

	targetReady := report.TargetConfigured
	if targetReady {
		preflight, stop := context.WithTimeout(ctx, auditPreflightTimeout)
		targetReady = r.Placement.Client != nil && r.Placement.CheckAuditTarget(preflight, target) == nil
		stop()
	}
	report.DrillState = "passed"
	remaining := req.MaxBytes
	verified := make(map[string]workdb.ListReplicationScrubHeadsRow, len(req.Keys))
	for _, key := range req.Keys {
		head, found := heads[key]
		var sample ReplicaReadinessSample
		switch {
		case ctx.Err() != nil:
			sample = ReplicaReadinessSample{Key: key, Outcome: "interrupted"}
		case !strings.HasPrefix(key, report.Prefix):
			sample = ReplicaReadinessSample{Key: key, Outcome: "outside_policy"}
		case !found:
			sample = ReplicaReadinessSample{Key: key, Outcome: "no_recorded_replica"}
		case head.openChecksumFinding:
			sample = replicaSampleForHead(head.ListReplicationScrubHeadsRow)
			sample.Outcome = replicaOpenChecksumFinding
		case report.Integrity == nil:
			sample = replicaSampleForHead(head.ListReplicationScrubHeadsRow)
			sample.Outcome = replicaIntegrityUnavailable
		default:
			sample = r.verifyReplicaRead(ctx, target, head.ListReplicationScrubHeadsRow, targetReady, &remaining)
		}
		if sample.Outcome == "verified" {
			verified[key] = head.ListReplicationScrubHeadsRow
		} else {
			report.DrillState = "failed"
		}
		report.BytesRead += sample.BytesRead
		report.Samples = append(report.Samples, sample)
	}
	err = r.Store.finalizeReadinessSamples(ctx, &report, verified)
	report.FinishedAt = time.Now().UTC()
	if err != nil {
		return report, err
	}
	return report, ctx.Err()
}

func (s Store) replicaReadinessSnapshot(ctx context.Context, req ReplicaReadinessRequest) (ReplicaReadinessReceipt, Policy, map[string]replicaReadinessHead, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ReplicaReadinessReceipt{}, Policy{}, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := workdb.New()
	row, err := q.ReadReplicaReadinessPolicy(ctx, tx, req.PolicyID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrPolicyUnavailable
	}
	if err != nil {
		return ReplicaReadinessReceipt{}, Policy{}, nil, err
	}
	report := ReplicaReadinessReceipt{
		ReceiptVersion: 1, PolicyID: req.PolicyID, SourceBucket: row.SourceBucket, TargetBucket: row.TargetBucket,
		Prefix: row.Prefix, PolicyEnabled: row.Enabled, DeleteMarkersEnabled: row.ReplicateDeleteMarkers, SnapshotAt: row.SnapshotAt.Time,
		MaxAuditAgeSeconds: int64(req.MaxAuditAge / time.Second), DrillState: "not_run",
		MaxReadBytes: req.MaxBytes, Samples: make([]ReplicaReadinessSample, 0, len(req.Keys)),
	}
	if row.OldestWorkAt.Valid {
		report.OldestCopyAt = &row.OldestWorkAt.Time
	}
	report.PendingCopies, report.BlockedCopies = row.Pending, row.Blocked
	report.Backfill, err = readBackfillStatus(ctx, tx, req.PolicyID)
	if err != nil {
		return report, Policy{}, nil, err
	}
	audit, err := q.ReadCompletedReplicationSourceAudit(ctx, tx, req.PolicyID)
	if err == nil {
		summary := summarizeSourceAudit(audit)
		report.SourceAudit = &summary
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return report, Policy{}, nil, err
	}
	queue, err := metricsdb.New().ReplicationRepairQueue(ctx, tx, req.PolicyID)
	if err != nil {
		return report, Policy{}, nil, err
	}
	if len(queue) != 1 {
		return report, Policy{}, nil, ErrPolicyUnavailable
	}
	report.RepairQueue = RepairQueueStatus{Ready: queue[0].Ready, Delayed: queue[0].Delayed, KeyWait: queue[0].KeyWait,
		Blocked: queue[0].Blocked, OldestReadySeconds: queue[0].OldestReadySeconds}
	if queue[0].LastVerifiedAt.Valid {
		report.RepairQueue.LastVerifiedAt = &queue[0].LastVerifiedAt.Time
	}
	report.Integrity, err = readIntegritySummary(ctx, tx, req.PolicyID)
	if err != nil {
		return report, Policy{}, nil, err
	}
	target, err := s.readAuditTarget(ctx, tx, req.PolicyID)
	if err != nil && !errors.Is(err, ErrPolicyUnavailable) {
		return report, Policy{}, nil, err
	}
	report.TargetConfigured = err == nil

	heads := make(map[string]replicaReadinessHead, len(req.Keys))
	for _, key := range req.Keys {
		if !strings.HasPrefix(key, row.Prefix) {
			continue
		}
		rows, err := q.ListReplicationScrubHeads(ctx, tx, workdb.ListReplicationScrubHeadsParams{
			PolicyID: req.PolicyID, ExactKey: key, IncludeDeleteMarker: true, PageSize: 1,
		})
		if err != nil {
			return report, Policy{}, nil, err
		}
		if len(rows) != 0 {
			heads[key] = replicaReadinessHead{ListReplicationScrubHeadsRow: rows[0]}
		}
	}
	if report.Integrity != nil && len(heads) != 0 && report.Integrity.OpenFindings != 0 {
		versions := make(map[string]string, len(heads))
		for key, head := range heads {
			versions[key] = head.TargetVersionID
		}
		blocked, err := readReplicaChecksumFindings(ctx, tx, req.PolicyID, versions)
		if err != nil {
			return report, Policy{}, nil, err
		}
		for key := range blocked {
			head := heads[key]
			head.openChecksumFinding = true
			heads[key] = head
		}
	}
	return report, target, heads, tx.Commit(ctx)
}

// Finalize completed reads against a fresh database snapshot. This bounded
// check also lets an interrupted drill publish usable proofs for completed keys.
func (s Store) finalizeReadinessSamples(ctx context.Context, report *ReplicaReadinessReceipt, verified map[string]workdb.ListReplicationScrubHeadsRow) error {
	if len(verified) == 0 {
		return nil
	}
	keys := make([]string, 0, len(verified))
	for key := range verified {
		keys = append(keys, key)
	}
	recheck, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditPreflightTimeout)
	defer cancel()
	rows, err := workdb.New().ListReplicaReadinessCompletionHeads(recheck, s.Pool, workdb.ListReplicaReadinessCompletionHeadsParams{
		PolicyID: report.PolicyID, ObjectKeys: keys,
	})
	current := make(map[string]workdb.ListReplicaReadinessCompletionHeadsRow, len(rows))
	for _, head := range rows {
		current[head.ObjectKey] = head
	}
	for i := range report.Samples {
		sample := &report.Samples[i]
		expected, checked := verified[sample.Key]
		if !checked {
			continue
		}
		head, found := current[sample.Key]
		switch {
		case err != nil:
			sample.Outcome = replicaIntegrityUnavailable
		case !found || head.SourceVersionID != expected.SourceVersionID ||
			head.TargetVersionID != expected.TargetVersionID || head.TargetEtag != expected.TargetEtag:
			sample.Outcome = "head_changed"
			sample.CurrentTargetVersion = head.TargetVersionID
		case head.ChecksumFinding:
			sample.Outcome = replicaOpenChecksumFinding
		default:
			continue
		}
		report.DrillState = "failed"
	}
	if err != nil {
		return fmt.Errorf("recheck selected replica heads and checksum findings: %w", err)
	}
	return nil
}

func readReplicaChecksumFindings(ctx context.Context, db workdb.DBTX, policyID string, versions map[string]string) (map[string]bool, error) {
	args := workdb.ListReplicaReadinessChecksumFindingsParams{
		PolicyID: policyID, ObjectKeys: make([]string, 0, len(versions)), TargetVersionIds: make([]string, 0, len(versions)),
	}
	for key, version := range versions {
		args.ObjectKeys = append(args.ObjectKeys, key)
		args.TargetVersionIds = append(args.TargetVersionIds, version)
	}
	rows, err := workdb.New().ListReplicaReadinessChecksumFindings(ctx, db, args)
	if err != nil {
		return nil, fmt.Errorf("read selected replica checksum findings: %w", err)
	}
	blocked := make(map[string]bool, len(rows))
	for _, row := range rows {
		if versions[row.ObjectKey] == row.TargetVersionID {
			blocked[row.ObjectKey] = true
		}
	}
	return blocked, nil
}

func (r *ReplicaReadinessReceipt) evaluateCoverage(maxAge time.Duration) {
	var unknown, gaps []string
	backfillComplete := r.Backfill != nil && r.Backfill.EnumerationCompletedAt != nil
	if !backfillComplete {
		unknown = append(unknown, "backfill_incomplete")
	}
	if r.SourceAudit == nil {
		unknown = append(unknown, "source_audit_missing")
	} else {
		audit := r.SourceAudit
		if backfillComplete && audit.StartedAt.Before(*r.Backfill.EnumerationCompletedAt) {
			unknown = append(unknown, "source_audit_precedes_backfill")
		}
		if audit.StartedAt.After(r.SnapshotAt) || r.SnapshotAt.Sub(audit.StartedAt) > maxAge {
			unknown = append(unknown, "source_audit_stale")
		}
		if audit.Partial {
			unknown = append(unknown, "source_audit_partial")
		}
		if audit.Unverified > 0 || audit.Deferred > 0 || audit.CurrentSkipped > 0 {
			unknown = append(unknown, "source_audit_inconclusive")
		}
		if audit.Gaps > 0 || audit.Blocked > 0 || audit.Queued > 0 {
			gaps = append(gaps, "source_audit_coverage_gaps")
		}
	}
	if !r.TargetConfigured {
		unknown = append(unknown, "target_placement_unavailable")
	}
	if r.PendingCopies > 0 || r.BlockedCopies > 0 {
		gaps = append(gaps, "copy_work_outstanding")
	}
	if q := r.RepairQueue; q.Ready > 0 || q.Delayed > 0 || q.KeyWait > 0 || q.Blocked > 0 {
		gaps = append(gaps, "repair_work_outstanding")
	}
	if r.Integrity == nil {
		unknown = append(unknown, "integrity_evidence_unavailable")
	} else if r.Integrity.OpenFindings > 0 {
		gaps = append(gaps, "open_integrity_findings")
	}
	r.CoverageReasons = append(make([]string, 0, len(unknown)+len(gaps)), unknown...)
	r.CoverageReasons = append(r.CoverageReasons, gaps...)
	switch {
	case len(unknown) != 0:
		r.CoverageState = "unknown"
	case len(gaps) != 0:
		r.CoverageState = "gaps"
	default:
		r.CoverageState = "covered_at_audit"
	}
}

func replicaSampleForHead(head workdb.ListReplicationScrubHeadsRow) ReplicaReadinessSample {
	return ReplicaReadinessSample{
		Key: head.ObjectKey, SourceVersionID: head.SourceVersionID, TargetVersionID: head.TargetVersionID,
		SizeBytes: head.SizeBytes, ExpectedSHA256: head.Sha256,
	}
}

func (r ReplicaReadinessRunner) verifyReplicaRead(ctx context.Context, target Policy, head workdb.ListReplicationScrubHeadsRow,
	targetReady bool, remaining *int64,
) (sample ReplicaReadinessSample) {
	started := time.Now()
	defer func() { sample.ElapsedSeconds = time.Since(started).Seconds() }()
	sample = replicaSampleForHead(head)
	if !targetReady {
		sample.Outcome = "replica_unavailable"
		return sample
	}
	readCtx, cancel := context.WithTimeout(ctx, replicaReadTimeout(head.SizeBytes))
	defer cancel()
	current, err := r.Placement.Current(readCtx, target.App, target.TargetBucket, head.ObjectKey)
	if err != nil {
		sample.Outcome = "replica_unavailable"
		return sample
	}
	sample.CurrentTargetVersion = current.ID
	switch {
	case current.ID == "":
		sample.Outcome = "missing"
	case current.Deleted:
		sample.Outcome = "delete_marker"
	case current.ID != head.TargetVersionID || current.ETag != head.TargetEtag:
		sample.Outcome = "head_changed"
	case !hasScrubProof(head):
		sample.Outcome = "unproven"
	case head.SizeBytes+1 > *remaining:
		sample.Outcome, sample.RequiredReadBytes = "budget_exceeded", head.SizeBytes+1
	}
	if sample.Outcome != "" {
		return sample
	}

	*remaining -= head.SizeBytes + 1
	var bytesRead scrubByteCounter
	digest, err := r.Placement.read(readCtx, target.App, target.TargetBucket, head.ObjectKey,
		head.TargetVersionID, head.TargetEtag, head.SizeBytes, &bytesRead)
	sample.BytesRead, sample.ObservedSHA256 = int64(bytesRead), digest
	switch {
	case errors.Is(err, errRevisionChanged):
		sample.Outcome = "read_revision_unverified"
	case err != nil:
		sample.Outcome = "unverified"
	case digest != head.Sha256:
		sample.Outcome = "checksum_mismatch"
	default:
		latest, err := r.Placement.Current(readCtx, target.App, target.TargetBucket, head.ObjectKey)
		if err != nil {
			sample.Outcome = "unverified"
		} else if latest != current {
			sample.CurrentTargetVersion, sample.Outcome = latest.ID, "head_changed"
		} else {
			sample.Outcome = "verified"
		}
	}
	return sample
}
