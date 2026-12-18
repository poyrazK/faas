// Handlers for the headless source-ref deploy path (issue #739,
// DEPLOY-PROV-4 / ADR-092). The customer-facing entry point is
//
//	POST /v1/apps/{slug}/deployments/source-ref
//
// accepting JSON {repo, ref, format}. Server resolves the durable
// install row, asks the githubd gRPC bridge to mint/cache the
// installation token and fetch the upstream tarball,
// spools it under FAAS_SPOOL_ROOT, validates its tarball shape,
// creates the deployment row (Kind=DeploymentKindGitHub), and
// emits the `deploy.source_ref` audit row.
//
// Auth chain (cmd/apid/server.go):
//
//	authLimited → requireMFA → requireScope(ScopesDeployWriteSurface) → idempotent → handleSourceRefDeploy
//
// Why a separate file: the handler reads SourceRefStreamer + IDOR
// + audit + cap helper wiring in one place, mirrors the canonical
// `createDeployment` shape (cmd/apid/handlers.go:309) but without
// the multipart / image / override / signature gates. Manifest
// extensions are resolved after the archive is available and pass
// through the same sidecar validator as local source deploys.
//
// Tokens: the install token is minted and scoped inside githubd's
// streaming call. It is NOT persisted to the deployment row, NOT
// logged, and NOT returned in the wire response. The raw value
// never crosses the file system or the audit sink.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

// handleSourceRefDeploy is the source-ref variant of
// createDeployment (cmd/apid/handlers.go:309). Mirrors the
// gate-chain shape (`loadAppAndPreflight` + IDOR + decode +
// validate + enqueue + audit + maybeFlipMFA) but swaps
// multipart-tarball for githubd-streamed-tarball and pins a
// distinct audit kind (`deploy.source_ref`).
//
// Extracted helpers in this file stay ≤ 50 lines each per the
// CLAUDE.md handler cap:
//
//   - resolveInstallToken     — durable install lookup, 404 on missing row
//   - streamSourceTarball     — gRPC streaming + cap-bound + spool
//   - auditSourceRefDeploy    — emits deploy.source_ref {…} + log
//   - isValidRef              — ref-shape guard before the gRPC fetch
//
//nolint:contextcheck // From the GitHub fetch on, r carries a context detached from the deploy-submission budget under the upload commit's size-scaled bound (deploy review 2026-11-10, E1); idempotentDeploy replays the outcome.
func (s *server) handleSourceRefDeploy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.deploySourceRef(w, r, acct, api.SourceRefDeployRequest{}, nil)
}

//nolint:contextcheck // The source fetch uses the deployment archive budget, detached from the requesting client.
func (s *server) deploySourceRef(w http.ResponseWriter, r *http.Request, acct state.Account, req api.SourceRefDeployRequest, rebuild *state.DeploymentRebuildPlan) {
	app, ok, limits := s.loadAppAndPreflight(w, r, acct)
	if !ok {
		return
	}
	if p := s.enforceSecurityPostureGate(r.Context(), app); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if rebuild == nil {
		if err := decodeJSON(r, &req); err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad request", err.Error()))
			return
		}
	}
	firstPreview, _ := r.Context().Value(firstGitPreviewContextKey{}).(*firstGitPreviewPlan)
	if firstPreview != nil && (!firstPreview.matchesPreviewIdentity(app) || !firstGitPreviewCanSubmit(app, firstPreview.ReopenPRPreview)) {
		api.WriteProblem(w, api.ErrSourceRefStale("the private first preview changed before submission"))
		return
	}
	production, _ := r.Context().Value(firstGitProductionContextKey{}).(*firstGitProductionSource)
	reviewedFirstGit := firstPreview
	if production != nil {
		if !production.plan.matchesProductionApp(app) || req.Ref != production.plan.Receipt.CommitSHA ||
			req.Repo != production.plan.Repo || req.PRNumber != 0 || req.TrafficPercent == nil || *req.TrafficPercent != 0 || !req.NoTriggers {
			api.WriteProblem(w, api.ErrSourceRefStale("the reviewed first production stage changed before submission"))
			return
		}
		reviewedFirstGit = &production.plan
	}
	req.Repo = strings.TrimSpace(req.Repo)
	req.Ref = strings.TrimSpace(req.Ref)
	req.SourceBranch = strings.TrimSpace(req.SourceBranch)
	if req.Repo == "" || req.Ref == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Validation failed", "repo and ref are required"))
		return
	}
	if !isValidRef(req.Ref) {
		api.WriteProblem(w, api.ErrInvalidRef(req.Ref))
		return
	}
	if req.SourceBranch != "" {
		if strings.HasPrefix(req.SourceBranch, "refs/tags/") {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid source branch", "source_branch must name a GitHub branch"))
			return
		}
		req.SourceBranch = strings.TrimPrefix(req.SourceBranch, "refs/heads/")
		if !isValidRef(req.SourceBranch) || !isCanonicalCommitSHA(req.Ref) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid source branch", "source_branch requires a valid branch name and a full 40-character commit SHA in ref"))
			return
		}
	}
	if problem := sourceRefCIGateProblem(r, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Forward-compat: only "tarball" is wired in PR-A; any other
	// value is a 400 so future readers don't silently drive a
	// half-implemented format.
	if req.Format != "" && req.Format != fieldNameTarball {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Unsupported format", "format must be '"+fieldNameTarball+"' (PR-A)"))
		return
	}
	rolloutReq := &api.CreateDeploymentRequest{Environment: req.Environment, TrafficPercent: req.TrafficPercent, Canary: req.Canary, RollbackOn5xx: req.RollbackOn5xx, DisableStartupCPUBoost: req.DisableStartupCPUBoost, MCPTaskMigrationOverride: req.MCPTaskMigrationOverride, OverrideFreeze: req.OverrideFreeze, ReleaseAt: req.ReleaseAt, ReleaseNotify: req.ReleaseNotify}
	if problem := reviewedSourceStage(req, rolloutReq); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if production != nil {
		rolloutReq.Scope = api.DefaultEnvScope
		rolloutReq.ExpectedReview = &production.releaseReview
	}
	checkPolicy, checkPolicyProblem := s.sourceDeploymentCheckPolicy(r.Context(), app, req)
	if checkPolicyProblem != nil {
		api.WriteProblem(w, checkPolicyProblem)
		return
	}
	if rebuild != nil {
		required := rebuild.RequiredChecks
		if rebuild.CommitCheck != "" || rebuild.DeploymentCheck != "" {
			required = nil
		}
		if checkPolicy.Revision != rebuild.PolicyRevision || !slices.Equal(checkPolicy.RequiredChecks, required) {
			api.WriteProblem(w, rebuildStale("the deployment check policy changed since review"))
			return
		}
	}
	if problem := s.verifiedProductionStage(r.Context(), acct, app, req, len(checkPolicy.RequiredChecks) != 0); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	rolloutReq.Overrides = sourceHealthcheckOverrides(req.Healthcheck)
	_, healthProblem := validateOverrides(rolloutReq, limits, acct.Plan)
	if healthProblem != nil {
		api.WriteProblem(w, healthProblem)
		return
	}
	if p := s.applyDeploymentEnvironment(r.Context(), acct, app, rolloutReq); p != nil {
		api.WriteProblem(w, p)
		return
	}
	app, reviewedSettings, reviewProblem := s.reviewedEnvironmentApp(w, r, acct, app, *rolloutReq)
	if reviewProblem != nil {
		api.WriteProblem(w, reviewProblem)
		return
	}
	if req.ExpectedSource != nil && req.NativeRollout == "" && (app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest) {
		api.WriteProblem(w, api.ErrValidation("service and worker source releases require their dedicated rollout workflow"))
		return
	}
	if req.NativeRollout != "" && app.Manifest.ExecutionMode != req.NativeRollout {
		api.WriteProblem(w, api.ErrValidation("native_rollout must match the reviewed workload mode"))
		return
	}

	if problem := s.previewDeployProblem(r.Context(), acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var access sourceRefAccess
	var p *api.Problem
	if reviewedFirstGit == nil {
		access, p = s.resolveSourceRefDeployAccess(r.Context(), acct, app, req)
	} else {
		access.installID, p = s.requireOwnedGitHubInstallation(r.Context(), acct.ID, reviewedFirstGit.InstallID)
	}
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	installID := access.installID
	if problem := s.checkReviewedSource(r.Context(), acct, app, req, installID); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	branchRef, branchProblem := s.sourceRefDeployBranch(r.Context(), acct.ID, access, req.Repo, req.Ref)
	if branchProblem != nil {
		api.WriteProblem(w, branchProblem)
		return
	}

	maxBytes := int64(limits.SourceTarballMaxMB) * 1024 * 1024
	// From here the deploy downloads, scans, hashes and publishes the whole
	// repository archive before it records the deployment. Under the flat
	// deploy-submission budget (RequestBudgetMax, 30 s) a large repository
	// failed on the deadline the way uploads did before H10-26, so it gets
	// the upload commit's size-scaled bound, sized by the plan's source cap
	// because the archive's size is unknown until it arrives. idempotentDeploy
	// replays the outcome to a client that stopped waiting (deploy review
	// 2026-11-10, E1).
	ctx, cancel := reqbudget.Detached(r.Context(), uploadCommitProcessTimeout(maxBytes))
	defer cancel()
	r = r.WithContext(ctx)
	stream, p := s.streamSourceRefArchive(r.Context(), acct.ID, access, req.Repo, req.Ref, maxBytes)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	defer func() { _ = stream.Body.Close() }()

	spoolPath, spoolBytes, p := validateAndSpool(stream.Body, limits)
	if p != nil {
		// A gRPC stream can fail after delivering some bytes. In that
		// case validateAndSpool only sees the pipe's read error; close
		// the stream first so the terminal *api.Problem is available
		// and the caller gets 503/source_ref_unavailable rather than a
		// misleading 400/bad-source response.
		_ = stream.Body.Close()
		if stream.Stats != nil && stream.Stats.Err != nil {
			if problem := api.AsProblem(stream.Stats.Err); problem != nil {
				api.WriteProblem(w, problem)
			} else {
				api.WriteProblem(w, api.ErrSourceRefUnavailable("source stream ended with an error"))
			}
			return
		}
		api.WriteProblem(w, p)
		return
	}
	sourceAccepted := false
	defer func() {
		if !sourceAccepted {
			_ = os.Remove(spoolPath)
		}
	}()
	// Close immediately after the reader reaches EOF so the gRPC client
	// publishes terminal stream metadata (including the resolved SHA and
	// any transport error) before the handler makes acceptance decisions.
	if closeErr := stream.Body.Close(); closeErr != nil {
		if problem := api.AsProblem(closeErr); problem != nil {
			api.WriteProblem(w, problem)
		} else {
			api.WriteProblem(w, api.ErrSourceRefUnavailable("source stream ended with an error"))
		}
		return
	}
	// Truncated means the codeload archive exceeded
	// SourceTarballMaxMB mid-stream; map that to RFC 7807 413.
	if stream.Stats != nil && stream.Stats.Truncated {
		api.WriteProblem(w, api.ErrSourceTooLarge(limits, spoolBytes))
		return
	}
	if stream.Stats != nil && stream.Stats.Err != nil {
		if problem := api.AsProblem(stream.Stats.Err); problem != nil {
			api.WriteProblem(w, problem)
		} else {
			api.WriteProblem(w, api.ErrSourceRefUnavailable("source stream ended with an error"))
		}
		return
	}
	resolvedSHA := ""
	if stream.Stats != nil {
		resolvedSHA = stream.Stats.ResolvedCommitSHA
	}
	if (req.ExpectedSource != nil || reviewedFirstGit != nil) && (resolvedSHA != req.Ref || stream.Stats == nil || stream.Stats.BytesStreamed != spoolBytes) {
		api.WriteProblem(w, api.ErrSourceRefStale("GitHub returned a different commit than the reviewed source"))
		return
	}
	if resolvedSHA == "" && isCanonicalCommitSHA(req.Ref) {
		resolvedSHA = req.Ref
	}
	if !isCanonicalCommitSHA(resolvedSHA) {
		api.WriteProblem(w, api.ErrSourceRefUnavailable("githubd did not return an immutable commit SHA"))
		return
	}
	if req.SourceBranch != "" && rebuild == nil {
		if p := s.verifyPinnedSourceBranch(r.Context(), acct.ID, installID, req.Repo, req.SourceBranch, resolvedSHA); p != nil {
			api.WriteProblem(w, p)
			return
		}
		branchRef = req.SourceBranch
	}
	if prob := s.scanSourceTarballSecrets(spoolPath, limits); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	buildApp, scopeProblem := s.sourceBuildApp(r.Context(), app, rolloutReq)
	if scopeProblem != nil {
		api.WriteProblem(w, scopeProblem)
		return
	}
	if prob := scanForAppStatefulShapeAtRoot(spoolPath, false, buildApp.RootDir, "", buildApp); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if problem := s.checkReviewedSource(r.Context(), acct, app, req, installID); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.StageVerificationPath != "" || production != nil {
		report := s.checkSourceConfiguration(r.Context(), buildApp, resolvedSHA, spoolPath)
		if report.Status != api.SourceConfigurationReady {
			api.WriteProblem(w, sourceConfigurationProblem(report))
			return
		}
	}
	manifest, manifestProblem := loadReviewedSourceManifest(spoolPath, buildApp, acct.Plan, req.ExpectedSource != nil || reviewedFirstGit != nil, s.agentStepsAllowed(acct))
	if manifestProblem != nil {
		api.WriteProblem(w, manifestProblem)
		return
	}
	sourceBuild, _, buildProblem := resolveSourceDockerfileBuild(spoolPath, buildApp.RootDir, buildApp, manifest)
	if buildProblem != nil {
		api.WriteProblem(w, buildProblem)
		return
	}
	releaseCommand, releaseProblem := reviewedSourceReleaseCommand(spoolPath, buildApp, manifest, req.ExpectedSource != nil || reviewedFirstGit != nil, s.releasePhaseOff)
	if releaseProblem != nil {
		api.WriteProblem(w, releaseProblem)
		return
	}
	var workflowDefs []api.WorkflowSpec
	operationSpecs := sourceOperationSpecs(manifest)
	if req.ExpectedSource != nil {
		var problem *api.Problem
		workflowDefs, operationSpecs, problem = s.reviewedSourceDeclarations(r.Context(), acct, app, req.ExpectedSource.ReleaseReview)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if manifest != nil {
		workflowDefs = manifest.Workflows
	}
	rolloutReq.Workflows = workflowDefs
	if s.answerSourceManifestPreview(w, r, acct, app, manifest) {
		return
	}
	rollout, sched, rolloutProblem := s.prepareSourceDeploymentRollout(r, acct, app, manifest, rolloutReq)
	if rolloutProblem != nil {
		api.WriteProblem(w, rolloutProblem)
		return
	}
	if production != nil && (!rollout.TrafficPercentExplicit || rollout.TrafficPercent != 0 || rollout.CanaryTotalSteps != 0) {
		api.WriteProblem(w, api.ErrSourceRefStale("production staging requires explicit zero traffic"))
		return
	}
	if !s.admitCanaryDeployment(w, r, rollout) {
		return
	}
	// A replay must never stage the old manifest over newer app settings.
	// Enqueue invokes admission only for the owner of a new operation.
	var stagedManifest sourceRefManifestStaged
	undo := func(ctx context.Context) {
		if sourceRefManifestNeedsRollback(stagedManifest) {
			if err := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), stagedManifest); err != nil {
				s.log.Warn("source-ref manifest rollback incomplete", "app_id", app.ID, "err", err)
			}
		}
	}
	stage := func(ctx context.Context) (context.Context, *api.Problem) {
		staged, problem := s.stageSourceDeploymentManifest(sched.stageRequest(r.WithContext(ctx)), acct, app, manifest, rollout, !req.NoTriggers)
		stagedManifest = staged
		if staged.cronIntent != nil {
			ctx = state.ContextWithDeploymentSubmission(ctx, staged.cronIntent.SessionID)
		}
		if staged.eventSubscriptionIntent != nil {
			ctx = state.ContextWithDeploymentEventSubscriptionConfig(ctx, staged.eventSubscriptionIntent)
		}
		return staged.buildContext(ctx), problem
	}
	// Ordinary source deployments stage before annotation validation and
	// compensate every later refusal. Requests with a possible operation
	// identity must wait for verification and exclusive admission.
	_, key, _ := authmw.AccountFromContext(r)
	stageOnAdmission := rebuild != nil || reviewedFirstGit != nil || key != nil && key.GitHubPush.Valid()
	operationID := ""
	manifestCommitted := false
	defer func() {
		// Enqueue owns compensation under the claim for durable operations.
		if operationID == "" && !manifestCommitted {
			undo(r.Context())
		}
	}()
	if !stageOnAdmission {
		stagedCtx, problem := stage(r.Context())
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		r = r.WithContext(stagedCtx)
	}

	// Issue #977 / ADR-116: validate annotation fields carried on
	// the JSON body. The source-ref path uses the JSON wire (vs the
	// tarball path's multipart), so the values arrive on req.Reason /
	// req.Tag / req.DeployedBy / req.PRNumber directly. Same DB CHECK
	// mirrors as the tarball path; nil/zero values pass through to NULL
	// on the row.
	ann := annotationFromRequest(req)
	if prob := validateAnnotationForm(ann); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if reviewedFirstGit != nil {
		if production != nil && !time.Now().Before(reviewedFirstGit.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL)) {
			api.WriteProblem(w, expiredFirstGitPreview())
			return
		}
		if p := s.checkFirstGitPreviewRuntimeSecrets(r.Context(), *reviewedFirstGit, app); p != nil {
			api.WriteProblem(w, p)
			return
		}
		if p := s.checkFirstGitPreviewHead(r.Context(), *reviewedFirstGit); p != nil {
			api.WriteProblem(w, p)
			return
		}
	}
	if !eligibleAccountDeploy(w, r, acct) {
		return
	}

	prev, _ := s.store.LatestDeployment(r.Context(), app.ID)
	var sourceInstallationID int64
	if branchRef != "" {
		sourceInstallationID = installID
	}
	deployCtx, scheduleResult, ok := s.withDeploymentSchedule(r.Context(), w, r, acct, app, sched)
	if !ok {
		return
	}
	checkBranch := branchRef
	if rebuild == nil {
		var problem *api.Problem
		operationID, problem = s.githubPushRunOperation(r, acct, app, req, rollout.Scope, installID, branchRef, resolvedSHA)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if firstPreview != nil {
		operationID = firstPreview.buildOperationID(state.DeploymentKindPreview)
	}
	var productionPreviewID string
	var productionResumeUntil *time.Time
	if production != nil {
		operationID = production.plan.buildOperationID(state.DeploymentKindGitHub)
		productionPreviewID = production.previewID
		deadline := production.plan.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL)
		productionResumeUntil = &deadline
	}
	var rebuildSource *api.DeploymentRebuildSource
	if rebuild != nil {
		checkBranch, operationID = rebuild.Branch, rebuildOperationID(rebuild.ID)
		rebuildSource = &rebuild.DeploymentRebuildSource
	}
	var githubCheck *state.StagedGitHubCheck
	if len(checkPolicy.RequiredChecks) != 0 {
		githubCheck = &state.StagedGitHubCheck{Repository: req.Repo, RepositoryID: req.ExpectedSource.RepositoryID,
			InstallationID: installID, Branch: checkBranch, DeploymentScoped: true, Policy: &checkPolicy}
	} else if req.StageGitHubCheck != "" || req.StageDeploymentCheck != "" {
		githubCheck = &state.StagedGitHubCheck{Selector: req.StageGitHubCheck, Repository: req.Repo,
			RepositoryID: req.ExpectedSource.RepositoryID, InstallationID: installID, Branch: checkBranch,
			DeploymentScoped: req.StageDeploymentCheck != "", DeploymentSelector: req.StageDeploymentCheck}
	}
	deploymentKind := state.DeploymentKindGitHub
	if firstPreview != nil {
		deploymentKind = state.DeploymentKindPreview
		if firstPreview.PR > 0 {
			var renewFor time.Duration
			if firstPreview.ReopenPRPreview {
				renewFor = previewCreateDefaultTTL
			}
			deployCtx = state.ContextWithReviewedPRPreview(deployCtx, app, renewFor, limits)
		}
	}
	admit := s.admitSourceDeploy(w.Header(), acct)
	prepareBuild := s.stagePostgresChangesForBuild(acct, app, stagedManifest)
	if stageOnAdmission {
		charge := admit
		admit = func(ctx context.Context, submission *apidsource.EnqueueParams) (context.Context, error) {
			submission.UndoDelivery = undo
			ctx, problem := stage(ctx)
			if problem != nil {
				return nil, problem
			}
			submission.PrepareBuild = s.stagePostgresChangesForBuild(acct, app, stagedManifest)
			return charge(ctx, submission)
		}
		// A committed deployment with a missing build skips admission but
		// still needs its deployment-specific capture intent before queueing.
		dark := rollout.TrafficPercentExplicit && rollout.TrafficPercent == 0 && rollout.CanaryTotalSteps == 0
		if !req.NoTriggers && !dark {
			prepareBuild = func(ctx context.Context, d state.Deployment) error {
				prepare, problem := s.prepareBridgePostgresChanges(ctx, acct, app, manifest, d.Scope)
				if problem != nil {
					return problem
				}
				if prepare != nil {
					return prepare(ctx, d)
				}
				return nil
			}
		}
	}
	res, err := apidsource.Enqueue(deployCtx, s.store, s.notif, apidsource.EnqueueParams{
		AdmitDelivery: admit,
		OperationID:   operationID,
		// Access is applied in the build transaction. A partial handoff
		// skipped admission, so restore only this hook using the saved rollout.
		ResumeBuildContext: func(ctx context.Context, d state.Deployment) context.Context {
			if access := s.sourceBuildAccess(acct, app, manifest, d); access != nil {
				return access(ctx)
			}
			return ctx
		},
		DeliveryRate:                operationDeployRate(acct, operationID),
		Rebuild:                     rebuildSource,
		PrepareBuild:                prepareBuild,
		ExpectedReview:              rolloutReq.ExpectedReview,
		ReviewedRolloutMode:         req.NativeRollout,
		ReviewedSettings:            reviewedSettings,
		OperationDefinitions:        operationSpecs,
		OperationAdmissionEnabled:   s.operation.OperationDefinitionsAdmission(app.AccountID, app.ID, rollout.Scope, operationSpecs),
		Activity:                    s.newDeploymentActivity(r.Context(), r, acct, app, map[string]any{"source": "source_ref", "scope": rollout.Scope}),
		AppID:                       app.ID,
		Kind:                        deploymentKind,
		SourcePath:                  spoolPath,
		SourceBytes:                 spoolBytes,
		SourceRoot:                  buildApp.RootDir,
		DockerfilePath:              sourceBuild.path,
		DockerfileBuild:             sourceBuild.options,
		SourceURL:                   fmt.Sprintf("github://%s@%s", req.Repo, resolvedSHA),
		CommitSHA:                   resolvedSHA,
		GitHubSourceRef:             branchRef,
		GitHubInstallationID:        sourceInstallationID,
		FirstGitProductionPreviewID: productionPreviewID,
		FirstGitStageResumeUntil:    productionResumeUntil,
		StagedResponsePath:          req.StageVerificationPath,
		StagedBrowserCheckSpec:      req.StageBrowserCheckSpec,
		StagedVerificationWorkflow:  req.StageVerificationWorkflow,
		StagedGitHubCheck:           githubCheck,
		StagedCheckPolicyRevision:   checkPolicy.Revision,
		Scope:                       rollout.Scope,
		FunctionRuntime:             functionRuntimeForApp(buildApp),
		LogSpool:                    spoolRoot(),
		Log:                         s.log,
		// Issue #606 / SAFE-RELEASES-E.1: server-stamped actor
		// attribution. The source-ref path is the dashboard +
		// CLI flow that streams a GH repo through the apid
		// pipeline (cmd/apid/handlers_source_ref.go), NOT the
		// githubd_bridge push-triggered path (which stamps
		// "github" + pusher at the bridge itself — see
		// cmd/apid/githubd_bridge.go::EnqueueBuild). This
		// handler runs over HTTP, so the via classifier routes
		// through cmd/apid.deploy_actor.routeKindForRequest.
		ActorUserID: acct.ID,
		ActorVia:    routeKindForRequest(r),
		ActorFromIP: middleware.ClientIP(r),
		// Issue #977 / ADR-116: annotation surface forwarded onto
		// the deployment row from the request's annotationForm.
		// nil/zero values are dropped by EnqueueParams handling.
		Reason:                   ann.Reason,
		Tag:                      ann.Tag,
		DeployedBy:               ann.DeployedBy,
		PRNumber:                 ann.PRNumber,
		TrafficPercent:           rollout.TrafficPercent,
		TrafficPercentExplicit:   rollout.TrafficPercentExplicit,
		RollbackOn5xx:            rollout.RollbackOn5xx,
		DisableStartupCPUBoost:   rollout.DisableStartupCPUBoost,
		MCPTaskMigrationOverride: rollout.MCPTaskMigrationOverride,
		CanaryPreset:             rollout.CanaryPreset,
		CanaryStep:               rollout.CanaryStep,
		CanaryTotalSteps:         rollout.CanaryTotalSteps,
		CanaryStepStartedAt:      rollout.CanaryStepStartedAt,
		CanaryStages:             rollout.CanaryStages,
		ReleaseCommand:           releaseCommand.command,
		ReleaseCommandShell:      releaseCommand.shell,
		Workflows:                append(json.RawMessage(nil), rollout.Workflows...),
		Sidecars:                 append(json.RawMessage(nil), rollout.Sidecars...),
		OverrideHealthcheck:      append(json.RawMessage(nil), rollout.OverrideHealthcheck...),
		OverrideReadinessProbe:   append(json.RawMessage(nil), rollout.OverrideReadinessProbe...),
		OverrideMainDependsOn:    append(json.RawMessage(nil), rollout.OverrideMainDependsOn...),
		ServiceRollout:           state.IsServiceRollout(rollout),
	})
	if err != nil {
		// A queued source build may have committed even when its reply was
		// lost. Retain reviewed source on ambiguous enqueue failure.
		if req.ExpectedSource != nil && !res.SourceRejected && !errors.Is(err, state.ErrReleaseReviewChanged) {
			sourceAccepted = true
		}
		if operationID != "" && (res.DeploymentID != "" || res.DeploymentAcceptanceUncertain) {
			// A committed operation can resume its build. Preserve its
			// settings and any spool referenced by that deployment.
			id, _ := apidsource.OperationIDs(operationID, app.ID)
			readCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			accepted, readErr := s.store.DeploymentByID(readCtx, id)
			stop()
			switch {
			case readErr == nil:
				sourceAccepted = accepted.AppID == app.ID && accepted.CommitSHA == resolvedSHA && accepted.SourcePath == spoolPath
			case !errors.Is(readErr, state.ErrNotFound):
				// The submission may have committed. A replay uses its saved
				// source and does not reapply manifest settings.
				sourceAccepted = true
			}
		}
		if firstPreview != nil && firstPreview.PR > 0 {
			var quota *state.QuotaError
			switch {
			case errors.Is(err, state.ErrReviewedPRPreviewChanged):
				api.WriteProblem(w, api.ErrSourceRefStale("the first preview lease changed while applying; review the pull request again"))
				return
			case errors.As(err, &quota):
				api.WriteProblem(w, previewQuotaProblem(quota, acct.Plan))
				return
			}
		}
		s.writeDeploymentCreateError(w, err)
		return
	}
	manifestCommitted = true
	sourceAccepted = true
	s.auditSourceRefManifestScaling(r.Context(), acct, app, stagedManifest)
	s.auditSourceRefDeploy(r, acct, app, res, prev, req, resolvedSHA, access, ann)
	// Reload the deployment row so the response carries the
	// canonical wire shape (mirrors createDeployment's
	// LatestDeployment re-read).
	d, err := s.store.DeploymentByID(r.Context(), res.DeploymentID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read deployment"))
		return
	}
	if operationID != "" && d.SourcePath != "" && d.SourcePath != spoolPath {
		sourceAccepted = false
	}
	d.StagedReview = res.StagedReview
	s.auditDeploymentSchedule(r, acct, app, d, sched, scheduleResult)
	if rebuild != nil {
		rebuild.StartedAt = time.Now()
		plan, readErr := s.observeDeploymentRebuild(r.Context(), app, *rebuild)
		if readErr != nil || plan.Status != "accepted" {
			api.WriteProblem(w, api.ErrCapacity("could not read the accepted rebuild, reopen its receipt"))
			return
		}
		writeDeploymentRebuild(w, http.StatusAccepted, plan.DeploymentRebuild)
		return
	}
	writeJSON(w, http.StatusAccepted, s.deploymentResponse(r.Context(), d, app))
}

func (s *server) verifyPinnedSourceBranch(ctx context.Context, accountID string, installationID int64, repo, branch, commitSHA string) *api.Problem {
	branchHeads, ok := s.githubd.(interface {
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	if !ok {
		return api.ErrSourceRefUnavailable("GitHub branch verification is not configured")
	}
	head, found, err := branchHeads.GetBranchHead(ctx, accountID, installationID, repo, branch)
	if err != nil {
		return api.ErrSourceRefUnavailable("could not verify the source branch after fetching its commit")
	}
	if !found {
		return api.ErrSourceRefStale(fmt.Sprintf("GitHub branch %q no longer exists", branch))
	}
	if !isCanonicalCommitSHA(head) {
		return api.ErrSourceRefUnavailable("GitHub returned an invalid branch head")
	}
	if !strings.EqualFold(head, commitSHA) {
		return api.ErrSourceRefStale(fmt.Sprintf("GitHub branch %q no longer points to source commit %s", branch, commitSHA))
	}
	return nil
}

// resolveSourceRefBranch records mutable intent only when GitHub confirms the
// requested ref currently names a branch. Tags and commit IDs keep their
// existing pinned-to-SHA behavior. A lookup failure is surfaced instead of
// silently accepting an unverifiable mutable ref.
func (s *server) resolveSourceRefBranch(ctx context.Context, accountID string, installationID int64, repo, ref string) (string, *api.Problem) {
	branch := strings.TrimPrefix(ref, "refs/heads/")
	if strings.HasPrefix(ref, "refs/tags/") || isSourceRefSHA(ref) {
		return "", nil
	}
	branchHeads, ok := s.githubd.(interface {
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	if !ok {
		return "", api.ErrSourceRefUnavailable("GitHub branch verification is not configured")
	}
	head, found, err := branchHeads.GetBranchHead(ctx, accountID, installationID, repo, branch)
	if err != nil {
		return "", api.ErrSourceRefUnavailable("could not verify whether the requested GitHub ref is a branch")
	}
	if !found {
		return "", nil
	}
	if !isCanonicalCommitSHA(head) {
		return "", api.ErrSourceRefUnavailable("GitHub returned an invalid branch head")
	}
	return branch, nil
}

func isSourceRefSHA(ref string) bool {
	if len(ref) < 7 || len(ref) > 40 {
		return false
	}
	for _, r := range ref {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}

func (s *server) auditSourceRefManifestScaling(ctx context.Context, acct state.Account, app state.App, staged sourceRefManifestStaged) {
	if !staged.scalingChanged {
		return
	}
	s.audit.Emit(ctx, "app.updated", &acct.ID, map[string]any{
		"app_id": app.ID,
		"slug":   app.Slug,
		"old": map[string]any{
			"scaling_policy": statePolicyToDTO(staged.previousScalingPolicy),
		},
		"new": map[string]any{
			"scaling_policy": statePolicyToDTO(staged.appliedScalingPolicy),
		},
		"source": "deploy.source_ref",
	})
}

// resolveInstallToken prefers an exact app/repository binding. For an unbound
// repository it checks every account-owned installation's repository catalog
// and accepts exactly one match. This avoids the old recency fallback, which
// could send an organization repository through an unrelated installation.
func (s *server) resolveInstallToken(ctx context.Context, acct state.Account, app state.App, repoFullName string) (int64, *api.Problem) {
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err == nil && canonicalGitHubRepo(binding.RepoFullName) == canonicalGitHubRepo(repoFullName) {
		return s.requireOwnedGitHubInstallation(ctx, acct.ID, binding.InstallID)
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return 0, api.ErrCapacity("could not load repository binding")
	}
	return s.resolveRepositoryInstallation(ctx, acct.ID, repoFullName)
}

func (s *server) resolveRepositoryInstallation(ctx context.Context, accountID, repoFullName string) (int64, *api.Problem) {
	installs, err := s.store.ListGitHubInstallationsForAccount(ctx, accountID)
	if err != nil {
		return 0, api.ErrCapacity("could not list GitHub installations")
	}
	if len(installs) == 0 {
		return 0, api.ErrGitHubInstallNotFound()
	}

	wanted := canonicalGitHubRepo(repoFullName)
	matches := make([]int64, 0, 1)
	for _, inst := range installs {
		repos, listErr := s.githubd.ListInstallableRepos(ctx, accountID, inst.InstallationID)
		if listErr != nil {
			if problem := api.AsProblem(listErr); problem != nil {
				return 0, problem
			}
			return 0, api.ErrSourceRefUnavailable("could not resolve the repository's GitHub installation")
		}
		for _, repo := range repos {
			if canonicalGitHubRepo(repo.FullName) == wanted {
				matches = append(matches, inst.InstallationID)
				break
			}
		}
	}
	switch len(matches) {
	case 0:
		return 0, api.NewProblem(http.StatusForbidden, api.CodeGitHubRepoNotAccessible,
			"Repository is not accessible", "none of this account's GitHub App installations can access the repository")
	case 1:
		return matches[0], nil
	default:
		return 0, api.NewProblem(http.StatusConflict, api.CodeGitHubInstallAmbiguous,
			"GitHub installation is ambiguous", "more than one connected installation can access the repository; bind the app to select one")
	}
}

func (s *server) requireOwnedGitHubInstallation(ctx context.Context, accountID string, installationID int64) (int64, *api.Problem) {
	inst, err := s.store.GitHubInstallForAccountInstallation(ctx, accountID, installationID)
	if errors.Is(err, state.ErrNotFound) {
		return 0, api.ErrGitHubInstallNotFound()
	}
	if err != nil {
		return 0, api.ErrCapacity("could not load GitHub installation")
	}
	if inst.InstallationID <= 0 {
		return 0, api.ErrGitHubInstallNotFound()
	}
	return inst.InstallationID, nil
}

// streamSourceTarball opens a server-streaming gRPC to githubd.
// Returns the *StreamSourceRefResult so the caller can read
// truncated + bytes_streamed via Stats on Close.
//
// The githubd-side cap is passed through as
// maxArchiveBytes=SourceTarballMaxMB*MiB so the wire shape
// fails closed mid-stream rather than OOM'ing the box.
// streamSourceTarball streams repo@ref through installID, which installOwner
// (the namespace that owns the installation) must hold.
func (s *server) streamSourceTarball(ctx context.Context, installOwner string, installID int64, repo, ref string, maxArchiveBytes int64) (*StreamSourceRefResult, *api.Problem) {
	res, err := s.githubd.StreamSourceRef(ctx, installOwner, installID, repo, ref, maxArchiveBytes)
	if err != nil {
		if p := api.AsProblem(err); p != nil {
			return nil, p
		}
		return nil, api.ErrSourceRefUnavailable("stream source tarball failed")
	}
	if res == nil || res.Body == nil {
		return nil, api.ErrSourceRefUnavailable("githubd returned empty stream")
	}
	return res, nil
}

// auditSourceRefDeploy emits the `deploy.source_ref` audit row
// with the canonical {repo, ref, source_sha, install_id, ...}
// payload. log line mirrors createDeployment's
// "deployment created" — slug, deployment id, source SHA. The
// raw install token is NEVER in the payload (the token stays
// scoped to the streaming call only).
//
// Issue #606 / SAFE-RELEASES-E.1: per-call actor attribution.
// The deployment row was just stamped with the four actor
// columns by apidsource.Enqueue — we re-read it here so the
// audit row carries the resolved "<via>:<id>" actor on
// events.actor AND the actor_* payload keys (via mergeActorAudit).
// Issue #977 / ADR-116: the audit data{} map gains 4 keys
// (reason / tag / deployed_by / pr_number) when present via
// mergeAnnotationAudit (see handlers_source_tarball.go). nil/zero
// values are omitted so pre-feature rows stay byte-identical at
// the JSON layer.
func (s *server) auditSourceRefDeploy(r *http.Request, acct state.Account, app state.App, res apidsource.EnqueueResult, prev state.Deployment, req api.SourceRefDeployRequest, resolvedSHA string, access sourceRefAccess, ann annotationForm) {
	ctx := r.Context()

	s.log.Info("source-ref deployment enqueued",
		"deployment", res.DeploymentID,
		"app", app.ID,
		"repo", logsanitize.Field(req.Repo),
		"ref", logsanitize.Field(req.Ref),
		"source_sha", logsanitize.Field(resolvedSHA),
		"deployed_by", logsanitize.Field(ann.DeployedBy),
		slog.Int("pr_number", ann.PRNumber),
		"tag", logsanitize.Field(ann.Tag),
	)
	// Re-read the just-written deployment row to pick up the
	// actor columns (apidsource.Enqueue stamped them in its tx).
	d, dErr := s.store.DeploymentByID(ctx, res.DeploymentID)
	if dErr != nil {
		// MEDIUM review #4: when the read-back fails we must
		// NOT fall through with a zero Deployment — that would
		// make resolvedActorString emit ':unknown' (via empty,
		// '<via>:unknown' branch) and bypass EmitAs's actor==''
		// fallback. The audit row would land with corrupt
		// attribution exactly when forensics needs it most.
		// Early-return without an audit row: the durable
		// deployment row is already committed (with the
		// structured actor columns stamped at INSERT time), so
		// the SOC 2 / GDPR audit-trail question still has an
		// answer via deployments.deployed_by_user_id /
		// deployed_via / deployed_from_ip; the events-table
		// row just doesn't get stamped this time. Operator
		// can grep by deployment_id and recover attribution
		// from the row directly.
		s.log.Warn("auditSourceRefDeploy: skip audit row, read deployment for actor attribution failed",
			"deployment", res.DeploymentID, "err", dErr)
		return
	}
	resolvedActor := resolvedActorString(d.DeployedVia, d.DeployedByUserID, d.PusherLogin)
	supersedes := prev.ID
	if state.IsServiceRollout(d) {
		// The predecessor remains live until readiness promotion; do not
		// claim this enqueue replaced it in the audit timeline.
		supersedes = ""
	}
	data := map[string]any{
		"app_id":        app.ID,
		"deployment_id": res.DeploymentID,
		"build_id":      res.BuildID,
		"repo":          req.Repo,
		"ref":           req.Ref,
		"source_sha":    resolvedSHA,
		"install_id":    access.installID,
		"supersedes":    supersedes,
	}
	if access.public {
		// ADR-20261126164847: read as a public repository, no installation.
		data["access"] = "public"
	}
	// Issue #977 / ADR-116: mirror the annotation surface into
	// the deploy.source_ref audit row. mergeAnnotationAudit is
	// "omit when zero" so pre-feature rows stay byte-identical
	// at the JSON layer.
	mergeAnnotationAudit(data, ann)
	s.audit.EmitAs(ctx, resolvedActor, "deploy.source_ref", &acct.ID, mergeAgentAudit(mergeActorAudit(data, d.DeployedByUserID, d.DeployedVia, d.DeployedFromIP, d.PusherLogin), r))
	s.recordDeploymentActivity(ctx, r, acct, app, d,
		map[string]any{"revision": d.Revision, "scope": d.Scope, "supersedes": supersedes, "source": "source_ref"})
}

// isValidRef is the cheap pre-flight ref-shape guard. Anything
// rejected here never reaches the githubd bridge. Branch / tag /
// short-SHA / 40-char SHA all clear the shape predicate; githubd
// resolves non-SHA refs and the handler accepts only its canonical
// 40-character result.
//
// Mirrors the predicate githubd uses for codeload paths
// (cmd/githubd/source_ref_streamer.go::isValidSourceRefRef).
// We intentionally do NOT call that internal helper — apid ↔
// githubd only communicate over the gRPC seam (CLAUDE.md component
// ownership).
func isValidRef(ref string) bool {
	if len(ref) < 1 || len(ref) > 200 || ref == "@" || strings.HasPrefix(ref, "/") ||
		strings.HasSuffix(ref, "/") || strings.Contains(ref, "//") ||
		strings.Contains(ref, "..") || strings.Contains(ref, "@{") ||
		strings.HasSuffix(ref, ".") {
		return false
	}
	if len(ref) < 7 && isLowerHexRef(ref) {
		return false
	}
	if strings.ContainsRune(ref, 92) || strings.ContainsRune(ref, 0) ||
		strings.ContainsRune(ref, 96) || strings.ContainsRune(ref, 63) ||
		strings.ContainsRune(ref, 37) || strings.ContainsRune(ref, 91) ||
		strings.ContainsRune(ref, 93) || strings.ContainsRune(ref, 123) ||
		strings.ContainsRune(ref, 125) || strings.ContainsRune(ref, 60) ||
		strings.ContainsRune(ref, 62) || strings.ContainsRune(ref, 34) ||
		strings.ContainsRune(ref, 39) || strings.ContainsRune(ref, '*') {
		return false
	}
	for _, r := range ref {
		if r <= 0x20 || r == 0x7f || r == 58 || r == 94 || r == 126 {
			return false
		}
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") ||
			strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func isLowerHexRef(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func isCanonicalCommitSHA(s string) bool {
	return api.ValidSourceConfigurationCommit(s)
}
