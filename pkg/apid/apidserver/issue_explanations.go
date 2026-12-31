// adr: 20261223090000
package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) registerIssueExplanationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/explanations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createIssueExplanation)))))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/explanations", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueExplanations)))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/explanations/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueExplanation)))
}

func (s *server) createIssueExplanation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, detail, ok := s.issueToExplain(w, r, acct)
	if !ok {
		return
	}
	h, ok := s.agentHandlers(w)
	if !ok {
		return
	}
	body, ok := agents.DecodeExplanationRequest(w, r)
	if !ok {
		return
	}
	issue, err := s.issueExplanationInput(r.Context(), acct, app, detail)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	h.ExplainIssue(w, r, acct, body, issue)
}

func (s *server) listIssueExplanations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, detail, ok := s.issueToExplain(w, r, acct)
	if !ok {
		return
	}
	if h, ok := s.agentHandlers(w); ok {
		h.ListIssueExplanations(w, r, acct, app.ID, issueGroupIDs(detail))
	}
}

func (s *server) getIssueExplanation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, detail, ok := s.issueToExplain(w, r, acct)
	if !ok {
		return
	}
	if h, ok := s.agentHandlers(w); ok {
		h.GetIssueExplanation(w, r, acct, app.ID, issueGroupIDs(detail), r.PathValue("id"))
	}
}

// issueToExplain loads the caller's issue over the plan's whole retention, so
// an issue last seen days ago still has its newest occurrence.
func (s *server) issueToExplain(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, api.IssueDetail, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, api.IssueDetail{}, false
	}
	store, ok := s.issueStore(w, acct)
	if !ok {
		return state.App{}, api.IssueDetail{}, false
	}
	if _, err := uuid.Parse(r.PathValue("issue_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return state.App{}, api.IssueDetail{}, false
	}
	since, until := issueRetentionWindow(acct.Plan)
	detail, err := store.GetIssueDetail(r.Context(), app.ID, r.PathValue("issue_id"), since, until, state.IssueDetailCursors{})
	if err != nil {
		writeIssueError(w, err)
		return state.App{}, api.IssueDetail{}, false
	}
	return app, detail, true
}

func issueRetentionWindow(plan api.Plan) (time.Time, time.Time) {
	until := time.Now().UTC()
	return until.AddDate(0, 0, -plan.IssueLimits().RetentionDays), until
}

// issueGroupIDs are the issue and the issues merged into it, whose earlier
// explanations stay readable from the merged one.
func issueGroupIDs(d api.IssueDetail) []string {
	ids := []string{d.Issue.ID}
	for _, m := range d.GroupMembers {
		if m.ID != d.Issue.ID {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// issueExplanationInput bounds the issue's evidence and finds the source of
// its newest failure. A missing baseline or repository leaves that part out.
func (s *server) issueExplanationInput(ctx context.Context, acct state.Account, app state.App, detail api.IssueDetail) (agents.IssueToExplain, error) {
	store, ok := s.store.(state.IssueStore)
	if !ok {
		return agents.IssueToExplain{}, state.ErrNotFound
	}
	since, until := issueRetentionWindow(acct.Plan)
	first, err := issues.FirstRelease(detail, func(cursor string) (api.IssueDetail, error) {
		next, err := state.DecodeIssueCursor(cursor)
		if err != nil {
			return api.IssueDetail{}, err
		}
		return store.GetIssueDetail(ctx, app.ID, detail.Issue.ID, since, until, state.IssueDetailCursors{Releases: next})
	})
	if err != nil {
		return agents.IssueToExplain{}, err
	}
	out := agents.IssueToExplain{AppID: app.ID, Input: issues.ExplanationInput{Evidence: issues.BuildEvidence(detail, first, issues.ExplanationEvidenceLimits), BrowserReported: issueHasBrowserEvidence(detail)}}
	if first != nil {
		out.Input.PreviousRelease = s.issueReleaseBefore(ctx, app.ID, first.DeploymentID)
	}
	if out.Input.PreviousRelease == nil {
		out.Input.Omitted = append(out.Input.Omitted, "previous_release")
	}
	if len(detail.Events) == 0 {
		return out, nil
	}
	failed, err := s.store.DeploymentByID(ctx, detail.Events[0].DeploymentID)
	if err != nil || failed.AppID != app.ID || failed.CommitSHA == "" {
		return out, nil //nolint:nilerr // The evidence explains the issue without its source.
	}
	if repo := s.issueRepository(ctx, acct, app); repo.name != "" {
		out.Repository, out.InstallationID, out.Commit = repo.name, repo.installationID, failed.CommitSHA
	}
	return out, nil
}

// issueSource is a repository and the branch that goes to production, if it
// is known.
type issueSource struct {
	name           string
	installationID int64
	branch         string
}

// issueRepository is the repository the app deploys from: its project's, or
// the one linked to the app itself. Empty: none the account can read.
func (s *server) issueRepository(ctx context.Context, acct state.Account, app state.App) issueSource {
	if app.ProjectID != "" {
		project, err := s.store.ProjectByID(ctx, app.ProjectID)
		if err == nil && project.AccountID == acct.ID && project.RepoFullName != "" {
			return issueSource{project.RepoFullName, project.InstallID, project.ProductionBranch}
		}
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err != nil {
		return issueSource{}
	}
	return issueSource{binding.RepoFullName, binding.InstallID, binding.ProductionBranch}
}

func (s *server) issueReleaseBefore(ctx context.Context, appID, deploymentID string) *issues.ExplanationRelease {
	current, err := s.store.DeploymentByID(ctx, deploymentID)
	if err != nil || current.AppID != appID {
		return nil
	}
	previous, err := s.previousAppDeployment(ctx, appID, current)
	if err != nil || previous == nil || previous.AppID != appID || previous.ID == current.ID {
		return nil
	}
	both := state.ProductionDeploymentScope(previous.Scope) && state.ProductionDeploymentScope(current.Scope)
	if previous.Scope != current.Scope && !both {
		return nil
	}
	return &issues.ExplanationRelease{DeploymentID: previous.ID, CommitSHA: previous.CommitSHA}
}
