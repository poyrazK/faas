package apidserver

import (
	"context"
	"errors"
	"strings"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/verifycontract"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// githubd stores the contract before enqueue. Check its opt-in first to keep
// the normal preview path from rereading the archive. A prior app contract
// alone cannot opt in a new commit.
func (g *githubdBridge) previewResponseContract(ctx context.Context, app state.App, req *githubdpb.EnqueueBuildRequest) (string, error) {
	if app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 || req.DeliveryId == "" || !api.ValidSourceConfigurationCommit(req.CommitSha) {
		return "", nil
	}
	contracts, ok := g.store.(state.VerificationContractStore)
	if !ok {
		return "", nil
	}
	if digest, enrolled, err := g.enrolledPreviewResponseContract(ctx, contracts, app, req); enrolled || err != nil {
		return digest, err
	}
	stored, err := contracts.AppVerificationContract(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", status.Error(codes.Unavailable, "Could not read the preview verification contract.")
	}
	contract, err := verifycontract.ParseJSON(stored.Contract)
	if err != nil {
		return "", status.Error(codes.Unavailable, "Could not validate the stored preview verification contract.")
	}
	if contract.PreviewResponseCheck == "" {
		return "", nil
	}
	reader, ok := g.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return "", status.Error(codes.Unavailable, "Could not read the preview environment.")
	}
	env, err := state.PRPreviewWorkloadEnvironment(ctx, reader, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", status.Error(codes.Unavailable, "Could not read the preview environment.")
	}
	set := env.Set
	member := env.Member(app.ID)
	if set.Closed || set.CommitSHA != req.CommitSha || set.PRNumber != int(req.PullRequestNumber) ||
		member == nil || member.Slug != app.Slug || member.PreviewOfSlug != app.PreviewOfSlug ||
		app.PreviewPrState != state.PreviewPrStateOpen || !strings.EqualFold(set.RepoFullName, req.RepoFullName) {
		return "", status.Error(codes.Aborted, "The pull request preview head changed.")
	}
	if set.BranchFallback != "" {
		return "", nil
	}
	raw, _, exists, err := readSourceRefArchiveFile(req.SourcePath, app.RootDir, []string{verifycontract.FileName},
		verifycontract.MaxContractBytes, "verification contract", true)
	if err != nil {
		return "", status.Error(codes.InvalidArgument, "Could not read gregale.verify.yaml from the pull request head.")
	}
	if !exists {
		return "", nil
	}
	committed, err := verifycontract.ParseYAML(raw)
	if err != nil {
		return "", status.Error(codes.InvalidArgument, "Invalid gregale.verify.yaml in the pull request head.")
	}
	if committed.PreviewResponseCheck == "" {
		return "", nil
	}
	_, digest, err := committed.Canonical()
	if err != nil {
		return "", status.Error(codes.InvalidArgument, "Invalid gregale.verify.yaml in the pull request head.")
	}
	if digest != stored.SHA256 {
		return "", status.Error(codes.Aborted, "The preview verification contract changed during build admission.")
	}
	return digest, nil
}

// The owner authorized this GET for the private PR. Pin it through the same
// deployment contract path as a repository-provided native preview check.
func (g *githubdBridge) enrolledPreviewResponseContract(ctx context.Context, contracts state.VerificationContractStore, app state.App, req *githubdpb.EnqueueBuildRequest) (string, bool, error) {
	enrollments, ok := g.store.(state.FirstGitPreviewAutomationStore)
	if !ok || app.Visibility != api.AppVisibilityInternal || app.ProjectID != "" ||
		g.previewVerificationAllowed == nil || !g.previewVerificationAllowed(ctx, app) {
		return "", false, nil
	}
	reader, ok := g.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return "", false, nil
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, status.Error(codes.Unavailable, "Could not read the preview environment.")
	}
	set := env.Set
	// The preview set already records the installation that reserved this PR.
	// The request's GitHub branch provenance belongs to production pushes.
	scope := githubscope.WithAccount(ctx, app.AccountID)
	targets, err := enrollments.FirstGitPreviewEnrollments(scope, set.InstallationID, set.RepoFullName, set.PRNumber)
	if err != nil {
		return "", false, status.Error(codes.Unavailable, "Could not read the PR preview enrollment.")
	}
	var checkPath string
	for _, target := range targets {
		if target.PreviewID == app.ID && target.AccountID == app.AccountID {
			checkPath = target.CheckPath
			break
		}
	}
	if checkPath == "" {
		repositories, err := enrollments.FirstGitPreviewRepositories(scope, set.InstallationID, set.RepoFullName)
		if err != nil {
			return "", false, status.Error(codes.Unavailable, "Could not read the repository preview enrollment.")
		}
		for _, repo := range repositories {
			parent, err := g.store.AppByID(ctx, repo.ParentID)
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			if err != nil {
				return "", false, status.Error(codes.Unavailable, "Could not read the private preview parent.")
			}
			if parent.Slug == app.PreviewOfSlug && parent.OrgID == app.OrgID && repo.SourceRoot == app.RootDir {
				checkPath = repo.CheckPath
				break
			}
		}
	}
	if checkPath == "" {
		return "", false, nil
	}
	member := env.Member(app.ID)
	if set.Closed || set.CommitSHA != req.CommitSha || set.PRNumber != int(req.PullRequestNumber) ||
		member == nil || member.Slug != app.Slug || member.PreviewOfSlug != app.PreviewOfSlug ||
		app.PreviewPrState != state.PreviewPrStateOpen || !strings.EqualFold(set.RepoFullName, req.RepoFullName) {
		return "", true, status.Error(codes.Aborted, "The pull request preview head changed.")
	}
	const name = "preview-ready"
	contract := verifycontract.Contract{Version: verifycontract.Version, PreviewResponseCheck: name, Checks: []verifycontract.Check{
		{Name: name, HTTP: &verifycontract.HTTPCheck{Method: "GET", Path: checkPath}},
	}}
	canonical, digest, err := contract.Canonical()
	if err != nil {
		return "", true, status.Error(codes.InvalidArgument, "The approved preview verification path is invalid.")
	}
	stored, err := contracts.AppVerificationContract(ctx, app.ID)
	if err == nil && stored.SHA256 == digest {
		return digest, true, nil
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return "", true, status.Error(codes.Unavailable, "Could not read the preview verification contract.")
	}
	if _, err := contracts.PutAppVerificationContract(ctx, state.VerificationContract{
		AppID: app.ID, AccountID: app.AccountID, Contract: canonical, SHA256: digest, CheckCount: 1,
	}, nil); err != nil {
		return "", true, status.Error(codes.Unavailable, "Could not store the approved preview verification contract.")
	}
	return digest, true, nil
}
