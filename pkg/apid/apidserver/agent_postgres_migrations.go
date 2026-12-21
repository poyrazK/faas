// adr: 20261216175400
package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/apptaskattach"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) bindPostgresMigrations(a *agents.PostgresAccess, r *http.Request, account state.Account) {
	if store, ok := s.store.(interface {
		HostedApprovalDispatchAllowed(context.Context, state.HostedApprovalScope) (bool, error)
	}); ok {
		a.DispatchAllowed = store.HostedApprovalDispatchAllowed
	}
	a.Prepare = func(ctx context.Context, app state.App, b agents.PostgresBinding, script []byte) (string, error) {
		req, p := schemaRequest(b, script)
		if p != nil || !account.EmailVerified() {
			return "", state.ErrNotFound
		}
		dep, p := s.selectAppTaskDeployment(ctx, app, req)
		if p != nil || dep.AppID != app.ID || dep.Status != state.DeployLive || dep.Scope != "" && dep.Scope != api.DefaultEnvScope {
			return "", state.ErrNotFound
		}
		store, ok := s.store.(state.ReleaseReviewStore)
		if !ok {
			return "", state.ErrNotFound
		}
		review, err := store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
		if err != nil || review.AppID != app.ID || review.Protected || review.EnvironmentID != "" ||
			review.LatestDeploymentID != dep.ID || len(review.ServingDeploymentIDs) != 1 || review.ServingDeploymentIDs[0] != dep.ID {
			return "", state.ErrNotFound
		}
		binding, p := s.admitSchemaRun(r.WithContext(ctx), account, app, dep, req.Command)
		if p != nil || binding.DatabaseName != b.Name || binding.Scope != api.DefaultEnvScope || binding.EnvironmentKey != b.EnvKey {
			return "", state.ErrNotFound
		}
		return dep.ID, nil
	}
	a.Run = func(ctx context.Context, app state.App, b agents.PostgresBinding, deployment string, script []byte, current func() bool) (string, string) {
		req, p := schemaRequest(b, script)
		if p != nil || !s.appTaskAPIEnabled {
			return "not_sent", ""
		}
		token, p := apptaskattach.Mint(s.interactiveAppTasksEnabled)
		if p != nil {
			return "not_sent", ""
		}
		task, p := s.admitAppTaskWithAttach(r.WithContext(ctx), account, app, req, token)
		if p != nil {
			return "not_sent", ""
		}
		status := "not_sent"
		if task.DeploymentID == deployment && task.Kind == state.AppTaskKindSchema && task.AppID == app.ID && task.AccountID == account.ID {
			status = apptaskattach.RunReviewedSchema(ctx, s.agentAPI.CallbackBaseURL, app.Slug, task.ID, r.Header.Get("Authorization"), token, script, current)
		}
		if status == "not_sent" {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_, _ = s.store.RequestAppTaskCancellation(cleanup, account.ID, app.ID, task.ID, time.Now().UTC())
		}
		return status, task.ID
	}
}

func schemaRequest(b agents.PostgresBinding, script []byte) (api.ResolvedCreateAppTaskRequest, *api.Problem) {
	return (api.CreateAppTaskRequest{Command: api.AppTaskSQLCommandFor(b.EnvKey, script), Interactive: true, TimeoutSeconds: 30}).Resolve()
}
