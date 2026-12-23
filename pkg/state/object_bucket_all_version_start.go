package state

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ObjectBucketAllVersionStartStore starts a provisioning bucket in
// all-version accounting (ADR-20261107214517). A provider that reports a
// never-versioned bucket as Suspended (GCS, ADR-628) is converted to
// all-version accounting by its first write or delete anyway
// (ADR-20261023223000); doing it while the bucket is still provisioning and
// provably empty records the same end state without fencing a customer
// request. It reports false and changes nothing when the bucket is not
// provisioning or already has any accounting, versioning or inventory row.
type ObjectBucketAllVersionStartStore interface {
	StartObjectBucketAllVersionAccounting(ctx context.Context, account, bucket string) (bool, error)
}

// ObjectBucketVersionedStartStore starts a provisioning bucket of an
// always-versioned backend (ADR-20261220081023) in all-version accounting
// with versioning Enabled desired and observed, the way
// ObjectBucketAllVersionStartStore starts a GCS bucket at Suspended. The
// provider must already report Enabled. It reports false and changes nothing
// under the same conditions, except that it reports true for a provisioning
// bucket it already started at Enabled, so a retried provisioning that
// crashed before the bucket became ready goes on.
type ObjectBucketVersionedStartStore interface {
	StartObjectBucketVersionedAccounting(ctx context.Context, account, bucket string) (bool, error)
}

var (
	_ ObjectBucketAllVersionStartStore = (*PgStore)(nil)
	_ ObjectBucketAllVersionStartStore = (*MemStore)(nil)
	_ ObjectBucketVersionedStartStore  = (*PgStore)(nil)
	_ ObjectBucketVersionedStartStore  = (*MemStore)(nil)
)

func (s *PgStore) StartObjectBucketAllVersionAccounting(ctx context.Context, account, bucket string) (bool, error) {
	return s.startObjectBucketAccounting(ctx, account, bucket, "Suspended")
}

func (s *PgStore) StartObjectBucketVersionedAccounting(ctx context.Context, account, bucket string) (bool, error) {
	return s.startObjectBucketAccounting(ctx, account, bucket, "Enabled")
}

func (s *PgStore) startObjectBucketAccounting(ctx context.Context, account, bucket, status string) (bool, error) {
	if _, err := uuid.Parse(account); err != nil {
		return false, ErrNotFound
	}
	if _, err := uuid.Parse(bucket); err != nil {
		return false, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	if _, err = q.ObjectBucketLockProvisioning(ctx, tx, sqlc.ObjectBucketLockProvisioningParams{ID: mustPgUUID(bucket), AccountID: mustPgUUID(account)}); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	startable, err := q.ObjectBucketAllVersionStartable(ctx, tx, sqlc.ObjectBucketAllVersionStartableParams{BucketID: mustPgUUID(bucket), AccountID: mustPgUUID(account)})
	if err != nil {
		return false, err
	}
	if !startable {
		if status != "Enabled" {
			return false, nil
		}
		v, err := readObjectVersioning(ctx, tx, bucket)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return err == nil && startedAtEnabled(v), err
	}
	job := mustPgUUID(uuid.NewString())
	if err = q.ObjectBucketAllVersionStartInventory(ctx, tx, sqlc.ObjectBucketAllVersionStartInventoryParams{ID: job, BucketID: mustPgUUID(bucket)}); err != nil {
		return false, mapErr(err)
	}
	if err = q.ObjectBucketAllVersionStartVersioning(ctx, tx, sqlc.ObjectBucketAllVersionStartVersioningParams{BucketID: mustPgUUID(bucket), Status: status, CapacityJobID: job}); err != nil {
		return false, mapErr(err)
	}
	if err = q.ObjectBucketAllVersionStartUsage(ctx, tx, mustPgUUID(bucket)); err != nil {
		return false, mapErr(err)
	}
	return true, tx.Commit(ctx)
}

func (m *MemStore) StartObjectBucketAllVersionAccounting(ctx context.Context, account, bucket string) (bool, error) {
	return m.startObjectBucketAccounting(ctx, account, bucket, "Suspended")
}

func (m *MemStore) StartObjectBucketVersionedAccounting(ctx context.Context, account, bucket string) (bool, error) {
	return m.startObjectBucketAccounting(ctx, account, bucket, "Enabled")
}

func (m *MemStore) startObjectBucketAccounting(ctx context.Context, account, bucket, status string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objectBuckets[bucket]
	if !ok || b.AccountID != account || b.State != "provisioning" {
		return false, nil
	}
	if v, ok := m.objectBucketVersioning[bucket]; ok && status == "Enabled" {
		return startedAtEnabled(v), nil
	}
	if _, ok := m.objectUsage[bucket]; ok {
		return false, nil
	}
	if _, ok := m.objectBucketVersioning[bucket]; ok {
		return false, nil
	}
	if len(m.objectGrants[bucket]) != 0 || len(m.objectTrackedGrants[bucket]) != 0 {
		return false, nil
	}
	for _, j := range m.objectCapacityJobs {
		if j.BucketID == bucket {
			return false, nil
		}
	}
	for _, w := range m.objectWriteAdmissions {
		if w.BucketID == bucket {
			return false, nil
		}
	}
	now := m.clock()
	job := ObjectCapacityReconciliation{ObjectCapacityReconciliation: api.ObjectCapacityReconciliation{ID: uuid.NewString(), BucketID: bucket, State: "completed", InventoryScope: ObjectInventoryAllVersions, CreatedAt: now, UpdatedAt: now, FinishedAt: &now},
		AccountID: b.AccountID, AppID: b.AppID, RetryAt: now, DeadlineAt: now, InventoryVerified: true}
	if m.objectCapacityJobs == nil {
		m.objectCapacityJobs = map[string]ObjectCapacityReconciliation{}
	}
	m.objectCapacityJobs[job.ID] = job
	m.markObjectBucketMutatedLocked(job.BucketID)
	propagated := now
	m.saveObjectVersioningLocked(ObjectBucketVersioning{ObjectBucketVersioning: api.ObjectBucketVersioning{BucketID: bucket, DesiredStatus: status, ObservedStatus: status, State: "ready", Revision: 1, VersionsRequired: true, PropagationUntil: &propagated, CapacityJobID: job.ID, UpdatedAt: now},
		AccountID: b.AccountID, AppID: b.AppID, RetryAt: now})
	if m.objectUsage == nil {
		m.objectUsage = map[string]ObjectBucketUsage{}
	}
	m.objectUsage[bucket] = ObjectBucketUsage{Bucket: b, ObservedAt: now, AttemptAt: now, InventoryScope: ObjectInventoryAllVersions}
	return true, nil
}

// startedAtEnabled reports a versioning row an always-versioned start wrote:
// Enabled desired and observed, every version accounted, nothing changing.
func startedAtEnabled(v ObjectBucketVersioning) bool {
	return v.State == "ready" && v.DesiredStatus == "Enabled" && v.ObservedStatus == "Enabled" && v.VersionsRequired && v.CapacityJobID != ""
}
