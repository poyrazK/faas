package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

type sourceManifestSkipCronsKey struct{}
type sourceManifestSkipEventsKey struct{}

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
	dark := rollout.TrafficPercentExplicit && rollout.TrafficPercent == 0 && rollout.CanaryTotalSteps == 0
	if m != nil && m.EventHandlerCheck != nil && state.IsProductionScope(rollout.Scope) {
		if !applyTriggers || !dark || m.EventTriggers == nil || len(m.Functions) != 0 || !app.AcceptsRequestInvocations() || rollout.EnvironmentWorkloadRuntime != "" {
			return sourceRefManifestStaged{}, invalidEventSubscriptionManifest(errors.New("event_handler_check requires a staged 0% production candidate with event triggers enabled"))
		}
		if !s.rehearsalNetworkEnabled {
			return sourceRefManifestStaged{}, api.ErrRehearsalNotEnabled("Release event handler check containment")
		}
		if _, ok := s.store.(state.ReleaseEventHandlerCheckStore); !ok {
			return sourceRefManifestStaged{}, api.ErrCapacity("release event handler checks are unavailable")
		}
	}
	if m != nil && m.EventLossPolicy != nil && m.EventLossPolicy.Mode == api.EventLossModeCumulative &&
		state.IsProductionScope(rollout.Scope) && rollout.CanaryTotalSteps < 2 {
		return sourceRefManifestStaged{}, invalidEventSubscriptionManifest(errors.New("cumulative event loss requires a production canary with a serving predecessor"))
	}
	if m != nil && m.EventLossPolicy != nil && state.IsProductionScope(rollout.Scope) &&
		(!applyTriggers || (rollout.CanaryTotalSteps < 2 && !dark)) {
		return sourceRefManifestStaged{}, invalidEventSubscriptionManifest(errors.New("event_loss_policy requires a production canary or a 0% production candidate, with event triggers enabled"))
	}
	if m != nil && m.EventLossWatch != nil && state.IsProductionScope(rollout.Scope) && !applyTriggers {
		return sourceRefManifestStaged{}, invalidEventSubscriptionManifest(errors.New("event_loss_watch requires production event triggers enabled"))
	}
	if m != nil && m.EventExecutionWatch != nil && state.IsProductionScope(rollout.Scope) && !applyTriggers {
		return sourceRefManifestStaged{}, invalidEventSubscriptionManifest(errors.New("event_execution_watch requires production event triggers enabled"))
	}
	var intent *api.DeploymentCronStagingRequest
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
	production := state.IsProductionScope(rollout.Scope)
	if production {
		ctx = context.WithValue(ctx, sourceManifestReconcileEventsKey{}, true)
	} else if app.ProjectID == "" {
		ctx = context.WithValue(ctx, sourceManifestSkipEventsKey{}, true)
	}
	staged, problem := s.applySourceRefManifest(ctx, acct, app, m, rollout.Scope, applyTriggers && (!dark || !production))
	if hold, held := heldSourceDeployFrom(ctx); held && problem == nil {
		// A held deploy's settings would apply before its approval: refuse
		// them and undo what staging wrote.
		if changed := heldStagedSettings(staged); len(changed) > 0 {
			if err := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), staged); err != nil && s.log != nil {
				s.log.ErrorContext(ctx, "roll back held deploy's manifest settings", "app_id", app.ID, "err", err)
			}
			return sourceRefManifestStaged{}, api.ErrHeldDeployChangesSettings(app.Slug, hold.environment.Slug, changed)
		}
	}
	if problem == nil && dark && applyTriggers && m != nil && sourceManifestReconcilesEvents(ctx) {
		// A production graph can add and remove subscriptions in one cutover.
		problem = s.stageReleaseEventSubscriptions(ctx, acct, app, m, &staged, app.ProjectID != "")
	}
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
