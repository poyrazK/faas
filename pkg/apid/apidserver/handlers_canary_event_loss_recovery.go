package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) internalRecoverCanaryEventLoss(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	d, err := s.store.DeploymentByID(ctx, r.PathValue("id"))
	if err != nil {
		s.internalSafeDeployLookupError(w, r, err, "deployment")
		return
	}
	app, err := s.store.AppByID(ctx, d.AppID)
	if err != nil {
		s.internalSafeDeployLookupError(w, r, err, "deployment")
		return
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		s.internalSafeDeployLookupError(w, r, err, "deployment")
		return
	}
	r = r.WithContext(context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true))
	s.recoverCanaryEventLoss(w, r, acct, app, d)
}

func (s *server) recoverCanaryEventLoss(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, d state.Deployment) {
	var req api.CanaryEventLossRecoveryRequest
	if err := decodeJSON(r, &req); err != nil || req.ExpectedStep < 0 {
		api.WriteProblem(w, api.ErrValidation("supply a nonnegative expected_step"))
		return
	}
	store, ok := s.store.(state.CanaryEventLossRecoveryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("event loss recovery unavailable"))
		return
	}
	var updated state.Deployment
	var auditID int64
	problem, err := s.withBindingCheckedCanaryAbort(r, acct, app, d, func(ctx context.Context) error {
		var err error
		updated, auditID, err = store.RecoverCanaryEventLoss(ctx, acct.ID, app.ID, d.ID, req.ExpectedStep)
		return err
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !s.writeCanaryAdvanceError(r.Context(), w, err, d.ID, req.ExpectedStep, d.CanaryStep) {
		return
	}
	if auditID != 0 {
		s.notifyCanaryTraffic(r, app, updated)
	}
	writeJSON(w, http.StatusOK, api.CanaryEventLossRecoveryResponse{Aborted: auditID != 0, AuditID: int64ToAuditIDString(auditID)})
}
