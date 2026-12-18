package object

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) ReleaseBucketDownloadParts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var in api.ObjectDownloadPartBatchReleaseRequest
	if !decodeBucketRequest(w, r, &in) {
		return
	}
	bucket, _, ok := s.loadBucketRecord(w, r, acct)
	if !ok || !s.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionRead) {
		return
	}
	id, _, err := parseObjectDownloadBatchToken(r, bucket, in.RecoveryToken)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	store, ok := s.Host.Store().(state.ObjectDownloadURLReleaseStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	released, err := store.ReleaseObjectDownloadURLBatch(r.Context(), id)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectDownloadPartBatchRelease{Released: released})
}
