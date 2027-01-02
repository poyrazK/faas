package object

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

const objectRecoveryInterval = 15 * time.Second

// Retry state is persisted, so requests, restarts and additional replicas
// cannot reset the cooldown. Configuration failures get a slow probe cadence.
func ObjectRetryPolicy(err error, attempt int32) (string, time.Duration) {
	if errors.Is(err, objectstorage.ErrCleanupPending) {
		return "cleanup_pending", 15 * time.Second
	}
	// Cleanup kept protected versions after deleting the rest: run again
	// once the earliest of them ends (ADR-20261111123000 decision 8).
	if kept := (*objectstorage.ProtectedUntilError)(nil); errors.As(err, &kept) {
		return "protected", kept.RetryAfter(time.Now())
	}
	if errors.Is(err, objectstorage.ErrObjectProtected) {
		return "protected", time.Hour
	}
	if errors.Is(err, objectstorage.ErrConfiguration) {
		return "configuration", time.Hour
	}
	if errors.Is(err, objectstorage.ErrInvalid) {
		return "invalid", time.Hour
	}
	code := "temporary"
	if errors.Is(err, objectstorage.ErrConflict) {
		code = "conflict"
	}
	delay := 30 * time.Second
	for i := int32(1); i < attempt && delay < 15*time.Minute; i++ {
		delay *= 2
	}
	return code, min(delay, 15*time.Minute)
}

// executeBucketOperation accepts only a claimed row. It never discovers or
// deletes unidentified provider buckets. Lease-token fencing protects commits.
func (s *Service) ExecuteBucketOperation(ctx context.Context, st state.ObjectBucketStore, b state.ObjectBucket) error {
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	owned := false
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	resolved := err == nil
	if err != nil {
		err = objectstorage.ErrConfiguration
	} else if b.State == "provisioning" {
		if !s.ObjectStorageEnabled() {
			err = objectstorage.ErrUnavailable
		} else {
			err = s.inventoryRequestRecorder(b)(callCtx)
			if err == nil {
				err = s.createProviderBucket(callCtx, backend, b)
			}
			if err == nil {
				s.startAllVersionAccounting(callCtx, backend.Provider, b)
			}
		}
	} else {
		owned, err = s.ownedBucketCleanupRequired(callCtx, b)
		var erasure bool
		if err == nil && owned {
			erasure, err = s.accountErasureDue(callCtx, b)
		}
		if err == nil && owned {
			err = emptyOwnedObjectBucket(callCtx, backend.Provider, b.PhysicalName, erasure)
			if errors.Is(err, objectstorage.ErrNotFound) {
				err = nil
			}
		}
		if err == nil {
			err = s.inventoryRequestRecorder(b)(callCtx)
			if err == nil {
				err = backend.Provider.DeleteBucket(callCtx, b.PhysicalName)
			}
			if err == nil {
				err = s.revokeDeletedBucketBindings(callCtx, b)
			}
		}
	}
	// Only the provider's own refusal says the credentials are bad; a bucket
	// fenced by a changed backend fingerprint fails Resolve instead.
	switch {
	case resolved && errors.Is(err, objectstorage.ErrConfiguration):
		s.health.markConfigurationFailure(b.BackendID, time.Now())
	case resolved && err == nil:
		s.health.markSuccess(b.BackendID)
	}
	notEmpty := b.State == "deleting" && errors.Is(err, objectstorage.ErrNotEmpty)
	if err != nil && (!notEmpty || owned) {
		return s.retryBucketOperation(ctx, st, b, err)
	}
	next, event := "ready", "object_bucket.created"
	if b.State == "deleting" {
		next, event = "deleted", "object_bucket.deleted"
	}
	if notEmpty {
		next = "ready"
	}
	if finishErr := finishBucket(ctx, st, b.ID, b.LeaseToken, next); finishErr != nil {
		return finishErr
	}
	if err == nil {
		s.Host.EmitAudit(ctx, event, &b.AccountID, map[string]any{"app_id": b.AppID, "bucket_id": b.ID})
	}
	if err == nil && b.State == "provisioning" {
		s.wakeObjectInventory()
	}
	return err
}

// createProviderBucket sends the provider's Object Lock creation flag when
// the bucket's journal holds the customer's creation request. Recovery reads
// the same journal, so a retry never drops it (ADR-20261119065000).
func (s *Service) createProviderBucket(ctx context.Context, backend objectstorage.Backend, b state.ObjectBucket) error {
	if b.EnvironmentCloneOperationID != "" {
		// An environment clone's target bucket is reserved without a
		// creation request, and the owner lookup hides it until the clone is
		// ready, so there is no journal to read. On an always-versioned
		// backend it starts versioned and accounted like any new bucket, so
		// the copy need not wait for a versioning change to spread; on any
		// other the clone requests versioning itself (ADR-20261103160000).
		if err := backend.Provider.CreateBucket(ctx, b.PhysicalName); err != nil || !backend.AlwaysVersioned() {
			return err
		}
		return s.versionProviderBucket(ctx, backend, b)
	}
	// An unreadable journal must not create the bucket without the flag.
	locked, err := objectLockRequired(ctx, s.Host.Store(), b)
	if err != nil {
		return err
	}
	if !locked {
		err = backend.Provider.CreateBucket(ctx, b.PhysicalName)
	} else if creator, ok := backend.Provider.(objectstorage.ObjectLockBucketCreator); ok {
		err = creator.CreateObjectLockBucket(ctx, b.PhysicalName)
	} else {
		return objectstorage.ErrInvalid
	}
	if err != nil || !backend.AlwaysVersioned() {
		return err
	}
	return s.versionProviderBucket(ctx, backend, b)
}

// versionProviderBucket makes a new bucket of an always-versioned backend
// versioned before it is ready, so nothing is ever written to it unversioned,
// and starts it in all-version accounting at Enabled (ADR-20261220081023).
// A retry repeats it safely: an Enabled bucket is left alone and a bucket
// already accounted for is not started twice.
func (s *Service) versionProviderBucket(ctx context.Context, backend objectstorage.Backend, b state.ObjectBucket) error {
	accounting, ok := s.Host.Store().(state.ObjectBucketVersionedStartStore)
	if !ok {
		return objectstorage.ErrConfiguration
	}
	if err := s.enableProviderVersioning(ctx, backend, b); err != nil {
		return err
	}
	started, err := accounting.StartObjectBucketVersionedAccounting(ctx, b.AccountID, b.ID)
	if err == nil && !started {
		// Something already wrote accounting for a bucket that was never
		// ready. Becoming ready now would leave its versions uncounted, so
		// it stays provisioning for an operator.
		s.Host.Logger().Error("object storage: versioned bucket could not start in all-version accounting", "bucket_id", b.ID, "backend_id", b.BackendID)
		err = objectstorage.ErrConflict
	}
	return err
}

// enableProviderVersioning turns versioning on at the provider and reads it
// back as Enabled. A bucket already Enabled is left alone.
func (s *Service) enableProviderVersioning(ctx context.Context, backend objectstorage.Backend, b state.ObjectBucket) error {
	p, ok := backend.Provider.(objectstorage.BucketVersioningProvider)
	if !ok {
		return objectstorage.ErrConfiguration
	}
	record := s.inventoryRequestRecorder(b)
	if err := record(ctx); err != nil {
		return err
	}
	v, err := p.GetBucketVersioning(ctx, b.PhysicalName)
	if err == nil && v.Status != "Enabled" {
		if err = record(ctx); err == nil {
			err = p.PutBucketVersioning(ctx, b.PhysicalName, "Enabled")
		}
		if err == nil {
			if err = record(ctx); err == nil {
				v, err = p.GetBucketVersioning(ctx, b.PhysicalName)
			}
		}
	}
	if err != nil {
		return err
	}
	if v.Status != "Enabled" {
		// The provider has not reported the change yet; retry later.
		return objectstorage.ErrUnavailable
	}
	return nil
}

// accountErasureDue reports a bucket whose owner's deletion grace has ended:
// its data is erased, and the platform releases the protection it can.
func (s *Service) accountErasureDue(ctx context.Context, bucket state.ObjectBucket) (bool, error) {
	account, err := state.ObjectBucketPolicyAccount(ctx, s.Host.Store(), bucket)
	if err != nil {
		return false, err
	}
	return account.Status == state.AccountDeletedPending && account.DeletionRequestedAt != nil &&
		!account.DeletionRequestedAt.Add(state.DeletionGraceDuration()).After(time.Now()), nil
}

func (s *Service) ownedBucketCleanupRequired(ctx context.Context, bucket state.ObjectBucket) (bool, error) {
	if erasure, err := s.accountErasureDue(ctx, bucket); err != nil || erasure {
		return erasure, err
	}
	if bucket.EnvironmentCloneSourceBucketID != "" {
		return true, nil
	}
	app, err := s.Host.Store().AppByID(ctx, bucket.AppID)
	if err != nil {
		return false, err
	}
	if app.AccountID != bucket.AccountID {
		return false, state.ErrConflict
	}
	return app.PreviewOfSlug != "" && app.PreviewPrNumber == 0, nil
}

// The claimed bucket stays sealed through retries and final provider deletion.
// Account erasure releases legal and event holds and bypasses GOVERNANCE
// retention; COMPLIANCE versions are kept until their retention ends.
func emptyOwnedObjectBucket(ctx context.Context, provider objectstorage.Provider, physicalName string, erasure bool) error {
	return objectstorage.CleanupOwnedBucketObjectsWith(ctx, provider, physicalName, objectstorage.OwnedCleanupOptions{ReleaseProtection: erasure})
}

func (s *Service) retryBucketOperation(ctx context.Context, st state.ObjectBucketStore, b state.ObjectBucket, cause error) error {
	code, delay := ObjectRetryPolicy(cause, b.AttemptCount)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := st.RetryObjectBucket(finishCtx, b.ID, b.LeaseToken, code, delay); err != nil {
		return err
	}
	// Only bounded codes, never upstream messages, keys or signed URLs.
	s.Host.Logger().Warn("object storage operation deferred", "bucket_id", b.ID, "backend_id", b.BackendID, "operation", b.State, "error_code", code, "attempt", b.AttemptCount, "retry_in", delay, "needs_attention", code != "cleanup_pending" && b.AttemptCount >= 5 || code == "configuration" || code == "invalid" || code == "protected")
	return cause
}

func (s *Service) ReconcileObjectBuckets(ctx context.Context, observe func(string, string)) error {
	st, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok {
		return nil
	}
	rows, err := st.DueObjectBuckets(ctx, s.ObjectStorageEnabled(), 20)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if row.State == "provisioning" && !s.ObjectStorageEnabled() {
			continue
		}
		b, err := st.ClaimObjectBucketRecovery(ctx, row.AccountID, row.AppID, row.ID, uuid.NewString(), row.State)
		if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		err = s.ExecuteBucketOperation(ctx, st, b)
		outcome := "success"
		if errors.Is(err, objectstorage.ErrNotEmpty) {
			outcome = "not_empty"
		} else if err != nil {
			outcome = "deferred"
		}
		if observe != nil {
			observe(b.State, outcome)
		}
	}
	return nil
}

func (s *Service) RunObjectStorageRecovery(ctx context.Context) {
	attempts := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "faas_object_storage_recovery_attempts_total", Help: "Claimed object-storage recovery attempts by operation and outcome."}, []string{"operation", "outcome"})
	settlements := newNodeSettlementMetrics()
	multipartMetrics := newMultipartRecoveryMetrics(s.Host.ObjectStorage().Backends())
	// While a provider refuses the credentials, stalled creates are skipped
	// and the attempt counter stays flat, so the refusal needs its own signal
	// (Hunt 14 H14-14 ran three weeks unnoticed).
	refusing := prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "faas_object_storage_provider_refusing_credentials", Help: "1 while a storage provider refused this installation's credentials within the last hour and object storage is withdrawn."}, func() float64 {
		if s.providerRefusingCredentials() {
			return 1
		}
		return 0
	})
	if s.Host.Ops() != nil {
		s.Host.Ops().Registry().MustRegister(attempts, settlements.backlog, settlements.oldest, refusing, multipartMetrics)
	}
	observe := func(operation, outcome string) { attempts.WithLabelValues(operation, outcome).Inc() }
	multipartDone := make(chan struct{})
	go func(ctx context.Context) {
		defer close(multipartDone)
		ticker := time.NewTicker(objectRecoveryInterval)
		defer ticker.Stop()
		_ = s.runMultipartRecovery(ctx, observe, ticker.C, multipartMetrics)
	}(ctx)
	defer func() { <-multipartDone }()
	partDone := make(chan struct{})
	go func() {
		defer close(partDone)
		s.runMultipartPartRecovery(ctx, observe)
	}()
	defer func() { <-partDone }()
	ticker := time.NewTicker(objectRecoveryInterval)
	defer ticker.Stop()
	for {
		if err := s.ReconcileObjectBuckets(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object storage recovery sweep failed", "err", logErr(err))
		}
		if store, ok := s.Host.Store().(state.ObjectDownloadURLRecoveryStore); ok {
			if err := store.PruneObjectDownloadBatchReceipts(ctx); err != nil && ctx.Err() == nil {
				s.Host.Logger().Warn("object download batch receipt pruning failed", "err", logErr(err))
			}
		}
		if err := s.pruneObjectUploadGrants(ctx); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object upload grant pruning failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectUploads(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object upload recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectNodeSettlements(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object settlement acknowledgement sweep failed", "err", logErr(err))
		}
		if err := s.observeNodeSettlementBacklog(ctx, settlements); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object settlement backlog observation failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectDeletions(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object deletion recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectBucketVersioning(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object bucket versioning recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectBucketObjectLock(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object bucket Object Lock recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectVersionProtection(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object version protection recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectBucketEncryption(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object bucket encryption recovery sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectCapacity(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object storage capacity reconciliation sweep failed", "err", logErr(err))
		}
		if err := s.ReconcileObjectLifecycle(ctx, observe); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object lifecycle recovery sweep failed", "err", logErr(err))
		}
		ticker.Reset(objectRecoveryInterval)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
