package apidserver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

func (p firstGitPreviewPlan) buildOperationID(kind state.DeploymentKind) string {
	if kind == state.DeploymentKindPreview {
		return "first-git-preview-" + p.AttemptID
	}
	return "first-git-production-" + p.AttemptID
}

// Only apply can finish an interrupted build handoff. The receipt and archived
// commit already pin the accepted source, even if the GitHub head moved.
func (s *server) resumeFirstGitBuild(r *http.Request, acct state.Account, p firstGitPreviewPlan, app state.App, dep state.Deployment, kind state.DeploymentKind) *api.Problem {
	if dep.Status != state.DeployPending || dep.BuildID != "" {
		return nil
	}
	operation := p.buildOperationID(kind)
	deploymentID, buildID := apidsource.OperationIDs(operation, app.ID)
	if dep.ID != deploymentID || dep.Kind != kind || dep.SourceRoot != app.RootDir || dep.SourceBytes <= 0 || dep.SourceSHA256 == "" {
		return api.ErrSourceRefStale("the retained deployment does not match the accepted first Git source")
	}
	ctx, cancel := reqbudget.Detached(r.Context(), uploadCommitProcessTimeout(dep.SourceBytes))
	defer cancel()
	if kind == state.DeploymentKindPreview && p.PR > 0 {
		ctx = state.ContextWithReviewedPRPreviewBuild(ctx, app)
	}
	if problem := s.enforceSecurityPostureGate(ctx, app); problem != nil {
		return problem
	}
	if problem := s.checkFirstGitPreviewRuntimeSecrets(ctx, p, app); problem != nil {
		return problem
	}
	archive, err := apidsource.OpenOperationSource(ctx, buildID, dep.SourcePath)
	if err != nil {
		return api.ErrCapacity("could not reopen the accepted source archive")
	}
	defer func() { _ = archive.Close() }()
	digest := sha256.New()
	path, size, problem := validateAndSpool(io.TeeReader(io.LimitReader(archive, dep.SourceBytes+1), digest), api.MustLimitsFor(acct.Plan))
	if problem != nil {
		return problem
	}
	defer func() { _ = os.Remove(path) }()
	if size != dep.SourceBytes || hex.EncodeToString(digest.Sum(nil)) != dep.SourceSHA256 {
		return api.ErrSourceRefStale("the retained source archive does not match the accepted deployment")
	}
	manifest, problem := loadReviewedSourceManifest(path, app, acct.Plan, true, s.manifestAgents(acct, app.OrgID))
	if problem != nil {
		return problem
	}
	operations := sourceOperationSpecs(manifest)
	if access := s.sourceBuildAccess(acct, app, manifest, dep); access != nil {
		ctx = access(ctx)
	}
	_, err = apidsource.ResumeOperationBuild(ctx, s.store, s.notif, apidsource.EnqueueParams{
		OperationID: operation, AppID: app.ID, LogSpool: spoolRoot(), Log: s.log,
		Activity:                  s.newDeploymentActivity(ctx, r, acct, app, map[string]any{"source": "source_ref", "scope": dep.Scope}),
		OperationDefinitions:      operations,
		OperationAdmissionEnabled: s.operation.OperationDefinitionsAdmission(app.AccountID, app.ID, dep.Scope, operations),
	}, dep)
	if errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		return api.ErrSourceRefStale("the first preview lease changed before its build was queued; review the pull request again")
	}
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		// Another request may already have finished the handoff, or a
		// terminal transition may have won while the archive was read.
		if current, readErr := s.store.DeploymentByID(ctx, dep.ID); readErr == nil &&
			(current.Status != state.DeployPending || current.BuildID != "") {
			return nil
		}
	}
	if err != nil {
		return api.ErrCapacity("could not queue the accepted build; apply the same operation again")
	}
	return nil
}
