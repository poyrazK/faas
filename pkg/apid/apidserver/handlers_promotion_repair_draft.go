package apidserver

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) promotionRepairDraft(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	attempt := r.PathValue("attempt_id")
	if !api.ValidDeploymentAttemptID(attempt) {
		api.WriteProblem(w, api.ErrValidation("attempt_id must be 32 lowercase hexadecimal characters"))
		return
	}
	receipts, hasReceipts := s.store.(state.DeploymentPromotionReceiptStore)
	drafts, hasDrafts := s.store.(state.PromotionRepairDraftStore)
	if !hasReceipts || !hasDrafts {
		api.WriteProblem(w, api.ErrCapacity("promotion repair drafts unavailable"))
		return
	}
	ctx := r.Context()
	receipt, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, attempt)
	if errors.Is(err, state.ErrNotFound) || err == nil && (receipt.AppID != app.ID || receipt.AttemptID != attempt) {
		s.notFound(w, "no retained promotion failure for this repair")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the failed promotion"))
		return
	}
	if !api.ValidPreviewReviewPath(receipt.RollbackVerificationPath()) {
		if _, err := s.savedPreviewRepairFailure(ctx, receipt, app.ID, attempt); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				s.notFound(w, "no retained promotion failure for this repair")
			} else {
				api.WriteProblem(w, api.ErrCapacity("could not read the original rollout outcome"))
			}
			return
		}
	}
	draft, err := drafts.PromotionRepairDraft(ctx, receipt)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the promotion repair draft"))
		return
	}
	if r.Method != http.MethodPut {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no draft has been registered for this promotion")
			return
		}
		writeJSON(w, http.StatusOK, draft)
		return
	}
	var request api.RegressionRepairRegistration
	if !httpkit.DecodeJSONLimit(w, r, &request, 1024) {
		return
	}
	if !validRepairRegistration(request) {
		api.WriteProblem(w, api.ErrValidation("pass the draft PR number, reviewed base and fix commits, and tested Git tree"))
		return
	}
	if draft.RegressionRepairRegistration == request {
		writeJSON(w, http.StatusOK, draft)
		return
	}
	changed := api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged, "Promotion repair changed",
		"The failed release and GitHub draft must still match the reviewed repository, base and fix commit. Reopen the repair before retrying.")
	if draft.PRNumber >= request.PRNumber {
		api.WriteProblem(w, changed)
		return
	}
	repository, problem := s.reviewedRepairRepository(r, app, receipt.DeploymentID, request, changed)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	draft = api.RegressionIncidentRepair{RegressionRepairRegistration: request, Repository: repository}
	err = drafts.SavePromotionRepairDraft(ctx, receipt, draft)
	switch {
	case errors.Is(err, state.ErrReleaseReviewChanged):
		api.WriteProblem(w, changed)
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not register the promotion repair draft"))
	default:
		writeJSON(w, http.StatusOK, draft)
	}
}
