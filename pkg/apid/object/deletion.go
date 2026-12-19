package object

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) deletionService(b state.ObjectBucket, p objectstorage.Provider) objectstorage.DeletionService {
	st, _ := s.Host.Store().(state.ObjectDeletionStore)
	metrics, _ := s.Host.Store().(state.ObjectStorageProviderUsageStore)
	return objectstorage.DeletionService{Store: st, Provider: p, BeforeRequest: objectstorage.VersioningRequestRecorder(metrics, b.ID)}
}
func controlDeletionID(r *http.Request) (string, error) {
	values := r.Header.Values("X-Gregale-Delete-Id")
	if len(values) == 0 {
		return uuid.NewString(), nil
	}
	if len(values) != 1 {
		return "", objectstorage.ErrInvalid
	}
	id, e := uuid.Parse(values[0])
	if e != nil || id.String() != values[0] {
		return "", objectstorage.ErrInvalid
	}
	return id.String(), nil
}
func (s *Service) CreateObjectDeletion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	b, _, p, ok := s.loadBucket(w, r, acct, true)
	if !ok || !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionWrite) {
		return
	}
	var input api.ObjectDeletionRequest
	if !decodeObjectDeletion(w, r, &input) {
		return
	}
	if input.VersionID != "" && !state.ValidObjectVersionID(input.VersionID) {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	j, e := s.deletionService(b, p).StartRequest(r.Context(), b, input, s.Host.ObjectStorage().Accounting)
	if e != nil && (!deletionAnswersWithReceipt(j) || !deletionMatchesRequest(j, input)) {
		BucketProblem(w, e)
		return
	}
	status := http.StatusAccepted
	if j.State == "completed" || j.State == "failed" {
		status = http.StatusOK
	}
	httpkit.WriteJSON(w, status, j.ObjectDeletion)
}

// deletionStillPending reports a failed start whose journal may still delete
// the object: a dispatched attempt, or a guarded preparation deferred by a
// transient head check. The caller gets the receipt to poll instead of an
// error that reads as "nothing happened".
func deletionStillPending(j state.ObjectDeletion) bool {
	return j.State == "dispatched" || j.State == "prepared" &&
		(j.LastErrorCode == "provider_uncertain" || j.LastErrorCode == "configuration")
}

// deletionAnswersWithReceipt reports a failed start answered with its journal:
// a pending one, or a precondition mismatch, which answers with its failed
// receipt exactly as a replay of the same request would.
func deletionAnswersWithReceipt(j state.ObjectDeletion) bool {
	return deletionStillPending(j) || j.State == "failed" && j.LastErrorCode == "precondition_failed"
}

// deletionMatchesRequest reports whether a journal returned with an error
// belongs to this request. A reused deletion ID with a different key,
// selector or precondition gets the store's conflict, never the other
// request's receipt.
func deletionMatchesRequest(j state.ObjectDeletion, req api.ObjectDeletionRequest) bool {
	return j.ID == req.ID && j.Key == req.Key && j.Selector == req.VersionID &&
		j.ExpectedCurrentVersionID == req.ExpectedCurrentVersionID && j.Lifecycle == nil
}

func (s *Service) GetObjectDeletion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	b, _, ok := s.loadBucketRecord(w, r, acct)
	if !ok || !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionWrite) {
		return
	}
	st, ok := s.Host.Store().(state.ObjectDeletionStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	j, e := st.GetObjectDeletion(r.Context(), b.AccountID, b.ID, r.PathValue("deletion"))
	if e != nil {
		BucketProblem(w, e)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, j.ObjectDeletion)
}
func (s *Service) DeleteMutableBucketObject(ctx context.Context, b state.ObjectBucket, p objectstorage.Provider, key, selector, id string) (state.ObjectDeletion, error) {
	// The deletion journal owns admission and recovery drainage. A second
	// generic request receipt cannot be settled by original deletion recovery.
	j, err := s.deletionService(b, p).Start(ctx, b, key, selector, id, s.Host.ObjectStorage().Accounting)
	if err == nil && j.State != "completed" {
		err = objectstorage.ErrUnavailable
	}
	return j, err
}

func decodeObjectDeletion(w http.ResponseWriter, r *http.Request, out *api.ObjectDeletionRequest) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.MaxObjectDeletionBodyBytes))
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(out) != nil || d.Decode(&extra) != io.EOF {
		BucketProblem(w, objectstorage.ErrInvalid)
		return false
	}
	return true
}
