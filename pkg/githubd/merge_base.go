package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// MergeBaseClient finds the merge base of two commits. Unlike
// CIChangedFilesClient it answers for a comparison of any size, because it
// says nothing about the changed files.
type MergeBaseClient interface {
	MergeBase(ctx context.Context, installation int64, repository, base, head string) (string, error)
}

// GetMergeBase implements githubdgrpc.MergeBaseService.
func (s *RealService) GetMergeBase(ctx context.Context, account string, installation int64, repository, base, head string) (string, error) {
	if account == "" || installation <= 0 || !validCIComparison(repository, base, head) {
		return "", api.ErrValidation("A merge base requires account, installation, repository and exact commit SHAs.")
	}
	inst, err := s.installForAccount(ctx, account, installation)
	if errors.Is(err, state.ErrNotFound) || err == nil && (inst.AccountID != account || inst.InstallationID != installation) {
		return "", api.ErrGitHubInstallNotFound()
	}
	client, ok := s.CIChanges.(MergeBaseClient)
	if err != nil || !ok {
		return "", api.ErrSourceRefUnavailable("The merge base is unavailable.")
	}
	return client.MergeBase(ctx, installation, repository, base, head)
}

// GetMergeBase forwards the lookup; see StreamPublicSourceRef.
func (s *RecoveryService) GetMergeBase(ctx context.Context, account string, installation int64, repository, base, head string) (string, error) {
	service, ok := s.Service.(githubdgrpc.MergeBaseService)
	if !ok {
		return "", status.Error(codes.Unimplemented, "githubd: merge base lookup is not configured")
	}
	return service.GetMergeBase(ctx, account, installation, repository, base, head)
}

// MergeBase asks for the comparison's second page: GitHub lists the changed
// files, with their patches, on the first one only.
func (c *httpCIChangedFiles) MergeBase(ctx context.Context, installation int64, repository, base, head string) (string, error) {
	unavailable := api.ErrSourceRefUnavailable("The merge base is unavailable.")
	if c.tokens == nil || installation <= 0 || !validCIComparison(repository, base, head) {
		return "", unavailable
	}
	token, err := c.tokens.Token(ctx, installation)
	if err != nil {
		return "", unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/compare/%s...%s?per_page=1&page=2", GitHubAPI, repository, base, head), nil)
	if err != nil {
		return "", unavailable
	}
	setGitHubHeaders(req, token)
	resp, err := c.client.Do(req)
	if err != nil || resp == nil || resp.Body == nil {
		return "", unavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		// The commits are gone, or share no history.
		return "", api.ErrValidation("The commits have no merge base.")
	}
	var payload struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, api.CIAutomationCompareMaxBytes)).Decode(&payload) != nil ||
		!ci.ValidCommitSHA(payload.MergeBase.SHA) {
		return "", unavailable
	}
	return payload.MergeBase.SHA, nil
}
