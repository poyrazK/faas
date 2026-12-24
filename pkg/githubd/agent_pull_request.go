package githubd

import (
	"context"
	"encoding/base64"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

// A pull request with an agent run's changes (ADR-20261224190100). It is
// built from Git objects on a branch of its own; githubd never moves a
// branch that exists.

// agentBranchPrefix starts every branch agent runs create. A pull request
// from such a branch does not get another one on top, so an agent that is
// started by pull requests cannot start itself for ever.
const agentBranchPrefix = "gregale/agent/"

var agentBranch = regexp.MustCompile(`^gregale/agent/[a-z0-9-]{1,120}$`)

func validAgentPullRequest(t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) error {
	if !ci.ValidCommitSHA(t.Commit) || !agentBranch.MatchString(pr.Branch) || strings.TrimSpace(pr.Title) == "" ||
		len(pr.Title) > api.AgentGitHubTitleMaxBytes || len(pr.Body) > issueCommentBodyMaxBytes ||
		len(pr.Files) == 0 || len(pr.Files) > api.AgentRepositoryChangesMaxFiles {
		return status.Error(codes.InvalidArgument, "githubd: an agent pull request needs a commit, a branch, a title and changed files")
	}
	total := 0
	for _, f := range pr.Files {
		total += len(f.Content)
		parts := strings.Split(f.Path, "/")
		switch {
		case !fs.ValidPath(f.Path) || f.Path == "." || !utf8.ValidString(f.Path) || strings.ContainsAny(f.Path, "\x00\n\\") ||
			slices.ContainsFunc(parts, func(p string) bool { return strings.EqualFold(p, ".git") }):
			return status.Errorf(codes.InvalidArgument, "githubd: the change to %q has an invalid path", f.Path)
		case len(parts) > 2 && strings.EqualFold(parts[0], ".github") && strings.EqualFold(parts[1], "workflows"):
			// A workflow on a branch of the repository runs with its secrets.
			return status.Errorf(codes.FailedPrecondition, "githubd: the run changed the GitHub Actions workflow %s; agent pull requests cannot", f.Path)
		case !f.Deleted && f.Mode != agentrunproto.ModeFile && f.Mode != agentrunproto.ModeExecutable && f.Mode != agentrunproto.ModeSymlink:
			return status.Errorf(codes.InvalidArgument, "githubd: the change to %q has an invalid mode", f.Path)
		}
	}
	if total > api.AgentRepositoryChangesMaxBytes {
		return status.Errorf(codes.InvalidArgument, "githubd: the changes hold %d bytes; at most %d", total, api.AgentRepositoryChangesMaxBytes)
	}
	return nil
}

type gitHubObject struct {
	SHA string `json:"sha"`
}

type gitHubPullRequest struct {
	Number  int64  `json:"number"`
	HTMLURL string `json:"html_url"`
}

func (c *httpAgentResults) OpenAgentPullRequest(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	g, err := c.open(ctx, t, "Contents and Pull requests write access")
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	owner, _, _ := strings.Cut(t.Repository, "/")
	var opened []gitHubPullRequest
	query := url.Values{"head": {owner + ":" + pr.Branch}, "state": {"all"}, "per_page": {"1"}}
	if err := g.call(ctx, http.MethodGet, "/pulls?"+query.Encode(), "looking for the pull request", nil, &opened); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	if len(opened) > 0 {
		return githubdgrpc.AgentResult{ID: opened[0].Number, URL: opened[0].HTMLURL}, nil
	}
	base, err := g.pullRequestBase(ctx, t)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	if err := g.ensureAgentBranch(ctx, t.Commit, pr); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	var written gitHubPullRequest
	err = g.call(ctx, http.MethodPost, "/pulls", "opening the pull request", map[string]any{"title": pr.Title, "body": pr.Body,
		"head": pr.Branch, "base": base, "maintainer_can_modify": true}, &written)
	if err == nil && written.Number <= 0 {
		err = status.Error(codes.Unknown, "githubd: GitHub's answer to the pull request was unreadable")
	}
	return githubdgrpc.AgentResult{ID: written.Number, URL: written.HTMLURL}, err
}

// pullRequestBase is the branch the changes are for: the target pull
// request's own branch, or the default branch.
func (g agentGitHub) pullRequestBase(ctx context.Context, t githubdgrpc.AgentTarget) (string, error) {
	if t.Number > 0 {
		pr, err := g.pullRequest(ctx, t.Number)
		switch {
		case refusedWith(err, http.StatusNotFound): // an issue
		case err != nil:
			return "", err
		case pr.State != "open":
			return "", status.Errorf(codes.FailedPrecondition, "githubd: pull request #%d is closed", t.Number)
		case pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, t.Repository):
			// Its code would run in this repository's CI, with its secrets.
			return "", status.Errorf(codes.FailedPrecondition, "githubd: pull request #%d comes from a fork; an agent cannot add to it", t.Number)
		case strings.HasPrefix(pr.Head.Ref, agentBranchPrefix):
			return "", status.Errorf(codes.FailedPrecondition, "githubd: pull request #%d was opened by an agent; another one is not added to it", t.Number)
		default:
			return pr.Head.Ref, nil
		}
	}
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.call(ctx, http.MethodGet, "", "reading the repository", nil, &repo); err != nil {
		return "", err
	}
	if repo.DefaultBranch == "" {
		return "", status.Error(codes.FailedPrecondition, "githubd: the repository has no default branch")
	}
	return repo.DefaultBranch, nil
}

// ensureAgentBranch commits the changes on top of commit and points the new
// branch at it. The branch is named for the run, so one that exists holds
// this commit already.
func (g agentGitHub) ensureAgentBranch(ctx context.Context, commit string, pr githubdgrpc.AgentPullRequest) error {
	var ref struct {
		Object gitHubObject `json:"object"`
	}
	err := g.call(ctx, http.MethodGet, "/git/ref/heads/"+pr.Branch, "looking for the branch", nil, &ref)
	if err == nil {
		return nil
	}
	if !refusedWith(err, http.StatusNotFound) {
		return err
	}
	var parent struct {
		Tree gitHubObject `json:"tree"`
	}
	if err := g.call(ctx, http.MethodGet, "/git/commits/"+commit, "reading the run's commit", nil, &parent); err != nil {
		return err
	}
	entries, err := g.treeEntries(ctx, pr.Files)
	if err != nil {
		return err
	}
	var tree, made gitHubObject
	if err := g.call(ctx, http.MethodPost, "/git/trees", "writing the changed files", map[string]any{"base_tree": parent.Tree.SHA, "tree": entries}, &tree); err != nil {
		return err
	}
	if err := g.call(ctx, http.MethodPost, "/git/commits", "writing the commit",
		map[string]any{"message": pr.Title, "tree": tree.SHA, "parents": []string{commit}}, &made); err != nil {
		return err
	}
	return g.call(ctx, http.MethodPost, "/git/refs", "creating the branch", map[string]string{"ref": "refs/heads/" + pr.Branch, "sha": made.SHA}, &ref)
}

// treeEntries sends text inline and everything else as a blob: the trees API
// takes only UTF-8 content.
func (g agentGitHub) treeEntries(ctx context.Context, files []githubdgrpc.AgentFileChange) ([]map[string]any, error) {
	entries := make([]map[string]any, 0, len(files))
	for _, f := range files {
		entry := map[string]any{"path": f.Path, "type": "blob", "mode": f.Mode}
		switch {
		case f.Deleted:
			entry["mode"], entry["sha"] = agentrunproto.ModeFile, nil
		case utf8.Valid(f.Content):
			entry["content"] = string(f.Content)
		default:
			var blob gitHubObject
			if err := g.call(ctx, http.MethodPost, "/git/blobs", fmt.Sprintf("writing %s", f.Path),
				map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(f.Content)}, &blob); err != nil {
				return nil, err
			}
			entry["sha"] = blob.SHA
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
