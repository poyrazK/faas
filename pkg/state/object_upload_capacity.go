package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ObjectBucketUploadCapacityStore interface {
	ObjectBucketUploadCapacity(context.Context, string, string, api.ObjectStoragePolicy, time.Time) (api.ObjectBucketUploadCapacity, error)
}

func bucketUploadCapacity(snapshot ObjectUsageSnapshot, account, subject, bucket string, unfinished, fixedUploadBytes int64, policy api.ObjectStoragePolicy, now time.Time) (api.ObjectBucketUploadCapacity, error) {
	out := api.ObjectBucketUploadCapacity{
		BillingScope:              "account",
		UnfinishedUploads:         unfinished,
		FixedMultipartUploadBytes: &fixedUploadBytes,
	}
	if subject != account {
		out.BillingScope = "organization"
	}
	policy = snapshot.planPolicy(policy)
	usage, stale := summarizeObjectUsage(snapshot, policy, now)
	for _, candidate := range snapshot.Buckets {
		if candidate.Bucket.ID != bucket {
			continue
		}
		if candidate.Bucket.State != "ready" {
			return api.ObjectBucketUploadCapacity{}, ErrConflict
		}
		if !candidate.ObservedAt.IsZero() && !candidate.ObservedAt.After(now) {
			observedBytes, observedAt := candidate.ObservedBytes, candidate.ObservedAt.UTC()
			out.InventoryBytes, out.InventoryObservedAt = &observedBytes, &observedAt
			if candidate.InventoryScope == ObjectInventoryAllVersions && candidate.VersionBreakdownObservedAt.Equal(observedAt) {
				breakdown := candidate.VersionBreakdown
				out.VersionInventory = &breakdown
			}
		}
		multipartBytes := candidate.MultipartBytes
		out.MultipartReservedBytes = &multipartBytes
		// Match admission's freshness checks for this bucket and quota pool.
		out.Fresh = usage.Fresh && !stale[bucket]
		if out.Fresh {
			bucketBytes, _ := objectBucketCapacity(candidate)
			out.BucketCapacityBytes = &bucketBytes
			bucketAvailable := max(int64(0), policy.MaxBucketBytes-bucketBytes)
			sharedAvailable := max(int64(0), policy.MaxAccountBytes-usage.CapacityBytes)
			out.BucketAvailableBytes, out.SharedAvailableBytes = &bucketAvailable, &sharedAvailable
		}
		return out, nil
	}
	return api.ObjectBucketUploadCapacity{}, ErrNotFound
}

func (m *MemStore) ObjectBucketUploadCapacity(ctx context.Context, account, bucket string, policy api.ObjectStoragePolicy, now time.Time) (api.ObjectBucketUploadCapacity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return api.ObjectBucketUploadCapacity{}, err
	}
	owned, ok := m.objectBuckets[bucket]
	if !ok || owned.AccountID != account {
		return api.ObjectBucketUploadCapacity{}, ErrNotFound
	}
	subject := m.objectBillingSubjectForPeriodLocked(owned, now)
	var unfinished, fixedUploadBytes int64
	for _, upload := range m.objectMultipartUploads {
		if upload.BucketID == bucket && objectMultipartLive(upload.State) {
			unfinished++
			if upload.FixedAdmission {
				fixedUploadBytes = boundedObjectAdd(fixedUploadBytes, upload.SizeBytes)
			}
		}
	}
	return bucketUploadCapacity(m.objectUsageLocked(subject, now), account, subject, bucket, unfinished, fixedUploadBytes, policy, now)
}

func (s *PgStore) ObjectBucketUploadCapacity(ctx context.Context, account, bucket string, policy api.ObjectStoragePolicy, now time.Time) (api.ObjectBucketUploadCapacity, error) {
	if !validUUID(account) || !validUUID(bucket) {
		return api.ObjectBucketUploadCapacity{}, ErrNotFound
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return api.ObjectBucketUploadCapacity{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	q := sqlc.New()
	subjectID, err := q.ObjectStorageSubject(ctx, tx, sqlc.ObjectStorageSubjectParams{BucketID: mustPgUUID(bucket), AccountID: mustPgUUID(account)})
	if err != nil {
		return api.ObjectBucketUploadCapacity{}, mapErr(err)
	}
	subject := pgUUIDString(subjectID)
	snapshot, err := readObjectUsage(ctx, tx, subject, now)
	if err != nil {
		return api.ObjectBucketUploadCapacity{}, err
	}
	multipart, err := q.ObjectMultipartCapacitySummary(ctx, tx, mustPgUUID(bucket))
	if err != nil {
		return api.ObjectBucketUploadCapacity{}, mapErr(err)
	}
	out, err := bucketUploadCapacity(snapshot, account, subject, bucket, multipart.UnfinishedUploads, multipart.FixedUploadBytes, policy, now)
	if err != nil || out.InventoryObservedAt == nil {
		return out, err
	}
	breakdown, err := q.ObjectVersionInventoryBreakdown(ctx, tx, mustPgUUID(bucket))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return api.ObjectBucketUploadCapacity{}, mapErr(err)
	}
	out.VersionInventory = &api.ObjectVersionInventoryBreakdown{
		CurrentBytes:         breakdown.CurrentBytes,
		RetainedVersionBytes: breakdown.RetainedBytes,
		DeleteMarkerBytes:    breakdown.MarkerBytes,
	}
	return out, nil
}
