package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) inspectPreviewURL(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var input api.PreviewURLInspection
	if !httpkit.DecodeJSONLimit(w, r, &input, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	host, path, err := input.Target()
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	ctx := r.Context()
	member, root, parent, deploymentID, revision, problem := s.resolvePreviewURLInspection(ctx, input, host)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	actor := actorAccount(r, acct)
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, previewInspectionRoute)
	if problem != nil {
		writePreviewURLProblem(w, problem)
		return
	}
	if problem := previewInspectionScope(r, parent); problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	selection := api.PreviewInspection{
		PRNumber: member.PreviewPrNumber, DeploymentID: deploymentID, Method: input.Method, Trace: input.Trace, Path: path,
		AllowedWorkloadAppIDs: input.AllowedWorkloadAppIDs,
	}
	if member.ID != root.ID {
		selection.Workload = member.WorkloadName
		if selection.Workload == "" {
			selection.Workload = member.Slug
		}
	}
	if revision != 0 {
		deployment, err := s.store.DeploymentByRevision(ctx, member.ID, revision)
		if err != nil {
			api.WriteProblem(w, previewInspectionLookupProblem(err))
			return
		}
		selection.DeploymentID = deployment.ID
	}
	target, problem := s.selectPreviewInspection(ctx, parent, selection, input.DashboardPreviewHead())
	if problem != nil {
		if input.Path != "" && problem.Code == "preview_request_unavailable" {
			problem = api.NewProblem(http.StatusConflict, problem.Code, "Linked preview deployment unavailable",
				"the linked deployment is not serving requests in an open GitHub pull request preview")
		}
		api.WriteProblem(w, problem)
		return
	}
	if target.root.ID != root.ID || target.preview.ID != member.ID {
		api.WriteProblem(w, previewInspectionUnavailable())
		return
	}
	result, problem := s.inspectPreviewTarget(r, owner, parent, selection, target)
	if problem != nil {
		writePreviewURLProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, api.PreviewURLInspectionResult{
		PreviewInspectionResult: result,
		Recheck: api.PreviewInspectionReplay{
			App: parent.Slug, PRNumber: result.PRNumber, DeploymentID: result.DeploymentID,
			Method: result.Method, Path: result.Path, Workload: result.Workload,
		},
	})
}

func (s *server) resolvePreviewURLInspection(ctx context.Context, input api.PreviewURLInspection, host string) (
	member, root, parent state.App, deploymentID string, revision int, problem *api.Problem,
) {
	if input.Path != "" {
		if !isDashboardLinkHost(host, s.platformHost()) {
			return member, root, parent, "", 0, api.ErrValidation("use an exact deployment link from this Gregale dashboard")
		}
		slug, id, err := input.DashboardDeployment()
		if err != nil {
			return member, root, parent, "", 0, api.ErrValidation(err.Error())
		}
		deployment, err := s.deploymentByDashboardID(ctx, id)
		if err != nil || deployment.Kind != state.DeploymentKindPreview || deployment.Scope != api.DefaultEnvScope ||
			deployment.PRNumber <= 0 || deployment.DeletedAt != nil {
			return member, root, parent, "", 0, previewURLRegistryProblem(err)
		}
		member, err = s.store.AppByID(ctx, deployment.AppID)
		if err != nil || member.PreviewPrNumber != deployment.PRNumber || (slug != "" && member.Slug != slug) {
			return member, root, parent, "", 0, previewURLRegistryProblem(err)
		}
		root, parent, problem = s.resolvePreviewMember(ctx, member)
		return member, root, parent, deployment.ID, 0, problem
	}
	member, root, parent, revision, problem = s.resolvePreviewHost(ctx, host)
	return member, root, parent, "", revision, problem
}

// Dashboard links use canonical UUIDs, while some stores retain compact IDs.
func (s *server) deploymentByDashboardID(ctx context.Context, id string) (state.Deployment, error) {
	deployment, err := s.store.DeploymentByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) && len(id) == 36 && api.ValidDeploymentResponseCheckID(id) {
		return s.store.DeploymentByID(ctx, strings.ReplaceAll(id, "-", ""))
	}
	return deployment, err
}

// resolvePreviewHost treats the supplied host as a registry selector. The
// caller authorizes the resulting apps for its own operation.
func (s *server) resolvePreviewHost(ctx context.Context, host string) (member, root, parent state.App, revision int, problem *api.Problem) {
	revision, slug, ok := hostidentity.DeploymentScopeFromHost(hostidentity.DeploySuffix(), host)
	if !ok {
		slug, ok = hostidentity.AppSlugFromHost(hostidentity.AppsSuffix(s.domain), host)
	}
	if !ok || !api.ValidPreviewAppSlug(slug) {
		return member, root, parent, 0, api.ErrValidation("use a Gregale-managed PR preview or its deployment URL")
	}
	member, err := s.store.AppBySlug(ctx, slug)
	if err != nil {
		return member, root, parent, 0, previewURLRegistryProblem(err)
	}
	root, parent, problem = s.resolvePreviewMember(ctx, member)
	return member, root, parent, revision, problem
}

func (s *server) resolvePreviewMember(ctx context.Context, member state.App) (root, parent state.App, problem *api.Problem) {
	if member.PreviewOfSlug == "" || member.PreviewPrNumber <= 0 {
		return root, parent, previewURLRegistryProblem(nil)
	}
	reader, ok := s.store.(state.PRPreviewMemberReader)
	if !ok {
		return root, parent, api.ErrCapacity("preview environment status is unavailable")
	}
	rootID, err := reader.PRPreviewRootForMember(ctx, member.AccountID, member.ID, member.PreviewPrNumber)
	if err != nil {
		return root, parent, previewURLRegistryProblem(err)
	}
	root, err = s.store.AppByID(ctx, rootID)
	if err != nil || root.PreviewOfSlug == "" {
		return root, parent, previewURLRegistryProblem(err)
	}
	parent, err = s.store.AppBySlug(ctx, root.PreviewOfSlug)
	if err != nil {
		return root, parent, previewURLRegistryProblem(err)
	}
	return root, parent, nil
}

func previewURLRegistryProblem(err error) *api.Problem {
	if err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrConflict) {
		return api.ErrCapacity("could not resolve the preview URL")
	}
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
}

func writePreviewURLProblem(w http.ResponseWriter, problem *api.Problem) {
	if problem.Status == http.StatusNotFound {
		problem = previewURLRegistryProblem(nil)
	}
	api.WriteProblem(w, problem)
}
