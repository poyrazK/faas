package object

import (
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) GetBucketObjectSyncChecksum(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	keys, versions, conditions := query["key"], query["version_id"], r.Header.Values("If-Match")
	if err != nil || len(keys) != 1 || len(versions)+len(conditions) != 1 {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	req := objectstorage.SignRequest{Method: http.MethodGet, Key: keys[0], ChecksumMode: "ENABLED"}
	if len(versions) == 1 {
		req.VersionID = versions[0]
	} else {
		req.IfMatch = conditions[0]
	}
	if err := req.Validate(api.MaxObjectSinglePutBytes); err != nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	b, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok || !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionRead) {
		return
	}
	backend := s.controlBucketBackend(b)
	if !backend.VerifiedDownloadSHA256 && !backend.VerifiedMultipartDownloadSHA256 {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	nativeVersion, err := s.resolveImmutableDownloadVersion(r.Context(), b, req.Key, req.VersionID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	layout, err := s.multipartDownloadLayout(r.Context(), b, provider, req, nativeVersion)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out := api.ObjectSyncChecksum{ETag: layout.etag, VersionID: req.VersionID, SizeBytes: layout.size}
	switch {
	case layout.fullSHA256 != "" && backend.VerifiedDownloadSHA256:
		out.SHA256 = layout.fullSHA256
	case layout.manifest != nil && backend.VerifiedMultipartDownloadSHA256:
		out.MultipartChecksum = layout.manifest
	default:
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
