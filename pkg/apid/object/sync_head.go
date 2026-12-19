package object

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	objectSyncHeadWorkers      = 8
	objectSyncHeadTimeout      = 3 * time.Second
	objectSyncHeadBatchTimeout = 24 * time.Second
	// A 1024-byte key can occupy 6144 bytes after JSON escaping.
	objectSyncHeadBodyLimit = 384 << 10
)

var (
	objectSyncHeadSlots  = make(chan struct{}, 32)
	objectSyncHeadClient = http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

func (s *Service) BatchBucketObjectSyncHead(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	scope, ok := parseObjectSyncHeadTagScope(r)
	var in api.ObjectSyncHeadBatchRequest
	if !ok || httpkit.DecodeJSONSized(r, &in, objectSyncHeadBodyLimit) != nil || !validObjectSyncHeadBatch(in.Entries) {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	bucket, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok || !s.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionRead) {
		return
	}
	if err := s.syncHeadOverlayCheck(r.Context(), bucket); err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, s.runSyncHeadBatch(r.Context(), bucket, provider, in.Entries, scope))
}

// parseObjectSyncHeadTagScope reads the optional single tag_scope query value.
func parseObjectSyncHeadTagScope(r *http.Request) (api.ObjectSyncHeadTagScope, bool) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	scope := api.ObjectSyncHeadTagScope(query.Get("tag_scope"))
	if err != nil || len(query["tag_scope"]) > 1 || scope != "" && scope != api.ObjectSyncHeadVersionedTags && scope != api.ObjectSyncHeadCurrentTags {
		return "", false
	}
	return scope, true
}

// syncHeadOverlayCheck refuses branch buckets: they need the gateway's parent
// read-through and tombstone checks.
func (s *Service) syncHeadOverlayCheck(ctx context.Context, bucket state.ObjectBucket) error {
	store, ok := s.Host.Store().(state.ObjectBucketOverlayStore)
	if !ok {
		return nil
	}
	if _, err := store.ObjectBucketOverlay(ctx, bucket.ID); err == nil {
		return objectstorage.ErrUnsupported
	} else if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	return nil
}

func (s *Service) runSyncHeadBatch(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider,
	entries []api.ObjectSyncHeadTarget, scope api.ObjectSyncHeadTagScope,
) api.ObjectSyncHeadBatch {
	ctx, cancel := context.WithTimeout(ctx, objectSyncHeadBatchTimeout)
	defer cancel()
	tagger, tagsSupported := provider.(objectstorage.ObjectVersionTagger)
	result := api.ObjectSyncHeadBatch{
		TagsSupported: tagsSupported, EncodingAndLanguageSupported: true,
		Entries: make([]api.ObjectSyncHeadResult, len(entries)), HTTPMetadataSupported: true, UserMetadataSupported: true,
	}
	record := s.CustomerObjectRequestRecorder(bucket)
	var tagsUnsupported atomic.Bool
	workers := min(objectSyncHeadWorkers, len(entries))
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			for i := worker; i < len(entries); i += workers {
				result.Entries[i] = s.readSyncHead(ctx, bucket, provider, entries[i], record, tagger, scope, &tagsUnsupported)
			}
		})
	}
	group.Wait()
	if scope == "" || tagsUnsupported.Load() {
		// Tag support is a claim about this response: only a scoped request
		// whose lookups all ran can say a nil tag set means "no tags".
		result.TagsSupported = false
	}
	return result
}

func validObjectSyncHeadBatch(entries []api.ObjectSyncHeadTarget) bool {
	if len(entries) == 0 || len(entries) > api.MaxObjectSyncHeadBatch {
		return false
	}
	seen := make(map[api.ObjectSyncHeadTarget]struct{}, len(entries))
	for _, entry := range entries {
		if !objectstorage.ValidRequestKey(entry.Key) ||
			entry.VersionID != "" && (entry.VersionID == "null" || !state.ValidObjectVersionID(entry.VersionID)) {
			return false
		}
		if _, duplicate := seen[entry]; duplicate {
			return false
		}
		seen[entry] = struct{}{}
	}
	return true
}

func (s *Service) readSyncHead(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, target api.ObjectSyncHeadTarget, record func(context.Context) error,
	tagger objectstorage.ObjectVersionTagger, scope api.ObjectSyncHeadTagScope, tagsUnsupported *atomic.Bool,
) api.ObjectSyncHeadResult {
	result := api.ObjectSyncHeadResult{ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadUnverified}
	ctx, cancel := context.WithTimeout(ctx, objectSyncHeadTimeout)
	defer cancel()
	select {
	case objectSyncHeadSlots <- struct{}{}:
		defer func() { <-objectSyncHeadSlots }()
	case <-ctx.Done():
		return result
	}
	if ctx.Err() != nil {
		return result
	}

	native, err := s.resolveSignedDownloadVersion(ctx, bucket, provider, target.Key, target.VersionID)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, objectstorage.ErrNotFound) {
		result.Status = api.ObjectSyncHeadMissing
		return result
	}
	if err != nil {
		return result
	}
	response, err := sendSyncHead(ctx, bucket, provider, target.Key, native, record)
	if err != nil {
		return result
	}
	defer func() { _ = response.Body.Close() }()
	markers := response.Header.Values("X-Amz-Delete-Marker")
	if response.StatusCode == http.StatusNotFound ||
		response.StatusCode == http.StatusMethodNotAllowed && len(markers) == 1 && markers[0] == "true" {
		result.Status = api.ObjectSyncHeadMissing
		return result
	}
	if response.StatusCode != http.StatusOK || response.ContentLength < 0 ||
		len(markers) > 0 && (len(markers) != 1 || markers[0] != "false") {
		return result
	}
	etags := response.Header.Values("ETag")
	if len(etags) != 1 || !utf8.ValidString(etags[0]) || !objectstorage.ValidExactETag(etags[0]) {
		return result
	}
	if native != "" || tagger != nil && scope != "" {
		version, err := objectstorage.ProviderReadVersionHeader(provider, response)
		if err != nil || native != "" && version != native || len(response.Header.Values("X-Amz-Version-Id")) > 1 {
			return result
		}
		if tagger != nil && scope == api.ObjectSyncHeadVersionedTags && (version == "" || version == "null") {
			// Versioned scope skips mutable revisions, so this entry's tags are
			// unknown, not empty: the batch must not claim tag support.
			tagsUnsupported.Store(true)
		}
		if tagger != nil && scope != "" && (scope == api.ObjectSyncHeadCurrentTags || version != "" && version != "null") {
			if err := record(ctx); err != nil {
				return result
			}
			out, err := tagger.GetObjectVersionTags(ctx, bucket.PhysicalName, target.Key, version)
			switch {
			case errors.Is(err, objectstorage.ErrUnsupported):
				// This provider can verify the object revision but offers no tag
				// lookup: report the revision without tags in either scope, and
				// mark the batch as unable to verify tags.
				tagsUnsupported.Store(true)
			case err != nil || out.Tags == nil || out.ProviderVersionID != version ||
				objectstorage.ValidateObjectMetadata(objectstorage.ObjectMetadata{Tags: out.Tags}) != nil:
				return result
			case version == "" || version == "null":
				// A mutable current object can be replaced between the HEAD and
				// the tag lookup. Bind its tags to the observed revision by
				// confirming the same revision is still current afterwards.
				if !s.syncHeadStillCurrent(ctx, bucket, provider, target.Key, record, etags[0], response.ContentLength, version) {
					return result
				}
				result.Tags = out.Tags
			default:
				result.Tags = out.Tags
			}
		}
	}
	result.Status, result.ETag, result.SizeBytes = api.ObjectSyncHeadObserved, etags[0], &response.ContentLength
	result.HTTPMetadata = syncHeadHTTPMetadata(response.Header)
	result.UserMetadata = syncHeadUserMetadata(response.Header)
	return result
}

func (s *Service) syncHeadStillCurrent(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, key string,
	record func(context.Context) error, etag string, size int64, version string,
) bool {
	response, err := sendSyncHead(ctx, bucket, provider, key, "", record)
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	etags := response.Header.Values("ETag")
	if response.StatusCode != http.StatusOK || response.ContentLength != size || len(etags) != 1 || etags[0] != etag ||
		len(response.Header.Values("X-Amz-Version-Id")) > 1 {
		return false
	}
	again, err := objectstorage.ProviderReadVersionHeader(provider, response)
	return err == nil && again == version
}

func syncHeadHTTPMetadata(headers http.Header) *api.ObjectHTTPMetadata {
	if len(headers.Values("Content-Type")) > 1 || len(headers.Values("Content-Disposition")) > 1 {
		return nil
	}
	// Cache-Control, Content-Encoding and Content-Language are list fields.
	metadata := api.ObjectHTTPMetadata{
		ContentType:        headers.Get("Content-Type"),
		CacheControl:       strings.Join(headers.Values("Cache-Control"), ", "),
		ContentDisposition: headers.Get("Content-Disposition"),
		ContentEncoding:    strings.Join(headers.Values("Content-Encoding"), ", "),
		ContentLanguage:    strings.Join(headers.Values("Content-Language"), ", "),
	}
	for _, value := range []string{metadata.ContentType, metadata.CacheControl, metadata.ContentDisposition, metadata.ContentEncoding, metadata.ContentLanguage} {
		if !utf8.ValidString(value) || objectstorage.ValidateContentType(value) != nil {
			return nil
		}
	}
	return &metadata
}

func syncHeadUserMetadata(headers http.Header) map[string]string {
	if missing := headers.Values("X-Amz-Missing-Meta"); len(missing) != 0 && (len(missing) != 1 || missing[0] != "0") {
		return nil
	}
	metadata := make(map[string]string)
	for name, values := range headers {
		lower := strings.ToLower(name)
		key, ok := strings.CutPrefix(lower, "x-amz-meta-")
		if !ok {
			key, ok = strings.CutPrefix(lower, "x-goog-meta-")
		}
		if !ok || objectstorage.IsReservedObjectMetadataKey(key) {
			continue
		}
		if _, exists := metadata[key]; exists || len(values) != 1 {
			return nil
		}
		metadata[key] = values[0]
	}
	normalized, err := objectstorage.NormalizeObjectUserMetadata(metadata)
	if err != nil {
		return nil
	}
	return normalized
}

func sendSyncHead(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, key, native string, record func(context.Context) error) (*http.Response, error) {
	var signed objectstorage.SignedRequest
	var err error
	const expiresIn = 30
	if native == "" {
		signed, err = objectstorage.PresignObjectRead(ctx, provider, bucket.PhysicalName, http.MethodHead, key, expiresIn)
	} else {
		signer, ok := provider.(objectstorage.VersionReadPresigner)
		if !ok {
			return nil, objectstorage.ErrUnsupported
		}
		signed, err = signer.PresignVersionRead(ctx, bucket.PhysicalName, http.MethodHead, key, native, false, expiresIn)
	}
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, signed.URL, nil)
	if err != nil {
		return nil, objectstorage.ErrUnavailable
	}
	req.Header.Set("Accept-Encoding", "identity")
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	if err := record(ctx); err != nil {
		return nil, err
	}
	response, err := objectSyncHeadClient.Do(req)
	if err != nil {
		// Transport errors can contain the private presigned URL.
		return nil, objectstorage.ErrUnavailable
	}
	objectstorage.NormalizeProviderResponse(provider, response)
	return response, nil
}
