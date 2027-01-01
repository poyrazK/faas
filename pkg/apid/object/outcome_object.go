package object

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

// outcomeObjectTimeout bounds one lookup of an outcome check.
const outcomeObjectTimeout = 10 * time.Second

// OutcomeObject reads the size and write time of key in the app's production
// bucket of that name, for an outcome check (ADR-20261225110748 §3). It
// returns nil when the bucket holds no such object, and state.ErrNotFound when
// the app has no such bucket. The request is counted like any other read.
func (s *Service) OutcomeObject(ctx context.Context, accountID, appID, name, key string) (*outcomecheck.Object, error) {
	if !s.ObjectStorageEnabled() {
		return nil, ErrObjectStorageDisabled
	}
	if !objectstorage.ValidRequestKey(key) {
		return nil, objectstorage.ErrInvalid
	}
	bucket, err := s.outcomeBucket(ctx, accountID, appID, name)
	if err != nil {
		return nil, err
	}
	if bucket.State != "ready" {
		return nil, state.ErrConflict
	}
	if err := s.syncHeadOverlayCheck(ctx, bucket); err != nil {
		return nil, err
	}
	backend, err := s.Host.ObjectStorage().Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, outcomeObjectTimeout)
	defer cancel()
	response, err := sendSyncHead(ctx, bucket, backend.Provider, key, "", s.CustomerObjectRequestRecorder(bucket))
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if objectMissing(response) {
		return nil, nil
	}
	written, err := http.ParseTime(response.Header.Get("Last-Modified"))
	if response.StatusCode != http.StatusOK || response.ContentLength < 0 || err != nil {
		return nil, objectstorage.ErrUnavailable
	}
	return &outcomecheck.Object{SizeBytes: response.ContentLength, WrittenAt: written}, nil
}

// outcomeBucket finds the app's production bucket called name. One that is
// being made or removed answers only when no other is ready.
func (s *Service) outcomeBucket(ctx context.Context, accountID, appID, name string) (state.ObjectBucket, error) {
	store, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok {
		return state.ObjectBucket{}, objectstorage.ErrUnavailable
	}
	buckets, err := store.ListObjectBuckets(ctx, accountID, appID)
	if err != nil {
		return state.ObjectBucket{}, err
	}
	var found state.ObjectBucket
	for _, bucket := range buckets {
		if strings.EqualFold(bucket.Name, name) && state.ProductionDeploymentScope(bucket.Scope) && bucket.State != "deleted" &&
			(found.ID == "" || found.State != "ready") {
			found = bucket
		}
	}
	if found.ID == "" {
		return found, state.ErrNotFound
	}
	return found, nil
}

// objectMissing reports whether a HEAD answered that the bucket holds no such
// object, or that its newest version is a delete marker.
func objectMissing(response *http.Response) bool {
	markers := response.Header.Values("X-Amz-Delete-Marker")
	return response.StatusCode == http.StatusNotFound ||
		response.StatusCode == http.StatusMethodNotAllowed && len(markers) == 1 && markers[0] == "true"
}
