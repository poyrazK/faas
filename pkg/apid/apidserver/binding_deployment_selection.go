// adr: 428, 582 — only platform binding probes and smoke commands may select a live deployment explicitly.
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Only the database-switch worker sets this after checking the store's
// prepared-rollback marker. Public probe/task selectors still require live.
type preparedBindingRollbackKey struct{}

func preparedBindingRollback(ctx context.Context, d state.Deployment) bool {
	id, _ := ctx.Value(preparedBindingRollbackKey{}).(string)
	return id != "" && id == d.ID && d.Status == state.DeploySnapshotting && d.TrafficPercent == 0
}

func (s *server) selectBindingVerificationDeployment(ctx context.Context, app state.App, id string) (state.Deployment, *api.Problem) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return state.Deployment{}, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid deployment selector", "binding verification deployment must be a deployment UUID")
	}
	deployment, err := s.store.DeploymentByID(ctx, parsed.String())
	// MemStore retains historical 32-hex IDs; PostgreSQL returns dashed IDs.
	if errors.Is(err, state.ErrNotFound) {
		deployment, err = s.store.DeploymentByID(ctx, strings.ReplaceAll(parsed.String(), "-", ""))
	}
	if errors.Is(err, state.ErrNotFound) || err == nil && deployment.AppID != app.ID {
		return state.Deployment{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Deployment not found", "No such deployment for this app.")
	}
	if err != nil {
		return state.Deployment{}, api.ErrInternal("could not read binding verification deployment")
	}
	if problem := functionAppTaskUnavailable(app, deployment); problem != nil {
		return state.Deployment{}, problem
	}
	if deployment.Status != state.DeployLive && !preparedBindingRollback(ctx, deployment) || deployment.RootfsKey == "" || deployment.ImageDigest == "" {
		return state.Deployment{}, appTaskDeploymentUnavailableProblem()
	}
	return deployment, nil
}

func (s *server) selectAppTaskDeployment(ctx context.Context, app state.App, resolved api.ResolvedCreateAppTaskRequest) (state.Deployment, *api.Problem) {
	if resolved.SmokeDeploymentID != "" {
		return s.selectBindingVerificationDeployment(ctx, app, resolved.SmokeDeploymentID)
	}
	if resolved.VerificationDeploymentID != "" {
		return s.selectBindingVerificationDeployment(ctx, app, resolved.VerificationDeploymentID)
	}
	if env := resolved.Environment; env != "" && env != "production" && env != state.DefaultEnvScope {
		// Prod hunt r89: `app exec --env staging` runs where that
		// environment serves.
		deployment, err := state.ResolveEnvironmentDeployment(ctx, s.store, app.ID, env)
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
			return state.Deployment{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "App task deployment unavailable", fmt.Sprintf("app %s has no live deployment in environment %q", app.Slug, env))
		}
		if err != nil {
			return state.Deployment{}, api.ErrInternal("could not select the app task deployment")
		}
		return deployment, nil
	}
	// Prod hunt r89: the newest live deployment of a project app could be
	// its staging stage, so `app exec` ran there instead of in production.
	// A task runs where production traffic is served. Only an app outside a
	// project, which has no environments, falls back to its newest live
	// deployment; a project app without a serving production lane is
	// refused rather than run in another environment.
	deployment, err := state.ResolveProductionDeployment(ctx, s.store, app.ID)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		if app.ProjectID != "" {
			return state.Deployment{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "App task deployment unavailable",
				fmt.Sprintf("app %s has no live deployment serving production; pass --env to run in another environment", app.Slug))
		}
		deployment, err = s.store.LiveDeployment(ctx, app.ID)
	}
	if errors.Is(err, state.ErrNotFound) {
		return state.Deployment{}, appTaskDeploymentUnavailableProblem()
	}
	if err != nil {
		return state.Deployment{}, api.ErrInternal("could not select the app task deployment")
	}
	return deployment, nil
}
