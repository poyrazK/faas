package githubd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// A pull request's diff for an agent run (ADR-20261027090010 amendment 2).
// The run's checkout is one commit with no history, so without this an agent
// cannot see what the pull request changes.

// pullRequestJSONMaxBytes bounds the pull request object githubd decodes.
const pullRequestJSONMaxBytes = 1 << 20

// PullRequestDiffClient reads a pull request with an installation's token.
type PullRequestDiffClient interface {
	PullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error)
}

type httpPullRequestDiffs struct {
	tokens *TokenCache
	client HTTPClient
}

// NewHTTPPullRequestDiffs reads pull requests from GitHub.
func NewHTTPPullRequestDiffs(tokens *TokenCache, client HTTPClient) PullRequestDiffClient {
	if client == nil {
		client = NewHTTPClient()
	}
	return &httpPullRequestDiffs{tokens: tokens, client: client}
}

var _ githubdgrpc.PullRequestDiffService = (*RealService)(nil)

// GetPullRequestDiff reads a pull request the account's installation can see.
func (s *RealService) GetPullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	if s.PullRequestDiffs == nil {
		return githubdgrpc.PullRequestDiff{}, status.Error(codes.Unimplemented, "githubd: pull request diffs are not configured")
	}
	if q.AccountID == "" || q.InstallationID <= 0 || !validCIPullRequestInput(q.Repository, q.Number) ||
		q.HeadSHA != "" && !ci.ValidCommitSHA(q.HeadSHA) || q.MaxDiffBytes < 1 || q.MaxDiffBytes > api.AgentPullRequestDiffMaxBytes {
		return githubdgrpc.PullRequestDiff{}, api.ErrValidation("A pull request diff requires account, installation, repository, number and an exact commit SHA.")
	}
	inst, err := s.installForAccount(ctx, q.AccountID, q.InstallationID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (inst.AccountID != q.AccountID || inst.InstallationID != q.InstallationID) {
		return githubdgrpc.PullRequestDiff{}, api.ErrGitHubInstallNotFound()
	}
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, fmt.Errorf("githubd: pull request diff: resolve install: %w", err)
	}
	return s.PullRequestDiffs.PullRequestDiff(ctx, q)
}

func (c *httpPullRequestDiffs) PullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	token, err := c.tokens.Token(ctx, q.InstallationID)
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, fmt.Errorf("githubd: pull request diff: mint token: %w", err)
	}
	raw, _, err := c.get(ctx, token, fmt.Sprintf("/repos/%s/pulls/%d", q.Repository, q.Number), "", pullRequestJSONMaxBytes)
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, err
	}
	type ref struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	}
	var pr struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Base  ref    `json:"base"`
		Head  ref    `json:"head"`
	}
	if err := json.Unmarshal(raw, &pr); err != nil {
		return githubdgrpc.PullRequestDiff{}, api.ErrSourceRefUnavailable("GitHub returned an unreadable pull request.")
	}
	head := pr.Head.SHA
	if q.HeadSHA != "" && q.HeadSHA != head {
		// Another commit's diff would be presented as the pull request's.
		ours, err := c.hasCommit(ctx, token, q)
		if err != nil {
			return githubdgrpc.PullRequestDiff{}, err
		}
		if ours {
			head = q.HeadSHA
		}
	}
	if !ci.ValidCommitSHA(pr.Base.SHA) || !ci.ValidCommitSHA(head) {
		return githubdgrpc.PullRequestDiff{}, api.ErrSourceRefUnavailable("GitHub returned an unreadable pull request.")
	}
	out := githubdgrpc.PullRequestDiff{Title: truncateUTF8(pr.Title, api.GitHubEventTitleMaxBytes),
		Body: truncateUTF8(pr.Body, api.AgentPullRequestBodyMaxBytes), BaseRef: pr.Base.Ref, BaseSHA: pr.Base.SHA, HeadSHA: head}
	// Three dots compare from the merge base, as the pull request page does.
	// The commit is the run's own: the pull request may have moved on.
	diff, truncated, err := c.get(ctx, token, fmt.Sprintf("/repos/%s/compare/%s...%s", q.Repository, pr.Base.SHA, head),
		"application/vnd.github.diff", q.MaxDiffBytes)
	if errors.Is(err, errGitHubDiffTooLarge) {
		out.TooLarge = true
		return out, nil
	}
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, err
	}
	if truncated {
		diff = diff[:bytes.LastIndexByte(diff, '\n')+1]
	}
	out.Diff, out.Truncated = diff, truncated
	return out, nil
}

// GitHub lists at most 250 commits of a pull request.
const (
	pullRequestCommitsPerPage   = 100
	pullRequestCommitPages      = 3
	pullRequestCommitsPageBytes = 4 << 20
)

// hasCommit reports whether q.HeadSHA is one of the pull request's commits.
func (c *httpPullRequestDiffs) hasCommit(ctx context.Context, token string, q githubdgrpc.PullRequestDiffQuery) (bool, error) {
	for page := 1; page <= pullRequestCommitPages; page++ {
		raw, _, err := c.get(ctx, token, fmt.Sprintf("/repos/%s/pulls/%d/commits?per_page=%d&page=%d",
			q.Repository, q.Number, pullRequestCommitsPerPage, page), "", pullRequestCommitsPageBytes)
		if err != nil {
			return false, err
		}
		var commits []struct {
			SHA string `json:"sha"`
		}
		if err := json.Unmarshal(raw, &commits); err != nil {
			return false, api.ErrSourceRefUnavailable("GitHub returned an unreadable list of the pull request's commits.")
		}
		for _, commit := range commits {
			if commit.SHA == q.HeadSHA {
				return true, nil
			}
		}
		if len(commits) < pullRequestCommitsPerPage {
			break
		}
	}
	return false, nil
}

// errGitHubDiffTooLarge is GitHub refusing to build a diff (HTTP 406).
var errGitHubDiffTooLarge = errors.New("githubd: GitHub refused the diff as too large")

// get reads at most limit bytes and reports whether there were more.
func (c *httpPullRequestDiffs) get(ctx context.Context, token, path, accept string, limit int64) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(GitHubAPI, "/")+path, nil)
	if err != nil {
		return nil, false, fmt.Errorf("githubd: pull request diff: %w", err)
	}
	setGitHubHeaders(req, token)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("githubd: pull request diff: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotAcceptable:
		return nil, false, errGitHubDiffTooLarge
	case http.StatusNotFound:
		return nil, false, status.Error(codes.NotFound, "githubd: GitHub has no such pull request or commit")
	default:
		return nil, false, api.ErrSourceRefUnavailable(fmt.Sprintf("GitHub answered HTTP %d for the pull request.", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("githubd: pull request diff: read: %w", err)
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}
