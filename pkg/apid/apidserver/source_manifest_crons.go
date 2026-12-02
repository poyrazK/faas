package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

type sourceManifestSkipCronsKey struct{}

func (s *server) stageSourceDeploymentManifest(r *http.Request, acct state.Account, app state.App, m *gregalemanifest.Manifest, rollout state.Deployment, applyTriggers bool) (sourceRefManifestStaged, *api.Problem) {
	// Priced before any manifest row is written (ADR-20261111114059).
	commitBudget, budgetProblem := s.chargeSourceManifest(r, acct, app)(m)
	if budgetProblem != nil {
		return sourceRefManifestStaged{}, budgetProblem
	}
	ctx := r.Context()
	deferQueueBindings, problem := s.deferPostgresQueueBindings(ctx, acct, app, m, rollout.Scope)
	if problem != nil {
		return sourceRefManifestStaged{}, problem
	}
	if deferQueueBindings {
		ctx = context.WithValue(ctx, deferPostgresQueueBindingsKey{}, true)
	}
	var intent *api.DeploymentCronStagingRequest
	dark := rollout.TrafficPercentExplicit && rollout.TrafficPercent == 0 && rollout.CanaryTotalSteps == 0
	if dark || rollout.Scope != state.DefaultEnvScope {
		ctx = context.WithValue(ctx, sourceManifestSkipCronsKey{}, true)
	} else if applyTriggers && m != nil {
		store, ok := s.store.(state.DeploymentCronStagingStore)
		if !ok {
			return sourceRefManifestStaged{}, api.ErrCapacity("deployment cron staging is unavailable")
		}
		var err error
		ctx, intent, err = deploystaging.PrepareSourceCrons(ctx, store, acct, app, m)
		if err != nil {
			return sourceRefManifestStaged{}, sourceRefManifestStoreProblem(err, acct.Plan, true)
		}
	}
	// Never fall back to early cron writes if another deploy supersedes the
	// prepared intent between preparation and manifest ingestion.
	ctx = context.WithValue(ctx, sourceManifestSkipCronsKey{}, true)
	// A production deploy's manifest is the app's whole set of event
	// subscriptions (ADR-20261031130000); a stage deploy only adds. The named
	// "production" scope is production too, as for staged crons: its deploys
	// only added before, so a trigger dropped from gregale.yaml never stopped.
	if applyTriggers && m != nil && state.IsProductionScope(rollout.Scope) {
		ctx = context.WithValue(ctx, sourceManifestReconcileEventsKey{}, true)
	}
	staged, problem := s.applySourceRefManifest(ctx, acct, app, m, rollout.Scope, applyTriggers)
	staged.cronIntent = intent
	// Capture feeds the app-wide queue and is only a production concern.
	if problem == nil && !dark && applyTriggers {
		var capture sourceRefManifestStaged
		capture, problem = s.prepareSourcePostgresChanges(ctx, acct, app, m, rollout.Scope)
		staged.reconcilePostgresChanges, staged.postgresChanges = capture.reconcilePostgresChanges, capture.postgresChanges
	}
	// A single app's access key (ADR-20261124090000 amendment 1) is
	// app-wide, so only a production deploy that takes traffic applies it.
	// A source without gregale.yaml declares nothing, which re-locks an app
	// that used to declare access.
	if problem == nil && !dark && state.IsProductionScope(rollout.Scope) {
		access := ""
		if m != nil {
			access = m.Access
		}
		restore, accessProblem := s.applyManifestAccess(ctx, acct, app.ID, access)
		if accessProblem != nil {
			if err := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), staged); err != nil && s.log != nil {
				s.log.ErrorContext(ctx, "roll back manifest after access failure", "app_id", app.ID, "err", err)
			}
			return sourceRefManifestStaged{}, accessProblem
		}
		staged.accessRestore = restore
	}
	if problem == nil {
		commitBudget()
	}
	return staged, problem
}

func (s *server) cancelSourceManifestCrons(ctx context.Context, staged sourceRefManifestStaged) error {
	if staged.cronIntent == nil {
		return nil
	}
	r := *staged.cronIntent
	r.Operation = "cancel"
	_, err := s.store.(state.DeploymentCronStagingStore).ApplyDeploymentCronStaging(ctx, staged.appID, state.DeploymentCronStagingParams{AccountID: staged.accountID, Request: r})
	return err
}

// sourceManifestReconcileEventsKey marks a deploy whose manifest replaces the
// app's event subscriptions (ADR-20261031130000).
type sourceManifestReconcileEventsKey struct{}

func sourceManifestReconcilesEvents(ctx context.Context) bool {
	reconcile, _ := ctx.Value(sourceManifestReconcileEventsKey{}).(bool)
	return reconcile
}
