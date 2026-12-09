package object

import (
	"context"
	"errors"
	"net/http"
	"sync"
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
	var in api.ObjectSyncHeadBatchRequest
	if err := httpkit.DecodeJSONSized(r, &in, objectSyncHeadBodyLimit); err != nil || !validObjectSyncHeadBatch(in.Entries) {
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
	if store, ok := s.Host.Store().(state.ObjectBucketOverlayStore); ok {
		// Branches need the gateway's parent read-through and tombstone checks.
		if _, err := store.ObjectBucketOverlay(r.Context(), bucket.ID); err == nil {
			BucketProblem(w, objectstorage.ErrUnsupported)
			return
		} else if !errors.Is(err, state.ErrNotFound) {
			BucketProblem(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), objectSyncHeadBatchTimeout)
	defer cancel()
	result := api.ObjectSyncHeadBatch{Entries: make([]api.ObjectSyncHeadResult, len(in.Entries))}
	record := s.CustomerObjectRequestRecorder(bucket)
	workers := min(objectSyncHeadWorkers, len(in.Entries))
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			for i := worker; i < len(in.Entries); i += workers {
				result.Entries[i] = s.readSyncHead(ctx, bucket, provider, in.Entries[i], record)
			}
		})
	}
	group.Wait()
	httpkit.WriteJSON(w, http.StatusOK, result)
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

func (s *Service) readSyncHead(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, target api.ObjectSyncHeadTarget, record func(context.Context) error) api.ObjectSyncHeadResult {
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
	tags := response.Header.Values("ETag")
	if len(tags) != 1 || !utf8.ValidString(tags[0]) || !objectstorage.ValidExactETag(tags[0]) {
		return result
	}
	if native != "" {
		version, err := objectstorage.ProviderReadVersionHeader(provider, response)
		if err != nil || version != native || len(response.Header.Values("X-Amz-Version-Id")) > 1 {
			return result
		}
	}
	result.Status, result.ETag, result.SizeBytes = api.ObjectSyncHeadObserved, tags[0], &response.ContentLength
	return result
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
