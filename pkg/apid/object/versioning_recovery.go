package object

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *Service) ReconcileObjectBucketVersioning(ctx context.Context, observe func(string, string)) error {
	st, ok := s.Host.Store().(state.ObjectBucketVersioningStore)
	if !ok {
		return nil
	}
	buckets, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok {
		return nil
	}
	rows, err := st.DueObjectBucketVersioning(ctx, api.ObjectBucketVersioningBatch)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			return err
		}
		b, e := s.maintenanceBucket(ctx, buckets, row.AccountID, row.AppID, row.BucketID)
		// One bucket that is gone must not hold up every other bucket.
		if errors.Is(e, state.ErrNotFound) {
			continue
		}
		if e != nil {
			return e
		}
		if s.Host.ObjectStorage() == nil {
			return objectstorage.ErrConfiguration
		}
		backend, e := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
		if e != nil {
			continue
		}
		provider, ok := backend.Provider.(objectstorage.BucketVersioningProvider)
		if !ok {
			continue
		}
		metrics, ok := s.Host.Store().(state.ObjectStorageProviderUsageStore)
		if !ok {
			return objectstorage.ErrConfiguration
		}
		svc := objectstorage.BucketVersioningService{Store: st, Provider: provider, BeforeRequest: objectstorage.VersioningRequestRecorder(metrics, b.ID)}
		j, e := svc.Reconcile(ctx, b)
		if errors.Is(e, state.ErrConflict) || errors.Is(e, state.ErrNotFound) {
			continue
		}
		outcome := j.State
		if e != nil {
			outcome = "deferred"
		}
		if observe != nil {
			observe("versioning", outcome)
		}
		if e == nil && j.State == "ready" {
			s.Host.EmitAudit(ctx, "object_storage.versioning_ready", &b.AccountID, map[string]any{"bucket_id": b.ID, "status": j.ObservedStatus, "revision": j.Revision, "inventory_id": j.CapacityJobID})
		}
	}
	return nil
}

// maintenanceBucket reads a bucket for a background job, including an
// environment clone's target the customer cannot see yet.
func (s *Service) maintenanceBucket(ctx context.Context, buckets state.ObjectBucketStore, accountID, appID, id string) (state.ObjectBucket, error) {
	if st, ok := optional.As[state.ObjectBucketMaintenanceStore](s.Host.Store()); ok {
		return st.GetObjectBucketForMaintenance(ctx, accountID, appID, id)
	}
	return buckets.GetObjectBucket(ctx, accountID, appID, id)
}
