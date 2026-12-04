package objectstorage

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s LifecyclePreviewService) previewDeleteMarkers(ctx context.Context, b state.ObjectBucket, rules []api.ObjectLifecycleRule, entries []ListedObjectVersion, now time.Time, history func(string) []ListedObjectVersion, bucketLock func() (bool, error), result *api.ObjectLifecyclePreview) {
	checked := 0
	result.ScannedDeleteMarkers = &checked
	reads := DeletionService{Provider: s.Provider, BeforeRequest: s.before}
	for _, entry := range entries {
		if !entry.IsLatest || !entry.DeleteMarker || !slices.ContainsFunc(rules, func(rule api.ObjectLifecycleRule) bool {
			return strings.HasPrefix(entry.Key, rule.Filter.Prefix)
		}) {
			continue
		}
		if ctx.Err() != nil {
			result.Partial = true
			break
		}
		checked++
		// Select the rule whose age and prefix would apply if this were
		// the sole entry. The separate history check must prove that.
		candidate := LifecycleObject{Key: entry.Key, LastModified: entry.LastModified, IsLatest: true, DeleteMarker: true, OnlyVersion: true}
		decision, err := selectLifecycleAction(rules, candidate, now)
		row := api.ObjectLifecycleDeleteMarkerPreview{Key: entry.Key, LastModified: entry.LastModified.UTC(), RuleID: decision.RuleID}
		if err != nil {
			row.Status, row.Reason = "unverified", "history_unavailable"
			result.Partial = true
		} else if decision.Kind != "expired_marker" {
			continue
		} else {
			o, err := reads.lifecycleHistoryObject(history(entry.Key), entry.ProviderVersionID, entry.LastModified, now)
			switch {
			case err != nil || !o.IsLatest || !o.DeleteMarker:
				row.Status, row.Reason = "unverified", "history_unavailable"
				result.Partial = true
			case !o.OnlyVersion:
				row.Status = "older_versions_remain"
			default:
				row.Status, row.Reason, _ = s.previewVersionStatus(ctx, b, entry, bucketLock, now)
			}
		}
		result.DeleteMarkers = append(result.DeleteMarkers, row)
	}
}
