package apidserver

import (
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func (s *server) authorizeBrowserFailedRequest(r *http.Request, acct state.Account, root state.App,
	check *api.PreviewBrowserCheck) (previewRequestHostTarget, bool) {
	var unavailable previewRequestHostTarget
	if check == nil || check.Outcome != api.PreviewBrowserCheckFailed || check.FailedRequest == nil {
		return unavailable, false
	}
	if _, key, _, _ := middleware.PrincipalFrom(r); key != nil && key.AppID != "" {
		return unavailable, false
	}
	failure := check.FailedRequest
	host, err := failure.Lookup.Host()
	if err != nil || len(failure.Lookup.AllowedAppIDs) != 0 || failure.HTTPStatus < http.StatusInternalServerError ||
		failure.HTTPStatus > 599 || !api.ValidDeploymentResponseCheckID(failure.DeploymentID) {
		return unavailable, false
	}
	target, problem := s.authorizePreviewRequestHost(r, acct, failure.Lookup, host)
	if problem != nil || target.root.ID != root.ID || target.revision <= 0 || target.production.Slug != failure.WorkloadApp {
		return unavailable, false
	}
	if !slices.ContainsFunc(check.Workloads, func(workload api.PreviewBrowserWorkload) bool {
		return workload.Preview == target.member.Slug && workload.ParentApp == failure.WorkloadApp &&
			workload.DeploymentID == failure.DeploymentID && workload.Workload == failure.Workload
	}) {
		return unavailable, false
	}
	now := time.Now().UTC()
	minted, ok := wire.RequestIDMintedAt(failure.Lookup.RequestID)
	if !ok || minted.Before(now.Add(-target.retention)) || minted.After(now.Add(debugRequestJournalSkew)) {
		return unavailable, false
	}
	return target, true
}

func (s *server) projectBrowserCheck(r *http.Request, acct state.Account, root state.App, check *api.PreviewBrowserCheck) *api.PreviewBrowserCheck {
	if check == nil || check.FailedRequest == nil {
		return check
	}
	projected := *check
	if _, allowed := s.authorizeBrowserFailedRequest(r, acct, root, check); allowed {
		failure := *check.FailedRequest
		failure.DiagnosticsURL = check.FailureDiagnosticsURL(s.platformHost(), root.Slug)
		projected.FailedRequest = &failure
	} else {
		projected.FailedRequest = nil
	}
	return &projected
}

func (s *server) dashboardBrowserFailedRequest(r *http.Request, acct state.Account, root state.App,
	dep state.Deployment, view *dashboard.PreviewResponseView) {
	value := r.URL.Query().Get("diagnose_browser")
	diagnose := value != ""
	if !diagnose {
		value = r.URL.Query().Get("reproduce_browser")
	}
	id, err := uuid.Parse(value)
	store, ok := s.store.(state.PreviewEnvironmentBrowserStore)
	if err != nil || !ok {
		return
	}
	check, err := store.PreviewEnvironmentBrowserCheck(r.Context(), root.ID, id.String())
	if err != nil || check == nil || !slices.ContainsFunc(check.Workloads, func(w api.PreviewBrowserWorkload) bool {
		return w.Preview == root.Slug && w.DeploymentID == dep.ID && w.CommitSHA == dep.CommitSHA
	}) {
		return
	}
	if command := previewrepro.BrowserRepairCommand(root.Slug, *check); command != "" &&
		s.authorizeBrowserFixWorkloads(r, actorAccount(r, acct), root, *check) == nil {
		view.BrowserReproductionCommand = command
	}
	if !diagnose {
		return
	}
	target, allowed := s.authorizeBrowserFailedRequest(r, acct, root, check)
	if !allowed {
		return
	}
	failure := check.FailedRequest
	evidence, problem := s.readPreviewRequestEvidenceByHost(r, failure.Lookup, target)
	if problem != nil || evidence.DeploymentID != failure.DeploymentID ||
		evidence.HTTPStatus != failure.HTTPStatus || evidence.Method != http.MethodGet {
		view.FailureEvidenceUnavailable = true
		return
	}
	view.FailureEvidence = &evidence
}
