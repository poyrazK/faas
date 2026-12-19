package object

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// errRepairNeedsResultCompletion rejects a guarded replication repair on a
// backend that cannot report the committed version or list the destination's
// versions. It maps to the terminal
// completion_unsupported code so the repair stops waiting without implying
// that the destination changed.
var errRepairNeedsResultCompletion = objectstorage.ErrCompletionUnsupported

func (s *Service) dispatchMultipartResult(ctx context.Context, uploads state.ObjectMultipartUploadStore,
	store state.ObjectMultipartCompletionStore, bucket state.ObjectBucket, u state.ObjectMultipartUpload, provider objectstorage.Provider,
) error {
	guards, ok := uploads.(state.ObjectMultipartRepairGuardStore)
	if !ok || u.CompletionDispatched || u.CompletionConditions.Empty() {
		return store.DispatchObjectMultipartCompletion(ctx, u)
	}
	guard, err := guards.ObjectMultipartRepairGuard(ctx, u)
	if err != nil {
		return s.retryObjectMultipartOperation(ctx, uploads, u, err)
	}
	if guard == nil {
		return store.DispatchObjectMultipartCompletion(ctx, u)
	}
	err = s.verifyMultipartRepairDestination(ctx, bucket, u, provider, *guard)
	if errors.Is(err, objectstorage.ErrPreconditionFailed) || errors.Is(err, errRepairNeedsResultCompletion) {
		transfers, ok := uploads.(state.ObjectMultipartTransferStore)
		if !ok {
			return objectstorage.ErrConfiguration
		}
		code := objectstorage.MultipartCompletionFailureCode(err)
		if rejectErr := finishObjectMultipartOperation(ctx, func(ctx context.Context) error {
			return transfers.RejectObjectMultipartCompletion(ctx, u.ID, u.LeaseToken, code)
		}); rejectErr != nil {
			return rejectErr
		}
		s.Host.EmitAudit(ctx, "object_storage.multipart_completion_rejected", &u.AccountID,
			map[string]any{"app_id": u.AppID, "bucket_id": u.BucketID, "upload_id": u.ID, "error_code": code})
		return err
	}
	if err != nil {
		return s.retryObjectMultipartOperation(ctx, uploads, u, err)
	}
	return guards.DispatchVerifiedObjectMultipartCompletion(ctx, u, *guard)
}

func (s *Service) verifyMultipartRepairDestination(ctx context.Context, bucket state.ObjectBucket,
	u state.ObjectMultipartUpload, provider objectstorage.Provider, guard state.ObjectMultipartRepairGuard,
) error {
	versions, ok := provider.(objectstorage.ObjectVersionLister)
	if !ok {
		// The backend can never prove the destination head, so the repair
		// can never run: reject it now instead of retrying until TTL.
		return errRepairNeedsResultCompletion
	}
	metrics, metered := s.Host.Store().(state.ObjectStorageProviderUsageStore)
	if !metered {
		return objectstorage.ErrConfiguration
	}
	if err := metrics.RecordObjectStorageProviderRequest(ctx, bucket.ID, time.Now().UTC()); err != nil {
		return err
	}
	page, err := versions.ListObjectVersionPage(ctx, bucket.PhysicalName, objectstorage.ObjectVersionListRequest{
		Prefix: u.Key, Limit: 1,
	})
	if err != nil {
		return err
	}
	if guard.ExpectedNativeVersionID == "" {
		return validateEmptyMultipartDestination(u.Key, page)
	}
	return validateMultipartReplacementDestination(u.Key, guard.ExpectedNativeVersionID, u.CompletionConditions.IfMatch, page)
}

func validateMultipartReplacementDestination(key, version, etag string, page objectstorage.ObjectVersionListPage) error {
	if len(page.Items) == 0 || page.Items[0].Key != key {
		if err := validateEmptyMultipartDestination(key, page); err != nil {
			return err
		}
		return objectstorage.ErrPreconditionFailed
	}
	current := page.Items[0]
	if len(page.CommonPrefixes) != 0 || len(page.Items) != 1 || !current.IsLatest || current.ProviderVersionID == "" ||
		(page.NextKeyMarker == "") != (page.NextProviderVersionMarker == "") ||
		page.NextKeyMarker != "" && (page.NextKeyMarker != current.Key || page.NextProviderVersionMarker != current.ProviderVersionID) {
		return objectstorage.ErrUnavailable
	}
	if current.DeleteMarker || current.ProviderVersionID != version || current.ETag != etag {
		return objectstorage.ErrPreconditionFailed
	}
	return nil
}

func validateEmptyMultipartDestination(key string, page objectstorage.ObjectVersionListPage) error {
	if len(page.CommonPrefixes) != 0 || len(page.Items) > 1 ||
		(page.NextKeyMarker == "") != (page.NextProviderVersionMarker == "") {
		return objectstorage.ErrUnavailable
	}
	if len(page.Items) == 0 {
		if page.NextKeyMarker != "" {
			return objectstorage.ErrUnavailable
		}
		return nil
	}
	v := page.Items[0]
	if v.Key == key {
		// Versions list newest first, so the first entry must be the latest:
		// anything else is an inconsistent listing, not proof of absence. The
		// key has no current object only when that latest entry is a delete
		// marker; older history behind it does not matter.
		if v.ProviderVersionID == "" || !v.IsLatest ||
			page.NextKeyMarker != "" && (page.NextKeyMarker != v.Key || page.NextProviderVersionMarker != v.ProviderVersionID) {
			return objectstorage.ErrUnavailable
		}
		if !v.DeleteMarker {
			return objectstorage.ErrPreconditionFailed
		}
		return nil
	}
	// An exact key sorts before all longer keys with that prefix. A sibling
	// suffices only when the listing and its continuation are consistent.
	if !strings.HasPrefix(v.Key, key) || !v.IsLatest || v.ProviderVersionID == "" ||
		page.NextKeyMarker != "" && (page.NextKeyMarker != v.Key || page.NextProviderVersionMarker != v.ProviderVersionID) {
		return objectstorage.ErrUnavailable
	}
	return nil
}
