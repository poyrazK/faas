package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) IssueObjectDownloadURLBatch(ctx context.Context, batch []ObjectS3Credential, p api.ObjectStoragePolicy) (int, error) {
	result, err := s.issueObjectDownloadURLBatch(ctx, batch, p, nil)
	return result.count, err
}

func (s *PgStore) IssueRecoverableObjectDownloadURLBatch(ctx context.Context, key ObjectDownloadBatchKey, batch []ObjectS3Credential, sealed [][]byte, p api.ObjectStoragePolicy) ([][]byte, error) {
	result, err := s.issueObjectDownloadURLBatch(ctx, batch, p, &objectDownloadBatchRecovery{key: key, parts: sealed})
	return result.sealed, err
}

func (s *PgStore) issueObjectDownloadURLBatch(ctx context.Context, batch []ObjectS3Credential, p api.ObjectStoragePolicy, recovery *objectDownloadBatchRecovery) (objectDownloadBatchAdmission, error) {
	if err := validateObjectDownloadURLBatch(batch, time.Now()); err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	if recovery != nil && !recovery.valid(batch) {
		return objectDownloadBatchAdmission{}, ErrInvalidArgument
	}
	first := batch[0]
	account, bucket := mustPgUUID(first.AccountID), mustPgUUID(first.BucketID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	q := sqlc.New()
	// Match the lock order of single-URL issuance and download claiming.
	if _, err = lockObjectUsageScope(ctx, tx, account, bucket); err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	if _, err = q.ObjectURLCredentialLockBucket(ctx, tx, sqlc.ObjectURLCredentialLockBucketParams{ID: bucket, AccountID: account}); err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	if recovery != nil {
		sealed, err := recoverObjectDownloadURLBatchSQL(ctx, tx, recovery.key)
		if err != nil || sealed != nil {
			return objectDownloadBatchAdmission{sealed: sealed}, err
		}
	}
	if err = q.ObjectURLCredentialCleanup(ctx, tx, sqlc.ObjectURLCredentialCleanupParams{BucketID: bucket, BatchLimit: api.MaxObjectURLCapabilitiesPerBucket}); err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	active, err := q.ObjectURLCredentialCount(ctx, tx, bucket)
	if err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	if active >= api.MaxObjectURLCapabilitiesPerBucket {
		return objectDownloadBatchAdmission{}, objectURLCapabilityLimitError(active)
	}
	owner, err := q.ObjectStorageLockOwner(ctx, tx, sqlc.ObjectStorageLockOwnerParams{BucketID: bucket, AccountID: account})
	if err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	now := time.Now().UTC()
	charge := sqlc.ObjectUsageAuthorizeByParams{
		AccountID: owner.Subject, PeriodStart: objectUsageTime(ObjectStoragePeriod(now)), Count: 1,
	}
	// Reserve the first charge and hold the ledger row through admission.
	// Gateway usage flushes can add authorizations without the owner lock.
	if err = q.ObjectUsageAuthorizeBy(ctx, tx, charge); err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	usage, err := readObjectUsage(ctx, tx, pgUUIDString(owner.Subject), now)
	if err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	usage.Authorizations-- // Check the budget as it stood before this reservation.
	n, err := objectDownloadURLBatchCount(usage, first.BucketID, active, len(batch), p, now)
	if err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	params, err := objectDownloadURLBatchInsertParams(ctx, batch[:n], account, bucket)
	if err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	inserted, err := q.ObjectDownloadURLCredentialsInsert(ctx, tx, params)
	if err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	if inserted != int64(n) {
		return objectDownloadBatchAdmission{}, ErrConflict
	}
	if n > 1 {
		charge.Count = int64(n - 1)
		if err = q.ObjectUsageAuthorizeBy(ctx, tx, charge); err != nil {
			return objectDownloadBatchAdmission{}, mapErr(err)
		}
	}
	result := objectDownloadBatchAdmission{count: n}
	if recovery != nil {
		result.sealed = recovery.parts[:n]
		if err = q.ObjectDownloadBatchReceiptInsert(ctx, tx, sqlc.ObjectDownloadBatchReceiptInsertParams{
			BucketID: bucket, RequestID: recovery.key.ID[:], Fingerprint: recovery.key.Fingerprint[:],
			GrantIds: params.Ids, SealedParts: result.sealed, ExpiresAt: objectUsageTime(objectDownloadBatchExpiry(batch[:n])),
		}); err != nil {
			return objectDownloadBatchAdmission{}, mapErr(err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return objectDownloadBatchAdmission{}, mapErr(err)
	}
	return result, nil
}

func objectDownloadURLBatchInsertParams(ctx context.Context, batch []ObjectS3Credential, account, bucket pgtype.UUID) (sqlc.ObjectDownloadURLCredentialsInsertParams, error) {
	first := stampObjectCredentialIssuer(ctx, batch[0])
	params := sqlc.ObjectDownloadURLCredentialsInsertParams{
		AccountID: account, BucketID: bucket, Label: first.Label,
		UrlApiKeyID: optionalURLUUID(first.URL.APIKeyID), IssuerAccountID: optionalURLUUID(first.IssuerAccountID),
		IssuerAccessRevision: pgtype.Int8{Int64: first.IssuerAccessRevision, Valid: first.IssuerAccountID != ""},
		Ids:                  make([]pgtype.UUID, 0, len(batch)), AccessKeys: make([]string, 0, len(batch)),
		SealedSecrets: make([][]byte, 0, len(batch)), Kids: make([]string, 0, len(batch)),
		Requests: make([][]byte, 0, len(batch)), Expiries: make([]pgtype.Timestamptz, 0, len(batch)),
	}
	for _, c := range batch {
		request, err := objectURLRequestJSON(c.URL)
		if err != nil {
			return params, err
		}
		params.Ids = append(params.Ids, mustPgUUID(c.ID))
		params.AccessKeys = append(params.AccessKeys, c.AccessKeyID)
		params.SealedSecrets = append(params.SealedSecrets, c.SecretSealed)
		params.Kids = append(params.Kids, c.KID)
		params.Requests = append(params.Requests, request)
		params.Expiries = append(params.Expiries, objectUsageTime(c.URL.ExpiresAt))
	}
	return params, nil
}
