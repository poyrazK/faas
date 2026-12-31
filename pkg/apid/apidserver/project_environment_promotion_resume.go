package apidserver

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	promotionapi "github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/state"
)

// resumeProjectEnvironmentPromotion finishes a promotion that stopped part
// way (ADR-20261224221500 amendment 1). It needs no promotion token: the
// record holds the identity that was admitted, and approved where the target
// is protected, and the plan is rebuilt and must still have that identity.
func (s *server) resumeProjectEnvironmentPromotion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := promotionapi.DetachRequest(r.Context())
	defer cancel()
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key == "" || len(key) > 255 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Idempotency-Key required", "resuming a promotion requires an Idempotency-Key of 1..255 characters"))
		return
	}
	promotion, workloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, r.PathValue("slug"), r.PathValue("environment"), r.PathValue("promotion"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment promotion not found", "no promotion exists with that id"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load environment promotion"))
		return
	}
	if promotion.Status == "succeeded" && promotion.RollbackStatus == "" {
		writeJSON(w, http.StatusOK, projectEnvironmentPromotionResponse(promotion, workloads))
		return
	}
	verified, problem := s.promotionIsVerified(ctx, acct, promotion)
	if problem == nil {
		problem = promotionapi.ResumeProblem(promotion, verified, time.Now())
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	plan, wire, problem := s.storedPromotionResumePlan(ctx, acct, promotion, workloads)
	if problem == nil {
		problem = validateProjectEnvironmentPromotionResume(wire, promotion, workloads, plan)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.audit.Emit(ctx, "project.environment.promotion_resumed", &acct.ID, map[string]any{
		"promotion_id": promotion.ID, "project_slug": promotion.ProjectSlug,
		"from_environment": promotion.FromEnvironment, "to_environment": promotion.ToEnvironment,
	})
	response, problem := s.dispatchProjectEnvironmentPromotion(ctx, acct, promotion, workloads, plan)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, promotionResponseHTTPStatus(response), response)
}
