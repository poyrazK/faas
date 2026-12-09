package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getOperatorMultipartRecovery(w http.ResponseWriter, r *http.Request, _ state.Account) {
	q := r.URL.Query()
	backend := q.Get("backend")
	if !api.ValidOperatorMultipartBackendID(backend) {
		api.WriteProblem(w, api.ErrValidation("backend must be a storage backend ID"))
		return
	}
	prob, limit := api.ParseLimit(q.Get("limit"), api.OperatorMultipartRecoveryDefaultLimit, api.OperatorMultipartRecoveryMaxLimit, "multipart recovery")
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	offset, prob := parseOperatorJobOffset(q.Get("offset"))
	if prob != nil || offset > api.OperatorMultipartRecoveryMaxOffset {
		api.WriteProblem(w, api.ErrValidation("offset must be a supported non-negative integer"))
		return
	}
	store, ok := s.store.(state.OperatorMultipartRecoveryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("multipart recovery inspection is unavailable"))
		return
	}
	page, err := store.ListOperatorMultipartRecovery(r.Context(), backend, limit, offset)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the multipart recovery queue"))
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *server) postOperatorMultipartRetry(w http.ResponseWriter, r *http.Request, actor state.Account) {
	q := r.URL.Query()
	uploadID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || uploadID == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("upload ID must be a UUID"))
		return
	}
	if q.Get("confirm") != "true" {
		api.WriteProblem(w, api.ErrValidation("confirm=true is required to advance a multipart retry"))
		return
	}
	reason, prob := parseRequiredOperatorJobReason(q.Get("reason"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	operation := q.Get("operation")
	expectedRetryAt, err := time.Parse(time.RFC3339Nano, q.Get("expected_retry_at"))
	if !api.ValidOperatorMultipartRetryOperation(operation) || err != nil || expectedRetryAt.IsZero() {
		api.WriteProblem(w, api.ErrValidation("operation and expected_retry_at must match the inspected upload"))
		return
	}
	store, ok := s.store.(state.OperatorMultipartRecoveryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("multipart recovery retry is unavailable"))
		return
	}
	result, err := store.AdvanceOperatorMultipartRetry(r.Context(), state.OperatorMultipartRetry{
		UploadID: uploadID, Operation: operation, ExpectedRetryAt: expectedRetryAt, ActorID: actor.ID, Reason: reason,
		TraceID: middleware.TraceIDFrom(r), PauseInitiation: !s.object.ObjectStorageEnabled(),
	})
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Multipart retry cannot be advanced",
			"Refresh the queue and check the operation, retry time, active lease, or required cleanup wait. Only scheduled configuration and temporary retries can be advanced."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not schedule multipart recovery"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}
