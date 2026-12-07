package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/state"
)

// releaseEvents builds the release event endpoints (pkg/apid/releaseevents)
// from the server's dependencies.
func (s *server) releaseEvents() releaseevents.Handler {
	return releaseevents.Handler{
		Store: s.store, Log: s.log, Audit: s.audit, AccessAudit: loadOrgAuditFrom(s.audit),
		LoadDeployment: s.loadCanaryDeployment, AuthorizeApp: s.authorizeNamedApp, ReplayProblem: plainReplayProblem,
		Sandboxes: &releaseevents.HandlerCheckDeps{
			NetworkEnabled: s.rehearsalNetworkEnabled, BuildApp: s.buildApp, SandboxSlug: devSessionSlug,
		},
	}
}

// releaseEventsRoute adapts a releaseevents.Handler method to the route table.
// The Handler is built per request so it sees the server's current wiring.
func (s *server) releaseEventsRoute(fn func(releaseevents.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		fn(s.releaseEvents(), w, r, acct)
	}
}

func (s *server) releaseEventRecoveryStatus(ctx context.Context, app state.App, deploymentID string) *api.ReleaseEventRecoveryStatus {
	return releaseevents.RecoveryStatus(ctx, s.store, s.log, app, deploymentID)
}

func (s *server) releaseEventLossWatch(ctx context.Context, deploymentID string) *api.ReleaseEventLossWatch {
	return releaseevents.LossWatch(ctx, s.store, s.log, deploymentID)
}

func (s *server) releaseEventExecutionWatch(ctx context.Context, deploymentID string) *api.ReleaseEventExecutionWatch {
	return releaseevents.ExecutionWatch(ctx, s.store, s.log, deploymentID)
}

func (s *server) releaseEventHandlerCheck(ctx context.Context, deploymentID string) *api.ReleaseEventHandlerCheck {
	return releaseevents.HandlerCheckReport(ctx, s.store, s.log, deploymentID)
}

func (s *server) runReleaseEventLossWatchWorker(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventLossWatchStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for {
		for _, sweep := range []func(context.Context){
			func(ctx context.Context) { s.sweepReleaseEventLossWatches(ctx, store) },
			func(ctx context.Context) { releaseevents.SweepExecutionWatches(ctx, s.store, s.log) },
			s.sweepReleaseEventWatchRollbacks,
			func(ctx context.Context) { releaseevents.SweepHandlerChecks(ctx, s.store, s.log) },
		} {
			bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
			sweep(bounded)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sweepReleaseEventLossWatches(ctx context.Context, store state.ReleaseEventLossWatchStore) {
	releaseevents.SweepLossWatches(ctx, store, s.log)
}

func (s *server) sweepReleaseEventWatchRollbacks(ctx context.Context) {
	releaseevents.SweepWatchRollbacks(ctx, s.store, s.log, func(ctx context.Context, acct state.Account, app state.App, req api.RollbackRequest) (string, *api.Problem) {
		op, _, problem := s.prepareCheckedRollback(ctx, acct, app, req)
		return op.ID, problem
	})
}
