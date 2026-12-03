package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) sweepReleaseEventWatchRollbacks(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventWatchRollbackStore)
	if !ok {
		return
	}
	rows, err := store.DueReleaseEventWatchRollbacks(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		s.log.Warn("list event watch rollbacks", "err", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
		code, err := s.requestReleaseEventWatchRollback(bounded, row)
		cancel()
		if err != nil {
			s.log.Warn("request event watch rollback", "window", row.WindowID, "err", err)
		}
		if code != "" {
			if err := store.BlockReleaseEventWatchRollback(ctx, row, code); err != nil {
				s.log.Warn("record blocked event watch rollback", "window", row.WindowID, "code", code, "err", err)
			}
		}
	}
}

func (s *server) requestReleaseEventWatchRollback(ctx context.Context, row state.ReleaseEventWatchRollbackCandidate) (string, error) {
	reason := "Post-cutover event loss exceeded the release budget"
	expired := state.CodeReleaseEventLossWatchExpired
	if row.Trigger == api.ReleaseEventExecutionRollbackTrigger {
		reason = "Post-cutover terminal event handler failures exceeded the release budget"
		expired = state.CodeReleaseEventExecutionWatchExpired
		if row.PredecessorID == "" {
			return state.CodeReleaseEventExecutionNoPredecessor, nil
		}
	}
	if row.Expired {
		return expired, nil
	}
	current, err := s.store.DeploymentByID(ctx, row.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	if err != nil {
		return "", err
	}
	if current.AppID != row.AppID || current.Status != state.DeployLive || !state.IsProductionScope(current.Scope) {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	app, err := s.store.AppByID(ctx, row.AppID)
	if err != nil {
		return "", err
	}
	if app.AccountID != row.AccountID {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	if graph, ok := s.store.(state.ProjectReleaseSetStore); ok && app.ProjectID != "" {
		_, serving, err := graph.ResolveProjectRelease(ctx, app.ID, "production", "")
		if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
			return state.CodeReleaseEventLossTargetChanged, nil
		}
		if err != nil {
			return "", err
		}
		if serving == current.ID {
			return api.CodeProjectReleaseRollbackRequired, nil
		}
		if serving != "" {
			return state.CodeReleaseEventLossTargetChanged, nil
		}
	}
	if current.TrafficPercent != 100 {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	acct, err := s.store.AccountByID(ctx, row.AccountID)
	if err != nil {
		return "", err
	}
	resource, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return "", err
	}
	if !resource.MayDeploy() {
		return "account_deploy_blocked", nil
	}
	op, _, problem := s.prepareCheckedRollback(state.WithReleaseEventWatchRollback(ctx, row.WindowID, row.Trigger), acct, app, api.RollbackRequest{
		TargetDeploymentID: &row.PredecessorID, ExpectedCurrentDeploymentID: &row.DeploymentID,
		Reason: reason,
	})
	if problem != nil {
		if problem.Status < http.StatusInternalServerError {
			return problem.Code, nil
		}
		return "", problem
	}
	s.log.Info("event watch rollback requested", "deployment", row.DeploymentID, "target", row.PredecessorID, "operation", op.ID)
	return "", nil
}
