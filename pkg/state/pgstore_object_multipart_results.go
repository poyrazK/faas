package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ ObjectMultipartCompletionStore = (*PgStore)(nil)
var _ ObjectMultipartRepairGuardStore = (*PgStore)(nil)
var _ OwnedMultipartCompletionReservationStore = (*PgStore)(nil)

func (s *PgStore) lockObjectMultipartResult(ctx context.Context, u ObjectMultipartUpload) (pgx.Tx, ObjectMultipartUpload, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, ObjectMultipartUpload{}, err
	}
	q := sqlc.New()
	// Match admission and configuration: account, then bucket, then upload.
	// Waiting on the account must leave its owner's bucket lock available.
	if _, err = lockObjectUsageScope(ctx, tx, mustPgUUID(u.AccountID), mustPgUUID(u.BucketID)); err == nil {
		_, err = q.ObjectVersionBucketOwned(ctx, tx, sqlc.ObjectVersionBucketOwnedParams{ID: mustPgUUID(u.BucketID), AccountID: mustPgUUID(u.AccountID)})
	}
	var old ObjectMultipartUpload
	if err == nil {
		var row sqlc.ObjectStorageMultipartUpload
		row, err = q.ObjectMultipartResultLock(ctx, tx, sqlc.ObjectMultipartResultLockParams{ID: mustPgUUID(u.ID), AccountID: mustPgUUID(u.AccountID), AppID: mustPgUUID(u.AppID), BucketID: mustPgUUID(u.BucketID)})
		if err == nil {
			old, err = objectMultipartFromSQL(row)
			if err == nil && !validMultipartResultOwner(old, u) {
				err = ErrConflict
			}
		}
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, old, mapErr(err)
	}
	return tx, old, nil
}

func (s *PgStore) DispatchObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload) error {
	return s.dispatchObjectMultipartCompletion(ctx, u, nil)
}

func (s *PgStore) ObjectMultipartRepairGuard(ctx context.Context, u ObjectMultipartUpload) (*ObjectMultipartRepairGuard, error) {
	row, err := sqlc.New().ReadObjectMultipartRepairGuard(ctx, s.pool, sqlc.ReadObjectMultipartRepairGuardParams{
		UploadID: mustPgUUID(u.ID), Token: u.LeaseToken, KeyHash: objectKeyHash(u.Key),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if !row.OwnsKey {
		return nil, ErrConflict
	}
	return &ObjectMultipartRepairGuard{ExpectedNativeVersionID: row.ExpectedNativeVersionID}, nil
}

func (s *PgStore) DispatchVerifiedObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, guard ObjectMultipartRepairGuard) error {
	return s.dispatchObjectMultipartCompletion(ctx, u, &guard)
}

func (s *PgStore) dispatchObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, guard *ObjectMultipartRepairGuard) error {
	tx, old, err := s.lockObjectMultipartResult(ctx, u)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	if guard != nil {
		n, err := q.VerifyObjectMultipartRepairGuard(ctx, tx, sqlc.VerifyObjectMultipartRepairGuardParams{
			UploadID: mustPgUUID(u.ID), Token: u.LeaseToken, KeyHash: objectKeyHash(u.Key),
			ExpectedNativeVersionID: guard.ExpectedNativeVersionID,
		})
		if err != nil {
			return mapErr(err)
		}
		if n != 1 {
			return ErrConflict
		}
	}
	hold, err := q.ObjectMultipartCompletionHold(ctx, tx, mustPgUUID(u.ID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return mapErr(err)
	}
	if err == nil {
		if old.CompletionDispatched || hold.BucketID != mustPgUUID(u.BucketID) || hold.KeyHash != objectKeyHash(u.Key) {
			return ErrConflict
		}
		// The hold is already charged. Materialize the key grant before making
		// dispatch sticky, including when a fresh lease is recovering an attempt.
		if !hold.NativeVersion {
			if err = q.ObjectTrackedGrantUpsert(ctx, tx, sqlc.ObjectTrackedGrantUpsertParams{BucketID: hold.BucketID, KeyHash: hold.KeyHash, MaxBytes: u.SizeBytes, LastWriteID: hold.ID}); err != nil {
				return mapErr(err)
			}
		}
		n, e := q.ObjectMultipartClearCompletionHold(ctx, tx, sqlc.ObjectMultipartClearCompletionHoldParams{ID: hold.ID, MultipartHoldLease: hold.MultipartHoldLease})
		if e != nil {
			return mapErr(e)
		}
		if n != 1 {
			return ErrConflict
		}
	}
	n, err := q.ObjectMultipartDispatch(ctx, tx, sqlc.ObjectMultipartDispatchParams{ID: mustPgUUID(u.ID), LeaseToken: pgtype.Text{String: u.LeaseToken, Valid: true}})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

func (s *PgStore) ReleaseUnstartedObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload) error {
	tx, old, err := s.lockObjectMultipartResult(ctx, u)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if !canReleaseUnstartedMultipart(old, u, time.Now()) {
		return ErrConflict
	}
	q := sqlc.New()
	id := mustPgUUID(u.ID)
	hold, err := q.ObjectMultipartCompletionHold(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return mapErr(err)
	}
	if hold.BucketID != mustPgUUID(u.BucketID) || hold.KeyHash != objectKeyHash(u.Key) || hold.MultipartHoldLease != u.LeaseToken {
		return ErrConflict
	}
	n, err := q.ObjectMultipartReleaseUnstarted(ctx, tx, sqlc.ObjectMultipartReleaseUnstartedParams{ID: id, LeaseToken: pgtype.Text{String: u.LeaseToken, Valid: true}})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	n, err = q.ObjectMultipartReleaseCompletionCapacity(ctx, tx, sqlc.ObjectMultipartReleaseCompletionCapacityParams{BucketID: hold.BucketID, HoldBytes: hold.MultipartHoldBytes, HoldKeys: hold.MultipartHoldKeys})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	n, err = q.ObjectMultipartDropCompletionHold(ctx, tx, sqlc.ObjectMultipartDropCompletionHoldParams{ID: hold.ID, MultipartHoldLease: hold.MultipartHoldLease})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

func (s *PgStore) FinishObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult) (ObjectMultipartUpload, error) {
	if !validMultipartFinalResult(u, result) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	tx, old, err := s.lockObjectMultipartResult(ctx, u)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if !old.CompletionDispatched {
		return ObjectMultipartUpload{}, ErrConflict
	}
	var version string
	if result.ProviderVersionID != "" {
		refs, e := recordObjectVersionsTx(ctx, tx, u.BucketID, []ObjectVersionIdentity{{Key: u.Key, ProviderVersionID: result.ProviderVersionID}})
		if e != nil {
			return ObjectMultipartUpload{}, e
		}
		version = refs[0].ID
	}
	row, err := sqlc.New().ObjectMultipartFinishResult(ctx, tx, sqlc.ObjectMultipartFinishResultParams{ChecksumVerified: !u.Checksum.Empty(), ID: mustPgUUID(u.ID), Token: pgtype.Text{String: u.LeaseToken, Valid: true}, Etag: result.ETag, VersionID: version, ProtectionVerified: !old.Protection.Empty(), EncryptionVerified: !old.Encryption.Empty(), VersionsObserved: result.VersionsObserved || result.ProviderVersionID != "" && result.ProviderVersionID != "null"})
	if err != nil {
		return ObjectMultipartUpload{}, mapErr(err)
	}
	out, err := objectMultipartFromSQL(row)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err = publishObjectEventTx(ctx, tx, out.AccountID, "multipart:"+out.ID, api.ObjectEventCreated, multipartCompletionEvent(out), out.UpdatedAt); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err = settleMultipartNodeTx(ctx, tx, out); err != nil {
		return ObjectMultipartUpload{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) RetryObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult, code string, delay time.Duration) error {
	if !validMultipartRecoveryResult(result) || !validObjectMultipartRetry(code, delay) {
		return ErrConflict
	}
	tx, _, err := s.lockObjectMultipartResult(ctx, u)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	n, err := sqlc.New().ObjectMultipartRetryResult(ctx, tx, sqlc.ObjectMultipartRetryResultParams{ID: mustPgUUID(u.ID), Token: pgtype.Text{String: u.LeaseToken, Valid: true}, Cursor: result.RecoveryCursor, VersionsObserved: result.VersionsObserved, Code: code, DelaySeconds: int32(delay / time.Second)})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

func (s *PgStore) RejectObjectMultipartCompletionResult(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult, code string) error {
	if !validMultipartCompletionFailure(code) {
		return ErrConflict
	}
	tx, _, err := s.lockObjectMultipartResult(ctx, u)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	n, err := sqlc.New().ObjectMultipartRejectResult(ctx, tx, sqlc.ObjectMultipartRejectResultParams{ID: mustPgUUID(u.ID), Token: pgtype.Text{String: u.LeaseToken, Valid: true}, Code: code, VersionsObserved: result.VersionsObserved})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}
