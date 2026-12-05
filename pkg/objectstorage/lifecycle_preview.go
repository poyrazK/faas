package objectstorage

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type LifecyclePreviewService struct {
	Provider       Provider
	BeforeRequest  func(context.Context) error
	ReadObjectLock func(context.Context, state.ObjectBucket) (state.ObjectBucketObjectLock, error)
	Multipart      state.ObjectLifecycleMultipartPreviewStore
}

func (s LifecyclePreviewService) before(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.BeforeRequest != nil {
		return s.BeforeRequest(ctx)
	}
	return nil
}

// Preview observes bounded pages of native version metadata and owned
// multipart sessions. It never takes a scan lease or records version references.
func (s LifecyclePreviewService) Preview(ctx context.Context, b state.ObjectBucket, versioning state.ObjectBucketVersioning, drafts []api.ObjectLifecycleRule, now time.Time) (api.ObjectLifecyclePreview, error) {
	rules, err := api.NormalizeObjectLifecycleRules(drafts)
	if err != nil {
		return api.ObjectLifecyclePreview{}, ErrInvalid
	}
	var objects, uploads []api.ObjectLifecycleRule
	for _, rule := range rules {
		if rule.Status != "Enabled" {
			continue
		}
		if previewsCurrent(rule) || previewsDeleteMarker(rule) || rule.NoncurrentVersionExpiration != nil {
			objects = append(objects, rule)
		}
		if rule.AbortIncompleteMultipartDays != nil {
			uploads = append(uploads, rule)
		}
	}
	if len(objects) == 0 && len(uploads) == 0 {
		return api.ObjectLifecyclePreview{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectLifecyclePreviewTimeout)
	defer cancel()
	result := api.ObjectLifecyclePreview{EvaluatedAt: now.UTC(), Matches: []api.ObjectLifecyclePreviewMatch{}}
	if len(uploads) > 0 {
		if err := s.previewMultipartUploads(ctx, b, uploads, now, &result); err != nil {
			return api.ObjectLifecyclePreview{}, err
		}
	}
	if len(objects) > 0 {
		if err := s.previewObjects(ctx, b, versioning, objects, now, &result); err != nil {
			return api.ObjectLifecyclePreview{}, err
		}
	}
	return result, nil
}

func (s LifecyclePreviewService) previewObjects(ctx context.Context, b state.ObjectBucket, versioning state.ObjectBucketVersioning, rules []api.ObjectLifecycleRule, now time.Time, result *api.ObjectLifecyclePreview) error {
	current := slices.ContainsFunc(rules, previewsCurrent)
	older := slices.ContainsFunc(rules, func(r api.ObjectLifecycleRule) bool { return r.NoncurrentVersionExpiration != nil })
	markerRules := slices.DeleteFunc(slices.Clone(rules), func(r api.ObjectLifecycleRule) bool { return !previewsDeleteMarker(r) })
	lister, listsVersions := s.Provider.(ObjectVersionLister)
	reader, readsVersioning := s.Provider.(BucketVersioningProvider)
	if !listsVersions || !readsVersioning {
		return ErrUnsupported
	}
	if err := s.before(ctx); err != nil {
		return err
	}
	v, err := reader.GetBucketVersioning(ctx, b.PhysicalName)
	if err != nil {
		return err
	}
	action, err := lifecyclePreviewAction(s.Provider, versioning, v)
	if err != nil {
		return err
	}
	prefix := lifecyclePreviewPrefix(rules)
	if err := s.before(ctx); err != nil {
		return err
	}
	page, err := lister.ListObjectVersionPage(ctx, b.PhysicalName, ObjectVersionListRequest{Prefix: prefix, Limit: api.ObjectLifecyclePreviewPageSize})
	if err != nil {
		return err
	}
	if len(page.Items) > int(api.ObjectLifecyclePreviewPageSize) || len(page.CommonPrefixes) != 0 ||
		page.NextKeyMarker == "" && page.NextProviderVersionMarker != "" || page.NextKeyMarker != "" && (len(page.Items) == 0 || !strings.HasPrefix(page.NextKeyMarker, prefix)) {
		return ErrUnavailable
	}

	result.Partial = result.Partial || page.NextKeyMarker != ""
	seenLatest := make(map[string]bool)
	for _, entry := range page.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ValidKey(entry.Key) || !strings.HasPrefix(entry.Key, prefix) || !validNativeVersionID(entry.ProviderVersionID) ||
			entry.Size < 0 || entry.Size > api.MaxObjectUploadBytes {
			return ErrUnavailable
		}
		if !entry.IsLatest {
			continue
		}
		if seenLatest[entry.Key] {
			return ErrUnavailable
		}
		seenLatest[entry.Key] = true
		if entry.DeleteMarker || !current {
			continue
		}
		result.ScannedObjects++
		o := LifecycleObject{Key: entry.Key, LastModified: entry.LastModified, IsLatest: true}
		ruleID, err := s.match(ctx, b.PhysicalName, v.Status, rules, o, entry.ProviderVersionID, now)
		if err != nil {
			return err
		}
		if ruleID != "" {
			result.Matches = append(result.Matches, api.ObjectLifecyclePreviewMatch{Key: entry.Key, RuleID: ruleID, Action: action})
		}
	}
	if older || len(markerRules) > 0 {
		history := s.previewHistory(ctx, b, page)
		bucketLock := sync.OnceValues(func() (bool, error) { return s.previewBucketObjectLock(ctx, b, v) })
		if older {
			s.previewOlderVersions(ctx, b, v, rules, page.Items, now, history, bucketLock, result)
		}
		if len(markerRules) > 0 {
			s.previewDeleteMarkers(ctx, b, markerRules, page.Items, now, history, bucketLock, result)
		}
	}
	return nil
}

func previewsDeleteMarker(r api.ObjectLifecycleRule) bool {
	if r.Expiration == nil || len(r.Filter.Tags) != 0 {
		return false
	}
	if marker := r.Expiration.ExpiredObjectDeleteMarker; marker != nil {
		return *marker
	}
	return previewsCurrent(r)
}

// previewHistory shares the one possible split-key lookup across all
// expiration actions in this report. The provider can return data versions
// and delete markers in separate lists, so group them by key first.
func (s LifecyclePreviewService) previewHistory(ctx context.Context, b state.ObjectBucket, page ObjectVersionListPage) func(string) []ListedObjectVersion {
	histories := make(map[string][]ListedObjectVersion)
	for _, entry := range page.Items {
		histories[entry.Key] = append(histories[entry.Key], entry)
	}
	reads := DeletionService{Provider: s.Provider, BeforeRequest: s.before}
	splitHistory := sync.OnceValues(func() ([]ListedObjectVersion, error) {
		return reads.history(ctx, b, page.NextKeyMarker, api.ObjectDeletionHistoryPages)
	})
	return func(key string) []ListedObjectVersion {
		switch {
		case page.NextKeyMarker == "" || key < page.NextKeyMarker:
			return histories[key]
		case key == page.NextKeyMarker:
			if complete, err := splitHistory(); err == nil {
				return complete
			}
		}
		// A key beyond the continuation or a failed history read is unverified.
		return nil
	}
}

func previewsCurrent(r api.ObjectLifecycleRule) bool {
	return r.Expiration != nil && (r.Expiration.Days != nil || r.Expiration.Date != nil)
}

func lifecyclePreviewAction(provider Provider, recorded state.ObjectBucketVersioning, native BucketVersioning) (string, error) {
	if native.MFADelete != "" && native.MFADelete != "Disabled" {
		return "", ErrUnsupported
	}
	if recorded.State != "ready" || recorded.DesiredStatus != recorded.ObservedStatus ||
		native.Status != recorded.ObservedStatus && !state.ObjectVersioningBaseline(recorded, native.Status) {
		return "", state.ErrConflict
	}
	switch native.Status {
	case "Enabled":
		if isGCSProvider(provider) {
			return "retain_noncurrent", nil
		}
		return "create_delete_marker", nil
	case "Suspended":
		if isGCSProvider(provider) {
			return "remove_current", nil
		}
		return "create_null_delete_marker", nil
	case "":
		return "permanently_delete", nil
	default:
		return "", ErrUnavailable
	}
}

// A narrower listing is safe when one enabled expiration prefix covers all
// others. Otherwise the first page starts at the bucket root.
func lifecyclePreviewPrefix(rules []api.ObjectLifecycleRule) string {
	prefix := rules[0].Filter.Prefix
	for _, r := range rules[1:] {
		next := r.Filter.Prefix
		switch {
		case strings.HasPrefix(prefix, next):
			prefix = next
		case !strings.HasPrefix(next, prefix):
			return ""
		}
	}
	return prefix
}

func (s LifecyclePreviewService) match(ctx context.Context, bucket, versioning string, rules []api.ObjectLifecycleRule, o LifecycleObject, native string, now time.Time) (string, error) {
	var tags map[string]string
	tagsRead := false
	for i, rule := range rules {
		// As in discovery, first ask if the rule could match by age and prefix.
		// Then use observed tags for the same exact version before reporting it.
		o.Tags = rule.Filter.Tags
		decision, err := selectLifecycleAction(rules[i:i+1], o, now)
		if err != nil {
			return "", ErrUnavailable
		}
		if decision.Kind == "" {
			continue
		}
		if len(rule.Filter.Tags) != 0 && !tagsRead {
			if err := s.before(ctx); err != nil {
				return "", err
			}
			tags, err = readLifecycleTags(ctx, s.Provider, bucket, o.Key, native, versioning == "" && native == "null")
			if err != nil {
				return "", err
			}
			tagsRead = true
		}
		if lifecycleFilterMatches(rule.Filter, o.Key, tags) {
			return decision.RuleID, nil
		}
	}
	return "", nil
}
