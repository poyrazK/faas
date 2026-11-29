package objectstorage

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s LifecyclePreviewService) previewOlderVersions(ctx context.Context, b state.ObjectBucket, v BucketVersioning, rules []api.ObjectLifecycleRule, entries []ListedObjectVersion, now time.Time, history func(string) []ListedObjectVersion, bucketLock func() (bool, error), result *api.ObjectLifecyclePreview) {
	checked := 0
	result.ScannedVersions = &checked
	reads := DeletionService{Provider: s.Provider, BeforeRequest: s.before}
	for _, entry := range entries {
		if entry.IsLatest || entry.DeleteMarker || !hasOlderRuleForKey(rules, entry.Key) {
			continue
		}
		if ctx.Err() != nil {
			result.Partial = true
			break
		}
		checked++
		row := api.ObjectLifecycleVersionPreview{Key: entry.Key, LastModified: entry.LastModified.UTC(), SizeBytes: entry.Size}
		o, err := reads.lifecycleHistoryObject(history(entry.Key), entry.ProviderVersionID, entry.LastModified, now)
		if err != nil || o.IsLatest || o.DeleteMarker {
			row.Status, row.Reason = "unverified", "history_unavailable"
			result.Partial = true
			result.OlderVersions = append(result.OlderVersions, row)
			continue
		}
		since := o.NoncurrentSince.UTC()
		row.NoncurrentSince = &since
		row.RuleID, err = s.match(ctx, b.PhysicalName, v.Status, rules, o, entry.ProviderVersionID, now)
		if err != nil {
			row.Status, row.Reason = "unverified", "metadata_unavailable"
		} else if row.RuleID == "" {
			continue
		} else {
			row.Status, row.Reason, row.RetainUntil = s.previewVersionStatus(ctx, b, entry, bucketLock, now)
		}
		result.OlderVersions = append(result.OlderVersions, row)
	}
}

func hasOlderRuleForKey(rules []api.ObjectLifecycleRule, key string) bool {
	for _, r := range rules {
		if r.NoncurrentVersionExpiration != nil && strings.HasPrefix(key, r.Filter.Prefix) {
			return true
		}
	}
	return false
}

func (s LifecyclePreviewService) previewBucketObjectLock(ctx context.Context, b state.ObjectBucket, v BucketVersioning) (bool, error) {
	native, ok := s.Provider.(BucketObjectLockProvider)
	if !ok || s.ReadObjectLock == nil {
		return false, ErrUnsupported
	}
	recorded, err := s.ReadObjectLock(ctx, b)
	if err != nil {
		return false, err
	}
	if recorded.State != "ready" {
		return false, ErrUnavailable
	}
	if err = s.before(ctx); err != nil {
		return false, err
	}
	config, err := native.GetBucketObjectLock(ctx, b.PhysicalName)
	if err != nil {
		return false, err
	}
	required := recorded.EnabledRequired || recorded.NativeEnabledObserved || recorded.ObservedConfiguration != nil && recorded.ObservedConfiguration.Enabled
	if !config.Valid() || required && !config.Enabled || config.Enabled && v.Status != "Enabled" {
		return false, ErrUnavailable
	}
	return config.Enabled, nil
}

func (s LifecyclePreviewService) previewVersionStatus(ctx context.Context, b state.ObjectBucket, entry ListedObjectVersion, bucketLock func() (bool, error), now time.Time) (string, string, *time.Time) {
	_, canDelete := s.Provider.(ObjectVersionDeleter)
	if entry.ProviderVersionID == "null" {
		_, canDelete = s.Provider.(MutableObjectDeleter)
	}
	if !canDelete {
		return "unverified", "deletion_unavailable", nil
	}
	locked, err := bucketLock()
	if err != nil {
		return "unverified", "protection_unavailable", nil
	}
	// The worker verifies bucket protection for a marker but markers have
	// no per-version retention or hold metadata.
	if !locked || entry.DeleteMarker {
		return "eligible", "", nil
	}
	reads := DeletionService{Provider: s.Provider, BeforeRequest: s.before}
	deferral, err := reads.lifecycleVersionProtection(ctx, b, entry.Key, entry.ProviderVersionID, func() time.Time { return now })
	if err != nil {
		return "unverified", "protection_unavailable", nil
	}
	if deferral != nil {
		return "protected", deferral.Reason, deferral.RetainUntil
	}
	return "eligible", "", nil
}
