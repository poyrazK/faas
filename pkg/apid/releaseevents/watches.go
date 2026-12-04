package releaseevents

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// LossWatch reads a release's post-cutover event loss watch, or nil.
func LossWatch(ctx context.Context, store state.Store, log *slog.Logger, deploymentID string) *api.ReleaseEventLossWatch {
	reader, ok := store.(state.ReleaseEventLossWatchStore)
	if !ok {
		return nil
	}
	report, err := reader.ReadReleaseEventLossWatch(ctx, deploymentID)
	if err != nil {
		log.Warn("read release event loss watch", "deployment", deploymentID, "err", err)
	}
	return report
}

// ExecutionWatch reads a release's post-cutover handler failure watch, or nil.
func ExecutionWatch(ctx context.Context, store state.Store, log *slog.Logger, deploymentID string) *api.ReleaseEventExecutionWatch {
	reader, ok := store.(state.ReleaseEventExecutionWatchStore)
	if !ok {
		return nil
	}
	report, err := reader.ReadReleaseEventExecutionWatch(ctx, deploymentID)
	if err != nil {
		log.Warn("read release event execution watch", "deployment", deploymentID, "err", err)
	}
	return report
}

// HandlerCheckReport reads a release's event handler check, or nil.
func HandlerCheckReport(ctx context.Context, store state.Store, log *slog.Logger, deploymentID string) *api.ReleaseEventHandlerCheck {
	reader, ok := store.(state.ReleaseEventHandlerCheckStore)
	if !ok {
		return nil
	}
	report, err := reader.ReadReleaseEventHandlerCheck(ctx, deploymentID)
	if err != nil {
		log.Warn("read release event handler check", "deployment", deploymentID, "err", err)
	}
	return report
}

// SweepLossWatches samples due event loss watches.
func SweepLossWatches(ctx context.Context, store state.ReleaseEventLossWatchStore, log *slog.Logger) {
	ids, err := store.DueReleaseEventLossWatches(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list release event loss watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		report, err := store.SampleReleaseEventLossWatch(bounded, id)
		cancel()
		if err != nil {
			log.Warn("sample release event loss watch", "window", id, "err", err)
		} else if report != nil && report.AlertedAt != nil && report.ObservedAt.Equal(*report.AlertedAt) {
			log.Warn("release event loss exceeded", "deployment", report.DeploymentID, "lost", report.LostEventCount, "budget", report.MaxEventLoss)
		}
	}
}

// SweepExecutionWatches samples due handler failure watches.
func SweepExecutionWatches(ctx context.Context, store state.Store, log *slog.Logger) {
	watches, ok := store.(state.ReleaseEventExecutionWatchStore)
	if !ok {
		return
	}
	ids, err := watches.DueReleaseEventExecutionWatches(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list release event execution watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := watches.SampleReleaseEventExecutionWatch(bounded, id)
		cancel()
		if err != nil {
			log.Warn("sample release event execution watch", "window", id, "err", err)
		}
	}
}

// SweepHandlerChecks samples due event handler checks.
func SweepHandlerChecks(ctx context.Context, store state.Store, log *slog.Logger) {
	checks, ok := store.(state.ReleaseEventHandlerCheckStore)
	if !ok {
		return
	}
	ids, err := checks.DueReleaseEventHandlerChecks(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list release event handler checks", "err", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := checks.SampleReleaseEventHandlerCheck(bounded, id)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("sample release event handler check", "deployment", id, "err", err)
		}
	}
}

// RollbackFunc starts a checked rollback and returns its operation ID.
type RollbackFunc func(ctx context.Context, acct state.Account, app state.App, req api.RollbackRequest) (string, *api.Problem)

// SweepWatchRollbacks requests the rollbacks that exceeded watches asked for
// and records why a rollback could not start.
func SweepWatchRollbacks(ctx context.Context, store state.Store, log *slog.Logger, rollback RollbackFunc) {
	rollbacks, ok := store.(state.ReleaseEventWatchRollbackStore)
	if !ok {
		return
	}
	rows, err := rollbacks.DueReleaseEventWatchRollbacks(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		log.Warn("list event watch rollbacks", "err", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
		code, err := requestWatchRollback(bounded, store, log, rollback, row)
		cancel()
		if err != nil {
			log.Warn("request event watch rollback", "window", row.WindowID, "err", err)
		}
		if code != "" {
			if err := rollbacks.BlockReleaseEventWatchRollback(ctx, row, code); err != nil {
				log.Warn("record blocked event watch rollback", "window", row.WindowID, "code", code, "err", err)
			}
		}
	}
}

func requestWatchRollback(ctx context.Context, store state.Store, log *slog.Logger, rollback RollbackFunc, row state.ReleaseEventWatchRollbackCandidate) (string, error) {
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
	current, err := store.DeploymentByID(ctx, row.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	if err != nil {
		return "", err
	}
	if current.AppID != row.AppID || current.Status != state.DeployLive || !state.IsProductionScope(current.Scope) {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	app, err := store.AppByID(ctx, row.AppID)
	if err != nil {
		return "", err
	}
	if app.AccountID != row.AccountID {
		return state.CodeReleaseEventLossTargetChanged, nil
	}
	if graph, ok := store.(state.ProjectReleaseSetStore); ok && app.ProjectID != "" {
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
	acct, err := store.AccountByID(ctx, row.AccountID)
	if err != nil {
		return "", err
	}
	resource, err := state.AppResourceAccount(ctx, store, app)
	if err != nil {
		return "", err
	}
	if !resource.MayDeploy() {
		return "account_deploy_blocked", nil
	}
	opID, problem := rollback(state.WithReleaseEventWatchRollback(ctx, row.WindowID, row.Trigger), acct, app, api.RollbackRequest{
		TargetDeploymentID: &row.PredecessorID, ExpectedCurrentDeploymentID: &row.DeploymentID,
		Reason: reason,
	})
	if problem != nil {
		if problem.Status < http.StatusInternalServerError {
			return problem.Code, nil
		}
		return "", problem
	}
	log.Info("event watch rollback requested", "deployment", row.DeploymentID, "target", row.PredecessorID, "operation", opID)
	return "", nil
}
