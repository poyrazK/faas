package agentd

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A run about a pull request gets its text and diff as input files
// (ADR-20261027090010 amendment 2).

// pullRequestTimeout bounds how long a run waits for GitHub before it starts.
const pullRequestTimeout = 8 * time.Second

// PullRequests reads pull requests; githubdgrpc.Client implements it.
type PullRequests interface {
	GetPullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error)
}

// WithPullRequests lets runs about a pull request see what it changes.
func (a *Agentd) WithPullRequests(p PullRequests) *Agentd {
	a.pullRequests = p
	return a
}

// pullRequestFile is /input/pull_request.json.
type pullRequestFile struct {
	Repository  string `json:"repository"`
	Number      int64  `json:"number"`
	Title       string `json:"title"`
	Description string `json:"description"`
	BaseRef     string `json:"base_ref"`
	BaseSHA     string `json:"base_sha"`
	HeadSHA     string `json:"head_sha"`
	// Diff is "complete", "truncated" or "too_large"; the last has no
	// pull_request.diff.
	Diff string `json:"diff"`
	// CheckoutMatches: the run's repository is at HeadSHA, the commit the
	// diff leads to.
	CheckoutMatches bool `json:"checkout_matches"`
}

// addPullRequest gives req the pull request's files. The run goes on without
// them when GitHub does not answer: its checkout is still there, and its
// prompt says the files may be missing.
func (a *Agentd) addPullRequest(ctx context.Context, claim agentstore.Claim, req *agentrunproto.Request) {
	target := claim.GitHub
	if target == nil || a.pullRequests == nil {
		return
	}
	q := githubdgrpc.PullRequestDiffQuery{AccountID: claim.AccountID, InstallationID: target.InstallationID, Repository: target.Repository,
		Number: target.Number, MaxDiffBytes: api.AgentPullRequestDiffMaxBytes}
	if c := claim.Checkout; c != nil && strings.EqualFold(c.Repository, target.Repository) {
		q.HeadSHA = c.Commit
	}
	ctx, cancel := context.WithTimeout(ctx, pullRequestTimeout)
	defer cancel()
	pr, err := a.pullRequests.GetPullRequestDiff(ctx, q)
	if status.Code(err) == codes.NotFound {
		return // the target is an issue
	}
	if err != nil {
		a.log.Warn("agentd: read pull request", "run_id", claim.RunID, "err", err)
		return
	}
	file := pullRequestFile{Repository: target.Repository, Number: target.Number, Title: pr.Title, Description: pr.Body,
		BaseRef: pr.BaseRef, BaseSHA: pr.BaseSHA, HeadSHA: pr.HeadSHA, Diff: "complete",
		CheckoutMatches: q.HeadSHA != "" && q.HeadSHA == pr.HeadSHA}
	switch {
	case pr.TooLarge:
		file.Diff = "too_large"
	case pr.Truncated:
		file.Diff = "truncated"
	}
	body, err := json.Marshal(file)
	if err != nil {
		a.log.Warn("agentd: encode pull request", "run_id", claim.RunID, "err", err)
		return
	}
	with := *req
	with.Files = append(with.Files[:len(with.Files):len(with.Files)], agentrunproto.File{Path: agentharness.PullRequestFile, Content: body})
	if !pr.TooLarge {
		with.Files = append(with.Files, agentrunproto.File{Path: agentharness.PullRequestDiffFile, Content: pr.Diff})
	}
	if err := with.Validate(); err != nil {
		a.log.Warn("agentd: pull request does not fit the run's inputs", "run_id", claim.RunID, "err", err)
		return
	}
	*req = with
}
