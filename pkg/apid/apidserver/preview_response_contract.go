package apidserver

import (
	"context"
	"errors"
	"strings"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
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
