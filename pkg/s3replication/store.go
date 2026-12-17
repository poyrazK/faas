package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type Store struct{ Pool *pgxpool.Pool }

func (s Store) Claim(ctx context.Context, policyID string) (*Work, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	w := Work{Policy: Policy{ID: policyID}, Token: uuid.NewString()}
	err = tx.QueryRow(ctx, `
UPDATE object_replication_policies p
SET lease_token=$2::uuid, lease_until=now()+make_interval(secs=>$3)
FROM apps a, object_buckets src, object_buckets dst, object_bucket_versioning sv, object_bucket_versioning dv
WHERE p.id=$1::uuid AND p.enabled AND (p.lease_until IS NULL OR p.lease_until<=now())
  AND a.id=p.app_id AND a.account_id=p.account_id AND a.status<>'deleted'
  AND src.id=p.source_bucket_id AND dst.id=p.target_bucket_id
  AND src.account_id=p.account_id AND dst.account_id=p.account_id AND src.app_id=p.app_id AND dst.app_id=p.app_id
  AND src.state='ready' AND dst.state='ready' AND NOT dst.public_read
  AND src.backend_fingerprint=p.source_fingerprint AND dst.backend_fingerprint=p.target_fingerprint
  AND sv.bucket_id=src.id AND dv.bucket_id=dst.id
  AND sv.state='ready' AND dv.state='ready' AND sv.observed_status='Enabled' AND dv.observed_status='Enabled'
RETURNING p.api_base, a.slug, p.source_bucket_id::text, p.target_bucket_id::text, p.prefix`,
		policyID, w.Token, leaseDuration.Seconds()).Scan(&w.APIBase, &w.App, &w.SourceBucket, &w.TargetBucket, &w.Prefix)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = claimReplicationItem(ctx, tx, &w)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if w.plannedMultipart() {
		if _, err := tx.Exec(ctx, `
UPDATE object_replication_policies SET lease_until=now()+make_interval(secs=>$3)
WHERE id=$1::uuid AND lease_token=$2::uuid`, w.ID, w.Token, multipartLeaseDuration.Seconds()); err != nil {
			return nil, err
		}
	}
	err = tx.QueryRow(ctx, `
SELECT source_version_id::text,target_version_id::text,coalesce(target_etag,''),target_etag IS NULL
FROM object_replication_heads WHERE policy_id=$1::uuid AND object_key=$2`, policyID, w.Key).
		Scan(&w.Prior.SourceVersion, &w.Prior.TargetVersion, &w.Prior.TargetETag, &w.Prior.DeleteMarker)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return &w, tx.Commit(ctx)
}

func (s Store) ExtendMultipartLease(ctx context.Context, w Work) error {
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_policies SET lease_until=clock_timestamp()+make_interval(secs=>$3)
WHERE id=$1::uuid AND lease_token=$2::uuid AND enabled AND lease_until>clock_timestamp()`,
		w.ID, w.Token, multipartLeaseDuration.Seconds())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return err
}

func claimReplicationItem(ctx context.Context, tx pgx.Tx, w *Work) error {
	q := workdb.New()
	repair, err := q.ClaimReplicationRepair(ctx, tx, w.ID)
	switch {
	case err == nil:
		w.Repair = &RepairIdentity{ID: repair.ID, MissingTargetVersion: repair.MissingTargetVersion, Multipart: repair.IsMultipart}
		if repair.CorruptionDigest != "" {
			w.Repair.Corruption = &CorruptionRepairIdentity{
				TargetETag: repair.CorruptionTargetEtag, SHA256: repair.CorruptionDigest,
			}
		}
		w.Key, w.SourceVersion, w.ETag, w.Size = repair.ObjectKey, repair.SourceVersionID, repair.SourceEtag, repair.SizeBytes
		w.UploadID, w.Attempt, w.ConfirmedFailures = repair.UploadID, int(repair.Attempts), repair.ConfirmedFailures
		w.RetryCode, w.RetryStreak = repair.ErrorCode, repair.RetryStreak
		return readWorkCheckpoints(w, repair.PayloadProof, repair.MultipartCheckpoint)
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	row, err := q.ClaimReplicationWork(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	w.Sequence, w.Key, w.SourceVersion = row.ID, row.ObjectKey, row.SourceVersionID
	w.ETag, w.Size = row.SourceEtag, row.SizeBytes
	w.UploadID, w.DeleteReceiptID, w.DeleteMarker = row.UploadID, row.DeleteReceiptID, row.DeleteMarker
	w.Attempt, w.ConfirmedFailures = int(row.Attempts), row.ConfirmedFailures
	w.RetryCode, w.RetryStreak = row.ErrorCode, row.RetryStreak
	return readWorkCheckpoints(w, row.PayloadProof, row.MultipartCheckpoint)
}

func readWorkCheckpoints(w *Work, proof, multipart []byte) error {
	if w.UploadID != "" {
		if err := json.Unmarshal(proof, &w.Proof); err != nil {
			return errors.New("invalid replication attempt proof")
		}
	}
	if multipart != nil {
		if err := json.Unmarshal(multipart, &w.Multipart); err != nil || w.Multipart == nil {
			return errors.New("invalid replication multipart checkpoint")
		}
	}
	return nil
}

func (s Store) SaveAttempt(ctx context.Context, w Work, uploadID string, proof Proof) error {
	if !immutableID(uploadID) {
		return errors.New("invalid replication upload identity")
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	var multipart []byte
	if w.Multipart != nil {
		multipart, err = json.Marshal(w.Multipart)
		if err != nil {
			return err
		}
	}
	if w.Repair != nil {
		return s.saveRepairAttempt(ctx, workdb.SaveReplicationRepairAttemptParams{
			ID: w.Repair.ID, PolicyID: w.ID, Token: w.Token, UploadID: uploadID, Proof: raw, MultipartCheckpoint: multipart,
		})
	}
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_work w SET upload_id=$4::uuid, payload_proof=$5::jsonb, multipart_checkpoint=$6::jsonb
FROM object_replication_policies p
WHERE w.id=$2 AND w.policy_id=p.id AND p.id=$1::uuid AND p.enabled
  AND p.lease_token=$3::uuid AND p.lease_until>now() AND w.state='pending' AND w.upload_id IS NULL
  AND ((w.multipart_checkpoint IS NULL) = ($6::jsonb IS NULL))`,
		w.ID, w.Sequence, w.Token, uploadID, raw, multipart)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return err
}

func (s Store) saveRepairAttempt(ctx context.Context, attempt workdb.SaveReplicationRepairAttemptParams) error {
	q := workdb.New()
	var db workdb.DBTX = s.Pool
	var tx pgx.Tx
	if attempt.MultipartCheckpoint != nil {
		var err error
		tx, err = s.Pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		db = tx
	}
	updated, err := q.SaveReplicationRepairAttempt(ctx, db, attempt)
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrLeaseLost
	}
	if tx == nil {
		return nil
	}
	// The upload checkpoint and guard must be visible together. No worker
	// can dispatch this repair's session before the guard exists.
	updated, err = q.BindReplicationRepairMultipartGuard(ctx, tx, workdb.BindReplicationRepairMultipartGuardParams{
		ID: attempt.ID, PolicyID: attempt.PolicyID,
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrLeaseLost
	}
	return tx.Commit(ctx)
}

func (s Store) SaveDeleteAttempt(ctx context.Context, w Work, id string) error {
	if !immutableID(id) {
		return errors.New("invalid replication delete receipt identity")
	}
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_work w SET delete_receipt_id=$4::uuid
FROM object_replication_policies p
WHERE w.id=$2 AND w.policy_id=p.id AND p.id=$1::uuid AND p.enabled AND p.replicate_delete_markers
  AND p.lease_token=$3::uuid AND p.lease_until>now() AND w.state='pending'
  AND w.source_etag IS NULL AND w.delete_receipt_id IS NULL`, w.ID, w.Sequence, w.Token, id)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return err
}

func (s Store) SaveMultipartProgress(ctx context.Context, w Work) error {
	if w.Multipart == nil || (w.UploadID == "") != (w.Multipart.Preparing != nil) {
		return errors.New("invalid replication multipart progress")
	}
	raw, err := json.Marshal(w.Multipart)
	if err != nil {
		return err
	}
	if w.Repair != nil {
		updated, err := workdb.New().SaveReplicationRepairMultipartProgress(ctx, s.Pool, workdb.SaveReplicationRepairMultipartProgressParams{
			ID: w.Repair.ID, PolicyID: w.ID, Token: w.Token, UploadID: w.UploadID, Checkpoint: raw,
		})
		if err == nil && updated != 1 {
			return ErrLeaseLost
		}
		return err
	}
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_work w SET multipart_checkpoint=$5::jsonb
FROM object_replication_policies p
WHERE w.id=$2 AND w.policy_id=p.id AND p.id=$1::uuid AND p.enabled
  AND p.lease_token=$3::uuid AND p.lease_until>now() AND w.state='pending'
  AND w.upload_id IS NOT DISTINCT FROM NULLIF($4,'')::uuid
  AND ((w.multipart_checkpoint IS NULL) = ($4=''))`,
		w.ID, w.Sequence, w.Token, w.UploadID, raw)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return err
}

func (s Store) FindMultipartAttempt(ctx context.Context, w Work, proof Proof) (string, error) {
	return findMultipartAttempt(ctx, s.Pool, w, proof)
}

func findMultipartAttempt(ctx context.Context, db workdb.DBTX, w Work, proof Proof) (string, error) {
	ids, err := workdb.New().FindReplicationMultipartAttempt(ctx, db, workdb.FindReplicationMultipartAttemptParams{
		PolicyID: w.ID, ObjectKey: w.Key, Fingerprint: multipartFingerprint(w, proof),
	})
	if err != nil || len(ids) == 0 {
		return "", err
	}
	if len(ids) != 1 {
		return "", errors.New("multiple destination sessions match the prepared multipart attempt")
	}
	return ids[0], nil
}

func (s Store) Receipt(ctx context.Context, w Work) (Receipt, error) {
	var result Receipt
	err := s.Pool.QueryRow(ctx, `
SELECT r.status,r.write_phase,r.version_id,r.etag,r.bytes
FROM object_upload_completions r JOIN object_replication_policies p
  ON r.bucket_id=p.target_bucket_id AND r.account_id=p.account_id AND r.app_id=p.app_id
WHERE p.id=$1::uuid AND r.id=$2::uuid AND r.object_key=$3 AND r.bytes=$4`,
		w.ID, w.UploadID, w.Key, w.Size).
		Scan(&result.Status, &result.Phase, &result.Version, &result.ETag, &result.Size)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrReceiptMissing
	}
	return result, err
}

func (s Store) Finish(ctx context.Context, w Work, result Outcome) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Clearing the lease locks the policy until the work and head changes commit.
	tag, err := tx.Exec(ctx, `
UPDATE object_replication_policies SET lease_token=NULL,lease_until=NULL
WHERE id=$1::uuid AND lease_token=$2::uuid AND lease_until>now()`, w.ID, w.Token)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	if result.Code == "multipart_unsupported" && result.ClearAttempt && w.Multipart != nil && w.Multipart.Preparing != nil {
		// Recheck durable admissions before clearing a checkpoint left by
		// another worker. Prefer reconciliation if a session appeared.
		id, err := findMultipartAttempt(ctx, tx, w, *w.Multipart.Preparing)
		if err != nil {
			return err
		}
		if id != "" {
			result = retry("multipart_creation_pending")
			scheduleRetry(w, &result)
		}
	}
	if w.Repair != nil {
		if err := finishRepair(ctx, tx, w, result); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	q := workdb.New()
	if result.RequireUnadmittedDelete {
		// Serialize with deletion admission. Read the journal in a separate
		// statement after locking so it includes any admission that won the race.
		if _, err := q.LockReplicationDeleteAttempt(ctx, tx, workdb.LockReplicationDeleteAttemptParams{
			PolicyID: w.ID, ID: w.Sequence, ReceiptID: w.DeleteReceiptID,
		}); err != nil {
			return fmt.Errorf("lock replica delete attempt: %w", err)
		}
		admitted, err := q.ReplicationDeleteAttemptAdmitted(ctx, tx, workdb.ReplicationDeleteAttemptAdmittedParams{
			ReceiptID: w.DeleteReceiptID, BucketID: w.TargetBucket, ObjectKey: w.Key,
		})
		if err != nil {
			return fmt.Errorf("check replica delete admission: %w", err)
		}
		if admitted {
			result = retry("awaiting_delete_receipt")
			scheduleRetry(w, &result)
		}
	}
	updated, err := q.FinishReplicationWork(ctx, tx, workdb.FinishReplicationWorkParams{
		PolicyID: w.ID, ID: w.Sequence, State: result.State, ErrorCode: result.Code, TargetVersion: result.TargetVersion,
		RetrySeconds: result.RetryAfter.Seconds(), ClearAttempt: result.ClearAttempt,
		ConfirmedFailure: result.ConfirmedFailure, RetryStreak: result.RetryStreak,
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("finish replication row: %w", ErrLeaseLost)
	}
	if result.State == "completed" {
		_, err = tx.Exec(ctx, `
INSERT INTO object_replication_heads (policy_id,object_key,source_version_id,target_version_id,target_etag)
VALUES ($1::uuid,$2,$3::uuid,$4::uuid,NULLIF($5,''))
ON CONFLICT (policy_id,object_key) DO UPDATE
SET source_version_id=excluded.source_version_id,target_version_id=excluded.target_version_id,target_etag=excluded.target_etag`,
			w.ID, w.Key, w.SourceVersion, result.TargetVersion, result.TargetETag)
		if err != nil {
			return err
		}
		// A verified replica supersedes earlier unsupported revisions
		// whose writes never reached the destination.
		if err := q.SupersedeUnsupportedReplicationWork(ctx, tx, workdb.SupersedeUnsupportedReplicationWorkParams{
			PolicyID: w.ID, ObjectKey: w.Key, ReplacementID: w.Sequence,
		}); err != nil {
			return err
		}
		if err := q.SupersedeUnsupportedReplicationRepair(ctx, tx, workdb.SupersedeUnsupportedReplicationRepairParams{
			PolicyID: w.ID, ObjectKey: w.Key, ReplacementVersion: w.SourceVersion,
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func finishRepair(ctx context.Context, tx pgx.Tx, w Work, result Outcome) error {
	q := workdb.New()
	updated, err := q.FinishReplicationRepair(ctx, tx, workdb.FinishReplicationRepairParams{
		PolicyID: w.ID, ID: w.Repair.ID, State: result.State, ErrorCode: result.Code, TargetVersion: result.TargetVersion,
		RetrySeconds: result.RetryAfter.Seconds(), ClearAttempt: result.ClearAttempt,
		ConfirmedFailure: result.ConfirmedFailure, RetryStreak: result.RetryStreak,
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("finish replication repair: %w", ErrLeaseLost)
	}
	if result.State != "completed" {
		return nil
	}
	updated, err = q.ReplaceRepairedReplicationHead(ctx, tx, workdb.ReplaceRepairedReplicationHeadParams{
		PolicyID: w.ID, ID: w.Repair.ID, TargetVersion: result.TargetVersion, TargetEtag: result.TargetETag,
	})
	if err == nil && updated != 1 {
		return ErrRepairConflict
	}
	return err
}
