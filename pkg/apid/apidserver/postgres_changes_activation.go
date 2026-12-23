package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// A deployment can stage shared queue bindings alongside its capture. The
// public configuration request stays unchanged, including older saved intents.
type deploymentPostgresChanges struct {
	*api.PutPostgresChangesRequest
	QueueBindings *[]state.QueueBinding `json:"queue_bindings,omitempty"`
	OwnerEnv      string                `json:"owner_env,omitempty"`
}

type deferPostgresQueueBindingsKey struct{}

func (s *server) postgresChangesEnabled(acct state.Account, app state.App, scope string) bool {
	return state.IsProductionScope(scope) &&
		s.platformFlagFor(platformflags.PostgresChanges, appFlagSubject(acct, app)) &&
		api.MustLimitsFor(acct.Plan).MaxQueueDepth > 0
}

func (s *server) deferPostgresQueueBindings(ctx context.Context, acct state.Account, app state.App, manifest *gregalemanifest.Manifest, scope string) (bool, *api.Problem) {
	if manifest == nil || manifest.QueueBindings == nil || !s.postgresChangesEnabled(acct, app, scope) {
		return false, nil
	}
	if _, ok := s.store.(state.CommitChangesDeploymentStore); !ok {
		return false, nil
	}
	if manifest.PostgresChanges != nil {
		return true, nil
	}
	store, ok := s.store.(state.CommitChangesStore)
	if !ok {
		return false, nil
	}
	_, _, err := store.CommitChangesSourceForApp(ctx, acct.ID, app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return false, api.ErrCapacity("read active Postgres Changes before staging queue bindings")
	}
	return err == nil, nil
}

func (s *server) prepareSourcePostgresChanges(ctx context.Context, acct state.Account, app state.App, manifest *gregalemanifest.Manifest, scope string) (sourceRefManifestStaged, *api.Problem) {
	var staged sourceRefManifestStaged
	if !s.postgresChangesEnabled(acct, app, scope) {
		return staged, nil
	}
	_, staged.reconcilePostgresChanges = s.store.(state.CommitChangesDeploymentStore)
	if manifest == nil || !staged.reconcilePostgresChanges {
		return staged, nil
	}
	// Resolve database references in the same app ownership scope at staging
	// and activation, including apps in shared organizations.
	ctx = managedpostgres.WithOwnership(ctx, app.OrgID, acct.ID)
	desired, problem := s.stageSourcePostgresChanges(ctx, acct, manifest.PostgresChanges)
	if problem != nil {
		return staged, problem
	}
	deferBindings, problem := s.deferPostgresQueueBindings(ctx, acct, app, manifest, scope)
	if problem != nil {
		return staged, problem
	}
	if desired == nil && !deferBindings {
		return staged, nil
	}
	staged.postgresChanges = &deploymentPostgresChanges{PutPostgresChangesRequest: desired}
	if deferBindings {
		if !s.capabilityEnabledFor("queue-bindings", acct, app) {
			return staged, api.ErrValidation("queue_bindings are not available to this account")
		}
		fresh, err := s.store.AppByID(ctx, app.ID)
		if err != nil {
			return staged, api.ErrCapacity("could not read the app before staging queue bindings")
		}
		bindings := make([]state.QueueBinding, 0, len(manifest.QueueBindings))
		for _, binding := range manifest.QueueBindings {
			want, problem := sourceRefQueueBindingSpec(acct, fresh, binding)
			if problem != nil {
				return staged, problem
			}
			if binding.RetryPolicy == nil {
				want.RetryPolicyJSON = nil
			}
			bindings = append(bindings, want)
		}
		staged.postgresChanges.QueueBindings = &bindings
	}
	return staged, nil
}

// prepareBridgeBuild is a pushed source's prepareSourceBuild.
func (s *server) prepareBridgeBuild(ctx context.Context, acct state.Account, app state.App, manifest *gregalemanifest.Manifest, scope string) (func(context.Context, state.Deployment) error, *api.Problem) {
	staged, problem := s.prepareSourcePostgresChanges(ctx, acct, app, manifest, scope)
	if problem == nil {
		staged.agentCard, problem = productionAgentCard(manifest, scope)
	}
	return s.prepareSourceBuild(acct, app, staged), problem
}

func (s *server) stagePostgresChangesForBuild(acct state.Account, app state.App, staged sourceRefManifestStaged) func(context.Context, state.Deployment) error {
	if !staged.reconcilePostgresChanges {
		return nil
	}
	return func(ctx context.Context, deployment state.Deployment) error {
		_, err := s.stagePostgresChangesIntent(ctx, acct.ID, app.ID, deployment.ID, staged.postgresChanges, false)
		return err
	}
}

func (s *server) stagePostgresChangesIntent(ctx context.Context, account, app, deployment string, desired any, servingOnly bool) (bool, error) {
	intents, ok := s.store.(state.CommitChangesDeploymentStore)
	if !ok {
		return false, api.ErrCapacity("postgres changes deployment store unavailable")
	}
	body, err := json.Marshal(desired)
	if err != nil {
		return false, err
	}
	return intents.StageCommitChangesDeployment(ctx, account, app, deployment, body, servingOnly)
}

func (s *server) applyDeploymentPostgresChanges(ctx context.Context, store state.CommitChangesStore, acct state.Account, app state.App, deployment string, desired *api.PutPostgresChangesRequest) *api.Problem {
	ctx = managedpostgres.WithOwnership(ctx, app.OrgID, acct.ID)
	if deployment != "" {
		if desired != nil && desired.Database != "" {
			resolvedCtx, db, problem := s.postgresChangesDatabase(ctx, acct, desired.Database)
			if problem != nil {
				return problem
			}
			ctx = resolvedCtx
			normalized := *desired
			normalized.Database = db.ID
			desired = &normalized
		}
		done, err := s.stagePostgresChangesIntent(ctx, acct.ID, app.ID, deployment, desired, true)
		switch {
		case errors.Is(err, state.ErrCommitChangesDeploymentStale):
			return postgresChangesStaleDeploymentProblem()
		case err != nil:
			return api.ErrCapacity("stage postgres changes")
		case done:
			return nil
		}
	}
	return s.reconcilePostgresChangesIntent(ctx, store, acct, app, deployment, desired)
}

func (s *server) reconcilePostgresChangesIntent(ctx context.Context, store state.CommitChangesStore, acct state.Account, app state.App, deployment string, desired *api.PutPostgresChangesRequest) *api.Problem {
	var problem *api.Problem
	if desired == nil {
		problem = s.removePostgresChanges(ctx, store, acct, app, deployment)
	} else {
		problem = s.applyPostgresChanges(ctx, store, acct, app, *desired, deployment)
	}
	if problem == nil && deployment != "" && desired == nil {
		err := s.store.(state.CommitChangesDeploymentStore).ReconcileCommitChangesDeployment(ctx, deployment)
		if errors.Is(err, state.ErrCommitChangesDeploymentStale) {
			return postgresChangesStaleDeploymentProblem()
		}
		if err != nil {
			return api.ErrCapacity("record postgres changes activation")
		}
	}
	return problem
}

func (s *server) runPostgresChangesActivationWorker(ctx context.Context) {
	intents, ok := s.store.(state.CommitChangesDeploymentStore)
	if !ok {
		return
	}
	store, ok := s.store.(state.CommitChangesStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		claims, err := intents.ClaimCommitChangesDeployments(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("could not claim deployment Postgres Changes")
		}
		for _, intent := range claims {
			attempt, cancel := context.WithTimeout(ctx, 12*time.Second)
			s.activatePostgresChanges(attempt, store, intent)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) activatePostgresChanges(ctx context.Context, store state.CommitChangesStore, intent state.CommitChangesDeploymentIntent) {
	app, err := s.store.AppByID(ctx, intent.AppID)
	if err != nil || app.AccountID != intent.AccountID {
		return
	}
	acct, err := s.store.AccountByID(ctx, intent.AccountID)
	if err != nil || acct.Status != state.AccountActive || api.MustLimitsFor(acct.Plan).MaxQueueDepth == 0 ||
		!s.platformFlagFor(platformflags.PostgresChanges, appFlagSubject(acct, app)) {
		return
	}
	var staged deploymentPostgresChanges
	if err := json.Unmarshal(intent.Request, &staged); err != nil {
		s.log.Warn("could not read deployment Postgres Changes", "deployment", intent.DeploymentID)
		return
	}
	ctx = managedpostgres.WithOwnership(ctx, app.OrgID, acct.ID)
	if problem := s.reconcilePostgresChangesIntent(ctx, store, acct, app, intent.DeploymentID, staged.PutPostgresChangesRequest); problem != nil {
		s.log.Warn("deployment Postgres Changes activation pending", "deployment", intent.DeploymentID, "code", problem.Code)
	}
}
