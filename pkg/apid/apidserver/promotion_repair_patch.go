package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/state"
)

type promotionRepairPatchRunner func(context.Context, state.PromotionRepairPatchPlan, api.PromotionRepairPatchRequest) (repairpatch.Result, error)

func (s *server) promotionRepairPatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	sub, ok := s.loadRepairSubmission(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.PromotionRepairPatchStore)
	if !ok {
		api.WriteProblem(w, repairSubmissionUnavailable("hosted repair validation is unavailable"))
		return
	}
	if r.Method == http.MethodGet {
		id := r.PathValue("run_id")
		if !api.ValidDeploymentAttemptID(id) {
			api.WriteProblem(w, api.ErrValidation("provide the repair validation run ID"))
			return
		}
		result, err := store.PromotionRepairPatch(r.Context(), sub.receipt, id)
		switch {
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such repair validation run")
		case err != nil:
			api.WriteProblem(w, repairSubmissionUnavailable("could not read repair validation"))
		default:
			writeJSON(w, http.StatusOK, result.PromotionRepairPatchRun)
		}
		return
	}
	var input api.PromotionRepairPatchRequest
	if !httpkit.DecodeJSONLimit(w, r, &input, (api.PromotionRepairPatchMaxBytes+api.PromotionRepairFixtureMaxBytes)*6+2048) {
		return
	}
	if !input.Valid() {
		api.WriteProblem(w, api.ErrValidation("request a proposal or supply a Git unified diff up to 64 KiB, with an optional synthetic JSON object up to 8 KiB"))
		return
	}
	if !sub.receipt.CanHaveSavedPreviewRepair(sub.app.ID, sub.receipt.AttemptID) ||
		!api.ValidPreviewReviewPath(sub.path) || sub.app.AppProtocol == api.AppProtocolGRPC {
		api.WriteProblem(w, api.ErrValidation("select a saved-preview canary with an attributed HTTP failure"))
		return
	}
	if s.repairPatchRunner == nil && !s.sandboxAPI.RepairReady() {
		api.WriteProblem(w, repairSubmissionUnavailable("the hosted repair sandbox is unavailable"))
		return
	}
	if acct.Plan == api.PlanFree && s.repairPatchRunner == nil {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxMaxLifetimeSec", 0, 1))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	plan, problem := s.planPromotionRepairPatch(ctx, sub, input)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	run, err := store.QueuePromotionRepairPatch(ctx, sub.receipt, plan, input)
	if err != nil {
		api.WriteProblem(w, repairSubmissionUnavailable("could not queue hosted repair validation"))
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *server) planPromotionRepairPatch(ctx context.Context, sub repairSubmissionContext, input api.PromotionRepairPatchRequest) (state.PromotionRepairPatchPlan, *api.Problem) {
	var plan state.PromotionRepairPatchPlan
	failed, err := s.store.DeploymentByID(ctx, sub.receipt.DeploymentID)
	if err != nil || !api.ValidSourceConfigurationCommit(failed.CommitSHA) {
		return plan, repairSubmissionUnavailable("could not read the exact failed GitHub commit")
	}
	binding, problem := s.repairSubmissionBinding(ctx, sub, "")
	if problem != nil {
		return plan, problem
	}
	git, err := s.repairSubmissionProvider(ctx, sub.app, binding)
	if err != nil {
		return plan, repairSubmissionUnavailable("could not authorize the app's GitHub connection")
	}
	base, err := git.head(ctx, binding.ProductionBranch)
	if err != nil {
		return plan, repairSubmissionUnavailable("could not pin the current production branch")
	}
	failedTree, err := git.tree(ctx, failed.CommitSHA)
	if err != nil {
		return plan, repairSubmissionUnavailable("could not pin the failed Git tree")
	}
	baseTree := failedTree
	if base != failed.CommitSHA {
		baseTree, err = git.tree(ctx, base)
		if err != nil {
			return plan, repairSubmissionUnavailable("could not pin the production branch Git tree")
		}
	}
	root := failed.SourceRoot
	if root == "" {
		root = sub.app.RootDir
	}
	if root == "." {
		root = ""
	}
	if root != "" && (root != path.Clean(root) || strings.HasPrefix(root, "/") ||
		root == ".." || strings.HasPrefix(root, "../") || strings.Contains(root, "\\")) {
		return plan, api.ErrValidation("the failed release must identify a repository-relative workload")
	}
	plan = state.PromotionRepairPatchPlan{
		PromotionRepairPatchRun: api.PromotionRepairPatchRun{
			App: sub.app.Slug, PromotionAttempt: sub.receipt.AttemptID, Path: sub.path,
			FailedCommit: failed.CommitSHA, BaseCommit: base,
			Status: "queued",
		},
		AppID: sub.app.ID, AccountID: sub.app.AccountID, Repository: binding.RepoFullName, SourceRoot: root,
		BindingID: binding.BindingID, InstallationID: binding.InstallID, BaseBranch: binding.ProductionBranch,
		FailedTree: failedTree, BaseTree: baseTree, ExpectedHTTP: sub.receipt.ServingVerification.ComparisonCanary.Candidate.HTTPStatus,
	}
	if input.Propose {
		if problem := s.pinRepairProposal(ctx, sub, git, &plan); problem != nil {
			return plan, problem
		}
	} else {
		digest := sha256.Sum256([]byte(input.Patch))
		plan.PatchSHA256 = hex.EncodeToString(digest[:])
	}
	identity, _ := json.Marshal(struct {
		Plan    state.PromotionRepairPatchPlan `json:"plan"`
		Fixture json.RawMessage                `json:"fixture"`
		Version string                         `json:"version"`
	}{plan, input.Fixture, "publishable-v1"})
	id := sha256.Sum256(identity)
	plan.ID = hex.EncodeToString(id[:16])
	return plan, nil
}

func (s *server) pinRepairProposal(ctx context.Context, sub repairSubmissionContext, git repairSubmissionGitHub, plan *state.PromotionRepairPatchPlan) *api.Problem {
	canary := sub.receipt.ServingVerification.ComparisonCanary
	restored := canary.Restoration
	failure := canary.Candidate
	unavailable := repairSubmissionChanged("A verified response from the restored predecessor on the original GET is required to propose a repair.")
	if restored == nil || restored.Status != api.PromotionServingVerified || !restored.VerifiesExpectedDeployment() ||
		!restored.MatchesExpectedDeployment(sub.receipt.ExpectedServingDeploymentID) ||
		restored.ProductionVerificationPath() != sub.path || restored.CheckedAt.Before(failure.CheckedAt) ||
		failure.Status != api.PromotionServingFailed || !failure.MatchesExpectedDeployment(sub.receipt.DeploymentID) ||
		failure.ProductionVerificationPath() != sub.path || !api.ValidPromotionServingRequestID(failure.RequestID) {
		return unavailable
	}
	deployment, err := s.store.DeploymentByID(ctx, restored.ObservedDeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return unavailable
	}
	if err != nil {
		return repairSubmissionUnavailable("could not read the recorded passing release")
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(deployment.Kind), SourceURL: deployment.SourceURL, CommitSHA: deployment.CommitSHA,
	})
	root := deployment.SourceRoot
	if root == "" {
		root = sub.app.RootDir
	}
	if root == "." {
		root = ""
	}
	if !pinned || deployment.Kind != state.DeploymentKindGitHub || deployment.AppID != sub.app.ID || deployment.Scope != api.DefaultEnvScope ||
		!strings.EqualFold(repo, plan.Repository) || !api.ValidSourceConfigurationCommit(deployment.CommitSHA) ||
		deployment.CommitSHA == plan.FailedCommit || root != plan.SourceRoot {
		return repairSubmissionChanged("The passing release must pin a different commit of the same GitHub workload.")
	}
	tree, err := git.tree(ctx, deployment.CommitSHA)
	if err != nil {
		return repairSubmissionUnavailable("could not pin the passing release's Git tree")
	}
	plan.PassingTree, plan.PassingCommit = tree, deployment.CommitSHA
	plan.PassingDeploymentID, plan.FailedRequestID = deployment.ID, failure.RequestID
	return nil
}

func (s *server) runPromotionRepairPatchWorker(ctx context.Context) {
	store, ok := s.store.(state.PromotionRepairPatchStore)
	if !ok || !s.sandboxAPI.RepairReady() {
		return
	}
	ticker := time.NewTicker(promotionCheckPoll)
	defer ticker.Stop()
	cleanup := time.NewTicker(time.Minute)
	defer cleanup.Stop()
	for ctx.Err() == nil {
		s.runPromotionRepairPatchPass(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-cleanup.C:
			prune, cancel := context.WithTimeout(ctx, 4*time.Second)
			if err := store.PurgeExpiredRepairPatchPublications(prune); err != nil {
				logCustomerFailure(s.log, "purge expired repair patch publications", err)
			}
			cancel()
		}
	}
}

func (s *server) runPromotionRepairPatchPass(ctx context.Context, store state.PromotionRepairPatchStore) {
	claim, err := store.ClaimPromotionRepairPatch(ctx)
	if errors.Is(err, state.ErrNotFound) {
		return
	}
	if err != nil {
		logCustomerFailure(s.log, "claim repair patch validation", err)
		return
	}
	runner := s.repairPatchRunner
	if runner == nil {
		runner = s.runRepairPatchSandbox
	}
	work, cancel := context.WithTimeout(ctx, 6*time.Minute)
	proof, err := runner(work, claim.Plan, claim.Input)
	cancel()
	if ctx.Err() != nil {
		return
	} // another worker can recover the run after its lease expires
	result := claim.Plan.PromotionRepairPatchRun
	result.Status, result.FailureCode = "failed", "sandbox_unavailable"
	if err == nil {
		result.BaselineHTTP, result.FixedHTTP = proof.BaselineHTTP, proof.FixedHTTP
		if proof.FailureCode != "" {
			result.FailureCode = proof.FailureCode
		} else if proof.BaselineHTTP == claim.Plan.ExpectedHTTP && proof.FixedHTTP >= 200 && proof.FixedHTTP < 300 &&
			api.ValidSourceConfigurationCommit(proof.TestedTree) && proof.TestedTree != claim.Plan.BaseTree {
			result.Status, result.TestedSourceTree, result.FailureCode = "verified", proof.TestedTree, ""
		}
	}
	if result.Status == "verified" && claim.Input.Propose {
		generated := api.PromotionRepairPatchRequest{Patch: proof.GeneratedPatch}
		if !generated.Valid() || len(proof.Changes) == 0 {
			result.Status, result.TestedSourceTree, result.FailureCode = "failed", "", "proposal_unavailable"
		} else {
			digest := sha256.Sum256([]byte(generated.Patch))
			result.PatchSHA256 = hex.EncodeToString(digest[:])
			claim.Input.Patch = generated.Patch
		}
	}
	save, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	if err := store.FinishPromotionRepairPatch(save, claim, result, proof.Changes); err != nil && !errors.Is(err, state.ErrConflict) {
		logCustomerFailure(s.log, "record repair patch validation", err)
	}
}

func (s *server) runRepairPatchSandbox(ctx context.Context, plan state.PromotionRepairPatchPlan, input api.PromotionRepairPatchRequest) (repairpatch.Result, error) {
	acct, err := s.store.AccountByID(ctx, plan.AccountID)
	if err != nil {
		return repairpatch.Result{}, err
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, plan.AppID, plan.AccountID)
	if err != nil || binding.BindingID != plan.BindingID || binding.InstallID != plan.InstallationID ||
		!strings.EqualFold(binding.RepoFullName, plan.Repository) || binding.ProductionBranch != plan.BaseBranch {
		return repairpatch.Result{FailureCode: "github_binding_changed"}, nil
	}
	failed, err := s.readRepairPatchSource(ctx, plan, plan.FailedCommit)
	if err != nil {
		return repairpatch.Result{}, err
	}
	var base []byte
	if plan.BaseCommit != plan.FailedCommit {
		base, err = s.readRepairPatchSource(ctx, plan, plan.BaseCommit)
		if err != nil {
			return repairpatch.Result{}, err
		}
	}
	var passing []byte
	if input.Propose {
		passing, err = s.readRepairPatchSource(ctx, plan, plan.PassingCommit)
		if err != nil {
			return repairpatch.Result{}, err
		}
	}
	id, err := s.sandboxAPI.AdmitRepair(ctx, acct)
	if err != nil {
		return repairpatch.Result{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		_, _ = s.sandboxAPI.Store.CloseSandbox(cleanup, acct.ID, id)
	}()
	token, err := s.sandboxAPI.WaitRepair(ctx, acct, id)
	if err != nil {
		return repairpatch.Result{}, err
	}
	fixture := input.Fixture
	if len(fixture) == 0 {
		fixture = json.RawMessage("{}")
	}
	return repairpatch.Validate(ctx, "https://api."+strings.TrimPrefix(s.platformHost(), "."), id, token,
		repairpatch.Input{Path: plan.Path, SourceRoot: plan.SourceRoot, FailedTree: plan.FailedTree, BaseTree: plan.BaseTree,
			PatchSHA256: plan.PatchSHA256, ExpectedHTTP: plan.ExpectedHTTP, Fixture: fixture, SameBase: len(base) == 0,
			PassingTree: plan.PassingTree}, input.Patch, failed, base, passing)
}

func (s *server) readRepairPatchSource(ctx context.Context, plan state.PromotionRepairPatchPlan, sha string) ([]byte, error) {
	stream, err := s.githubd.StreamSourceRef(ctx, plan.AccountID, plan.InstallationID, plan.Repository, sha, repairpatch.MaxArchiveBytes)
	if err != nil || stream == nil || stream.Body == nil {
		return nil, errors.New("repair source unavailable")
	}
	body, err := io.ReadAll(io.LimitReader(stream.Body, repairpatch.MaxArchiveBytes+1))
	closeErr := stream.Body.Close()
	if err != nil || closeErr != nil || len(body) == 0 || len(body) > repairpatch.MaxArchiveBytes ||
		stream.Stats == nil || stream.Stats.Truncated || stream.Stats.Err != nil ||
		stream.Stats.ResolvedCommitSHA != sha || stream.Stats.BytesStreamed != int64(len(body)) {
		return nil, errors.New("repair source does not match the pinned GitHub commit")
	}
	return body, nil
}
