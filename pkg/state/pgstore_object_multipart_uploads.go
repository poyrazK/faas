package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ ObjectMultipartRecoveryStore = (*PgStore)(nil)
var _ ObjectFixedMultipartAdmissionStore = (*PgStore)(nil)

func objectMultipartFromSQL(row sqlc.ObjectStorageMultipartUpload) (ObjectMultipartUpload, error) {
	upload := ObjectMultipartUpload{
		ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID), BucketID: pgUUIDString(row.BucketID),
		Key: row.ObjectKey, SizeBytes: row.SizeBytes, PartSizeBytes: row.PartSizeBytes, PartCount: row.PartCount, PartRevision: row.PartRevision,
		ContentType: row.ContentType, ProviderUploadID: row.ProviderUploadID, State: row.State,
		ExpiresAt: row.ExpiresAt.Time, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time,
		LeaseToken: row.LeaseToken.String, LeaseUntil: row.LeaseUntil.Time, RetryAt: row.RetryAt.Time,
		AttemptCount: row.AttemptCount, LastErrorCode: row.LastErrorCode, recoveryFirstFailedAt: row.RecoveryFirstFailedAt.Time,
		CompletionConditions: api.ObjectWriteConditions{IfMatch: row.CompletionIfMatch, IfNoneMatch: row.CompletionIfNoneMatch}, CompletionErrorCode: row.CompletionErrorCode,
		CompletionETag: row.CompletionEtag, CompletionVersionID: row.CompletionVersionID,
		CompletionRecoveryCursor: row.CompletionRecoveryCursor, CompletionVersionsObserved: row.CompletionVersionsObserved, CompletionDispatched: row.CompletionDispatched,
		PartURLUnsafeUntil: row.PartUrlUnsafeUntil.Time, FixedAdmission: row.FixedAdmission, EncryptionDefaultRevision: row.EncryptionDefaultRevision,
	}
	if err := json.Unmarshal(row.ChecksumSnapshot, &upload.Checksum); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err := json.Unmarshal(row.ObjectMetadata, &upload.Metadata); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err := json.Unmarshal(row.CompletionParts, &upload.Parts); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if row.LifecycleScanID.Valid {
		if err := json.Unmarshal(row.LifecycleBinding, &upload.LifecycleAbort); err != nil {
			return ObjectMultipartUpload{}, err
		}
	}
	var encryptionErr error
	upload.Encryption, encryptionErr = encryptionSnapshotFromJSON(row.EncryptionSnapshot, upload.AccountID)
	if encryptionErr == nil {
		upload.Protection, encryptionErr = protectionSnapshotFromJSON(row.ProtectionSnapshot)
	}
	if encryptionErr != nil {
		return ObjectMultipartUpload{}, encryptionErr
	}
	if upload.Parts == nil {
		upload.Parts = []api.ObjectMultipartCompletedPart{}
	}
	return upload, nil
}

func multipartPartsJSON(parts []api.ObjectMultipartCompletedPart) ([]byte, error) {
	if parts == nil {
		parts = []api.ObjectMultipartCompletedPart{}
	}
	return json.Marshal(parts)
}

func multipartMetadataJSON(metadata ObjectMultipartMetadata) ([]byte, error) {
	return json.Marshal(metadata)
}

func (s *PgStore) ReserveObjectMultipartUpload(ctx context.Context, upload ObjectMultipartUpload, limit int) (ObjectMultipartUpload, error) {
	return s.reserveObjectMultipart(ctx, upload, limit, nil)
}

func (s *PgStore) ReserveAdmittedObjectMultipartUpload(ctx context.Context, upload ObjectMultipartUpload, limit int, policy api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	return s.reserveObjectMultipart(ctx, upload, limit, &policy)
}

func (s *PgStore) reserveObjectMultipart(ctx context.Context, upload ObjectMultipartUpload, limit int, policy *api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	if !validNodeSettlementEnrollment(upload.ID, upload.QueueNodeSettlement) ||
		policy == nil && (upload.Metadata.ResumeFingerprint != "" || !upload.Metadata.WriteConditions().Empty()) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	unknownSize := upload.SizeBytes == 0 && upload.PartSizeBytes == 0 && upload.PartCount == 0
	knownSize := upload.SizeBytes > 0 && upload.PartSizeBytes > 0 && upload.PartCount > 0
	if !upload.Checksum.Initial() || !upload.Protection.ValidInput() || upload.EncryptionDefaultRevision != 0 || upload.FixedAdmission || policy != nil && !validFixedMultipartLayout(upload) || upload.ID == "" || upload.Key == "" || !unknownSize && !knownSize || upload.SizeBytes < 0 || upload.SizeBytes > api.MaxObjectUploadBytes || upload.PartSizeBytes < 0 || upload.PartSizeBytes > api.MaxObjectSinglePutBytes || upload.PartCount < 0 || upload.PartCount > api.MaxMultipartParts || upload.ExpiresAt.IsZero() || limit < 1 || !emptyInitialMultipartResult(upload) || !upload.Encryption.ValidFor(upload.AccountID) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	// Both public and fixed admissions must lock the account before the bucket.
	// Otherwise insertion's account FK lock can deadlock with configuration.
	if _, err = lockObjectUsageScope(ctx, tx, mustPgUUID(upload.AccountID), mustPgUUID(upload.BucketID)); err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	if policy != nil {
		upload.FixedAdmission = true
	}
	_, err = q.ObjectMultipartLockBucket(ctx, tx, sqlc.ObjectMultipartLockBucketParams{
		ID: mustPgUUID(upload.BucketID), AccountID: mustPgUUID(upload.AccountID), AppID: mustPgUUID(upload.AppID),
	})
	if err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	old, err := q.ObjectMultipartByKey(ctx, tx, sqlc.ObjectMultipartByKeyParams{
		AccountID: mustPgUUID(upload.AccountID), AppID: mustPgUUID(upload.AppID), BucketID: mustPgUUID(upload.BucketID), ObjectKey: upload.Key,
	})
	if err == nil {
		out, convertErr := objectMultipartFromSQL(old)
		if convertErr != nil {
			return ObjectMultipartUpload{}, convertErr
		}
		if out.Metadata.ResumeFingerprint != upload.Metadata.ResumeFingerprint {
			return ObjectMultipartUpload{}, ErrObjectMultipartResumeMismatch
		}
		if out.Checksum.Policy != upload.Checksum.Policy || out.SizeBytes != upload.SizeBytes || out.ContentType != upload.ContentType || !equalObjectMultipartMetadata(out.Metadata, upload.Metadata) || !sameMultipartProtectionRequest(out, upload.Protection) || !sameMultipartEncryptionRequest(out, upload.Encryption) {
			return ObjectMultipartUpload{}, ErrConflict
		}
		return out, mapErr(tx.Commit(ctx))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ObjectMultipartUpload{}, err
	}
	if err := checkObjectUploadCaptureAdmissionTx(ctx, tx, upload.AccountID, upload.AppID, upload.BucketID); err != nil {
		return ObjectMultipartUpload{}, err
	}
	count, err := q.ObjectMultipartCount(ctx, tx, mustPgUUID(upload.BucketID))
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if count >= int64(limit) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	checksum, err := json.Marshal(upload.Checksum)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	metadata, err := multipartMetadataJSON(upload.Metadata)
	if err != nil || len(metadata) > 32768 {
		return ObjectMultipartUpload{}, ErrConflict
	}
	upload.Encryption, upload.EncryptionDefaultRevision, err = captureObjectBucketDefaultSQL(ctx, tx, upload.BucketID, upload.Encryption)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	upload.Protection, err = captureObjectWriteProtectionSQL(ctx, tx, upload.BucketID, upload.Protection)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	protection, err := protectionSnapshotJSON(upload.Protection)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	encryption, err := encryptionSnapshotJSON(upload.Encryption)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	row, err := q.ObjectMultipartInsert(ctx, tx, sqlc.ObjectMultipartInsertParams{ChecksumSnapshot: checksum,
		ID: mustPgUUID(upload.ID), AccountID: mustPgUUID(upload.AccountID), AppID: mustPgUUID(upload.AppID), BucketID: mustPgUUID(upload.BucketID),
		ObjectKey: upload.Key, SizeBytes: upload.SizeBytes, PartSizeBytes: upload.PartSizeBytes, PartCount: upload.PartCount,
		ContentType: upload.ContentType, ObjectMetadata: metadata, ProtectionSnapshot: protection, EncryptionSnapshot: encryption, FixedAdmission: upload.FixedAdmission, EncryptionDefaultRevision: upload.EncryptionDefaultRevision, ExpiresAt: pgtype.Timestamptz{Time: upload.ExpiresAt, Valid: true},
	})
	if err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	out, err := objectMultipartFromSQL(row)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if policy != nil {
		if err = admitObjectWriteSourceTx(ctx, tx, out.AccountID, out.BucketID, out.Key, out.SizeBytes, true, *policy, out.ID, false, out.ID); err != nil {
			return ObjectMultipartUpload{}, err
		}
	}
	if err = enrollObjectNodeSettlementTx(ctx, tx, upload.ID, upload.AccountID, upload.AppID, upload.BucketID, "multipart", upload.QueueNodeSettlement); err != nil {
		return ObjectMultipartUpload{}, err
	}
	return out, mapErr(tx.Commit(ctx))
}

func (s *PgStore) GetObjectMultipartUpload(ctx context.Context, account, app, bucket, id string) (ObjectMultipartUpload, error) {
	row, err := sqlc.New().ObjectMultipartGet(ctx, s.pool, sqlc.ObjectMultipartGetParams{
		AccountID: mustPgUUID(account), AppID: mustPgUUID(app), BucketID: mustPgUUID(bucket), ID: mustPgUUID(id),
	})
	if err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	return objectMultipartFromSQL(row)
}

func (s *PgStore) ListObjectMultipartUploads(ctx context.Context, account, app, bucket string, limit int32, cursor string) ([]ObjectMultipartUpload, string, error) {
	if limit < 1 || limit > 100 {
		return nil, "", ErrConflict
	}
	cursorID := pgtype.UUID{Valid: true}
	if cursor != "" {
		cursorID = mustPgUUID(cursor)
		if !cursorID.Valid {
			return nil, "", ErrConflict
		}
	}
	rows, err := sqlc.New().ObjectMultipartList(ctx, s.pool, sqlc.ObjectMultipartListParams{
		AccountID: mustPgUUID(account), AppID: mustPgUUID(app), BucketID: mustPgUUID(bucket), ID: cursorID, PageLimit: limit + 1,
	})
	if err != nil {
		return nil, "", mapErr(err)
	}
	next := ""
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next = pgUUIDString(rows[len(rows)-1].ID)
	}
	out := make([]ObjectMultipartUpload, 0, len(rows))
	for _, row := range rows {
		upload, convertErr := objectMultipartFromSQL(row)
		if convertErr != nil {
			return nil, "", convertErr
		}
		out = append(out, upload)
	}
	return out, next, nil
}

func (s *PgStore) ClaimObjectMultipartUpload(ctx context.Context, account, app, bucket, id, token, operation string, parts []api.ObjectMultipartCompletedPart, recovery bool) (ObjectMultipartUpload, error) {
	return s.claimObjectMultipartUpload(ctx, account, app, bucket, id, token, operation, parts, recovery, "")
}

func (s *PgStore) ClaimObjectMultipartRecovery(ctx context.Context, candidate ObjectMultipartRecoveryCandidate, token string) (ObjectMultipartUpload, error) {
	if candidate.BackendID == "" || token == "" || len(token) > 128 {
		return ObjectMultipartUpload{}, ErrConflict
	}
	u := candidate.Upload
	return s.claimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, token, candidate.operation(), u.Parts, true, candidate.BackendID)
}

func (s *PgStore) claimObjectMultipartUpload(ctx context.Context, account, app, bucket, id, token, operation string, parts []api.ObjectMultipartCompletedPart, recovery bool, backendID string) (ObjectMultipartUpload, error) {
	if token == "" || !validObjectMultipartOperation(operation) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	rawParts, err := multipartPartsJSON(parts)
	if err != nil {
		return ObjectMultipartUpload{}, ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	if _, err = q.ObjectMultipartCapacityLock(ctx, tx, sqlc.ObjectMultipartCapacityLockParams{ID: mustPgUUID(id), AccountID: mustPgUUID(account), BucketID: mustPgUUID(bucket)}); err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	if ObjectMultipartIsCompleting(operation) {
		pending, e := q.ObjectMultipartTransfersPending(ctx, tx, mustPgUUID(id))
		if e != nil {
			return ObjectMultipartUpload{}, e
		}
		if pending {
			return ObjectMultipartUpload{}, ErrConflict
		}
	}
	row, err := q.ObjectMultipartClaim(ctx, tx, sqlc.ObjectMultipartClaimParams{ChecksumSnapshot: []byte("{}"),
		Operation: operation, Token: pgtype.Text{String: token, Valid: true}, LeaseSeconds: int32(ObjectMultipartLeaseDuration / time.Second),
		CompletionParts: rawParts, AccountID: mustPgUUID(account), AppID: mustPgUUID(app), BucketID: mustPgUUID(bucket), ID: mustPgUUID(id), Recovery: recovery,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	if backendID != "" {
		n, err := q.ObjectMultipartAcquireRecoverySlot(ctx, tx, sqlc.ObjectMultipartAcquireRecoverySlotParams{
			BucketID: row.BucketID, BackendID: backendID, LeaseToken: token, LeaseUntil: row.LeaseUntil,
		})
		if err != nil {
			return ObjectMultipartUpload{}, mapErr(err)
		}
		if n == 0 {
			return ObjectMultipartUpload{}, ErrObjectMultipartBackendBusy
		}
	}
	upload, err := objectMultipartFromSQL(row)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ObjectMultipartUpload{}, err
	}
	return upload, nil
}

func (s *PgStore) ReleaseObjectMultipartRecoverySlot(ctx context.Context, backendID, token string) error {
	return mapErr(sqlc.New().ObjectMultipartReleaseRecoverySlot(ctx, s.pool, sqlc.ObjectMultipartReleaseRecoverySlotParams{
		BackendID: backendID, LeaseToken: token,
	}))
}

func (s *PgStore) DeferObjectMultipartRecoverySlot(ctx context.Context, backendID, token string, delay time.Duration) error {
	if !validMultipartRecoveryCooldown(delay) {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().ObjectMultipartDeferRecoverySlot(ctx, s.pool, sqlc.ObjectMultipartDeferRecoverySlotParams{
		BackendID: backendID, LeaseToken: token, CooldownToken: uuid.NewString(), DelaySeconds: int32(delay / time.Second),
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) ActivateObjectMultipartUpload(ctx context.Context, id, token, providerID string) error {
	if token == "" || providerID == "" || len(providerID) > 4096 {
		return ErrConflict
	}
	n, err := sqlc.New().ObjectMultipartActivate(ctx, s.pool, sqlc.ObjectMultipartActivateParams{
		ID: mustPgUUID(id), LeaseToken: pgtype.Text{String: token, Valid: true}, ProviderUploadID: providerID,
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) SetObjectMultipartUploadSize(ctx context.Context, id, token string, size int64) error {
	if token == "" || size < 1 || size > api.MaxObjectUploadBytes {
		return ErrConflict
	}
	n, err := sqlc.New().ObjectMultipartSetSize(ctx, s.pool, sqlc.ObjectMultipartSetSizeParams{
		ID: mustPgUUID(id), LeaseToken: pgtype.Text{String: token, Valid: true}, SizeBytes: size,
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) FinishObjectMultipartUpload(ctx context.Context, id, token, next string) error {
	if token == "" || next != ObjectMultipartCompleted && next != ObjectMultipartAborted {
		return ErrConflict
	}
	n, err := sqlc.New().ObjectMultipartFinish(ctx, s.pool, sqlc.ObjectMultipartFinishParams{
		ID: mustPgUUID(id), LeaseToken: pgtype.Text{String: token, Valid: true}, State: next,
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) RetryObjectMultipartUpload(ctx context.Context, id, token, code string, delay time.Duration) error {
	if token == "" || !validObjectMultipartRetry(code, delay) {
		return ErrConflict
	}
	n, err := sqlc.New().ObjectMultipartRetry(ctx, s.pool, sqlc.ObjectMultipartRetryParams{
		ID: mustPgUUID(id), LeaseToken: pgtype.Text{String: token, Valid: true}, LastErrorCode: code, Column4: int32(delay / time.Second),
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) DueObjectMultipartUploads(ctx context.Context, limit int32) ([]ObjectMultipartUpload, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrConflict
	}
	rows, err := sqlc.New().ObjectMultipartDue(ctx, s.pool, sqlc.ObjectMultipartDueParams{BatchLimit: limit})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectMultipartUpload, 0, len(rows))
	for _, row := range rows {
		upload, convertErr := objectMultipartFromSQL(row.ObjectStorageMultipartUpload)
		if convertErr != nil {
			return nil, convertErr
		}
		out = append(out, upload)
	}
	return out, nil
}

func (s *PgStore) NextObjectMultipartRecovery(ctx context.Context, excludedBackends, skippedUploads []string, pauseInitiation bool) (ObjectMultipartRecoveryCandidate, error) {
	skipped := make([]pgtype.UUID, len(skippedUploads))
	for i, id := range skippedUploads {
		skipped[i] = mustPgUUID(id)
	}
	rows, err := sqlc.New().ObjectMultipartDue(ctx, s.pool, sqlc.ObjectMultipartDueParams{
		BatchLimit: 1, ExcludedBackends: excludedBackends, SkippedUploads: skipped, PauseInitiation: pauseInitiation, FreeBackendOnly: true,
	})
	if err != nil {
		return ObjectMultipartRecoveryCandidate{}, mapErr(err)
	}
	if len(rows) == 0 {
		return ObjectMultipartRecoveryCandidate{}, ErrNotFound
	}
	upload, err := objectMultipartFromSQL(rows[0].ObjectStorageMultipartUpload)
	if err != nil {
		return ObjectMultipartRecoveryCandidate{}, err
	}
	return ObjectMultipartRecoveryCandidate{Upload: upload, BackendID: rows[0].BackendID}, nil
}

func (s *PgStore) OldestDueObjectMultipartRecovery(ctx context.Context, pauseInitiation bool) (time.Time, error) {
	backlog, err := s.ObjectMultipartRecoveryBacklog(ctx, pauseInitiation)
	return backlog.OldestDueAt(), err
}

func (s *PgStore) ObjectMultipartRecoveryBacklog(ctx context.Context, pauseInitiation bool) (ObjectMultipartRecoveryBacklog, error) {
	rows, err := sqlc.New().ObjectMultipartRecoveryBacklog(ctx, s.pool, pauseInitiation)
	if err != nil {
		return nil, mapErr(err)
	}
	backlog := make(ObjectMultipartRecoveryBacklog, len(rows))
	for _, row := range rows {
		backlog[row.BackendID] = ObjectMultipartBackendBacklog{
			DueUploads: row.DueUploads, OldestDueAt: row.OldestDueAt.Time, SlotBusy: row.SlotBusy,
			OldestFailure: ObjectMultipartRecoveryFailure{
				FirstFailedAt: row.FirstFailedAt.Time, Operation: row.FailedOperation, ErrorCode: row.FailureCode,
			},
		}
	}
	return backlog, nil
}
