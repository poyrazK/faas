package object

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestBucketUploadCapacityUsesBucketWriteAuthority(t *testing.T) {
	service, _, account, app, bucket := newStorageControlFixture(t, state.NewMemStore(), "http://127.0.0.1:1")
	get := func(key *state.APIKey) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(authmw.WithPrincipal(t.Context(), account, key, nil), http.MethodGet, "/upload-capacity", nil)
		r.SetPathValue("slug", app.Slug)
		r.SetPathValue("bucket", bucket.ID)
		w := httptest.NewRecorder()
		service.GetObjectBucketUploadCapacity(w, r, account)
		return w
	}
	refused := get(&state.APIKey{ID: uuid.NewString(), Scopes: []string{api.ScopeStorageWrite}})
	if refused.Code != http.StatusForbidden {
		t.Fatalf("ungranted capacity request: %d %s", refused.Code, refused.Body)
	}
	w := get(nil)
	var capacity api.ObjectBucketUploadCapacity
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &capacity) != nil || !capacity.Fresh || capacity.BucketAvailableBytes == nil || capacity.UnfinishedUploads != 0 {
		t.Fatalf("unexpected capacity preview: %d %s", w.Code, w.Body)
	}
	if capacity.InventoryBytes == nil || capacity.InventoryObservedAt == nil || capacity.BucketCapacityBytes == nil || capacity.MultipartReservedBytes == nil || *capacity.MultipartReservedBytes != 0 || capacity.FixedMultipartUploadBytes == nil || *capacity.FixedMultipartUploadBytes != 0 {
		t.Fatalf("capacity breakdown missing known inventory or reservations: %s", w.Body)
	}
}

func TestBucketQuotaProblemCarriesLimitKind(t *testing.T) {
	w := httptest.NewRecorder()
	BucketProblem(w, &state.ObjectStorageLimitError{Kind: "bucket_bytes", Limit: 80, Observed: 81, Cause: state.ErrObjectCapacity})
	var problem api.Problem
	if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.LimitKind != "bucket_bytes" || problem.Limit == nil || *problem.Limit != 80 || problem.Observed == nil || *problem.Observed != 81 {
		t.Fatalf("unexpected capacity problem: %d %s", w.Code, w.Body)
	}
}
