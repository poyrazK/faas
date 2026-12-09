package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/githubpush"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getGitHubPushRelease(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.store.(githubpush.Store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("GitHub push tracking is unavailable"))
		return
	}
	query := r.URL.Query()
	workflow, _ := s.githubd.(githubdgrpc.PushWorkflowService)
	out, problem := githubpush.Read(r.Context(), store, workflow, app, r.PathValue("commit_sha"), query.Get("branch"),
		query.Get("deployment_id"), api.GitHubPushRunSelection{
			RunID: query.Get("run_id"), RunAttempt: query.Get("run_attempt"),
			DeployRunID: query.Get("deploy_run_id"), DeployRunAttempt: query.Get("deploy_run_attempt"),
		})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
