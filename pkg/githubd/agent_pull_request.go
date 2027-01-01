package githubd

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"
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
	total, binary := 0, 0
	for _, f := range pr.Files {
		total += len(f.Content)
		if !f.Deleted && !utf8.Valid(f.Content) {
			binary++
		}
		parts := strings.Split(f.Path, "/")
		switch {
		case !fs.ValidPath(f.Path) || f.Path == "." || !utf8.ValidString(f.Path) || strings.ContainsAny(f.Path, "\x00\n\\") ||
			slices.ContainsFunc(parts, func(p string) bool { return strings.EqualFold(p, ".git") }):
			return status.Errorf(codes.InvalidArgument, "githubd: the change to %q has an invalid path", f.Path)
		case strings.EqualFold(parts[0], ".github") && (len(parts) == 1 || strings.EqualFold(parts[1], "workflows")):
			// A workflow on a branch of the repository runs with its secrets.
			return status.Errorf(codes.FailedPrecondition, "githubd: the run changed the GitHub Actions workflow %s; agent pull requests cannot", f.Path)
		case !f.Deleted && f.Mode != agentrunproto.ModeFile && f.Mode != agentrunproto.ModeExecutable && f.Mode != agentrunproto.ModeSymlink:
			return status.Errorf(codes.InvalidArgument, "githubd: the change to %q has an invalid mode", f.Path)
		}
	}
	if binary > api.AgentGitHubBinaryFilesMax {
		return status.Errorf(codes.FailedPrecondition, "githubd: the run changed %d binary files; an agent pull request can hold %d", binary, api.AgentGitHubBinaryFilesMax)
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
	base, err := g.pullRequestBase(ctx, t, pr.Base)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	if pr.Draft {
		if err := g.requireInBase(ctx, t.Commit, base); err != nil {
			return githubdgrpc.AgentResult{}, err
		}
	}
	if err := g.ensureAgentBranch(ctx, t.Commit, pr); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	var written gitHubPullRequest
	err = g.call(ctx, http.MethodPost, "/pulls", "opening the pull request", map[string]any{"title": pr.Title, "body": pr.Body,
		"head": pr.Branch, "base": base, "maintainer_can_modify": true, "draft": pr.Draft}, &written)
	if pr.Draft && refusedWith(err, http.StatusUnprocessableEntity) {
		// Never fall back to one that is ready for review.
		var refused refusedStatus
		errors.As(err, &refused)
		why := cmp.Or(refused.reason, "it gave no reason")
		if strings.Contains(strings.ToLower(why), "draft") {
			why += "; a private repository on GitHub's free plan cannot have drafts"
		}
		return githubdgrpc.AgentResult{}, status.Errorf(codes.FailedPrecondition, "githubd: GitHub refused the draft pull request (%s). "+
			"The changes are on the branch %s", why, pr.Branch)
	}
	if err == nil && written.Number <= 0 {
		err = status.Error(codes.Unknown, "githubd: GitHub's answer to the pull request was unreadable")
	}
	return githubdgrpc.AgentResult{ID: written.Number, URL: written.HTMLURL}, err
}

// pullRequestBase is the branch the changes are for: the target pull
// request's own branch, the branch the caller asked for, or the default one.
func (g agentGitHub) pullRequestBase(ctx context.Context, t githubdgrpc.AgentTarget, asked string) (string, error) {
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
	if asked != "" {
		return asked, nil
	}
	return g.defaultBranch(ctx)
}

func (g agentGitHub) defaultBranch(ctx context.Context) (string, error) {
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

// requireInBase refuses a commit that base does not hold: the pull request
// would also bring the commits between them, which nobody was shown.
func (g agentGitHub) requireInBase(ctx context.Context, commit, base string) error {
	in, err := g.inBranch(ctx, commit, base)
	switch {
	case refusedWith(err, http.StatusNotFound):
		return status.Errorf(codes.FailedPrecondition, "githubd: the repository has no branch %s that shares history with commit %s", base, commit)
	case err != nil:
		return err
	case !in:
		return status.Errorf(codes.FailedPrecondition, "githubd: commit %s is not in the branch %s, so the pull request would also bring its other commits; "+
			"merge that work first, or apply the change by hand", commit, base)
	}
	return nil
}

// inBranch reports whether the branch holds the commit.
func (g agentGitHub) inBranch(ctx context.Context, commit, branch string) (bool, error) {
	var compared struct {
		MergeBase gitHubObject `json:"merge_base_commit"`
	}
	// The changed files, with their patches, are on the first page only.
	err := g.call(ctx, http.MethodGet, "/compare/"+url.PathEscape(branch)+"..."+commit+"?per_page=1&page=2", "comparing the commit with its base", nil, &compared)
	return err == nil && strings.EqualFold(compared.MergeBase.SHA, commit), err
}

// AgentSetupSource is AgentSourceBlobs, and compares the commit with the
// repository's default branch.
func (c *httpAgentResults) AgentSetupSource(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, bool, error) {
	objects, err := c.AgentSourceBlobs(ctx, t, paths)
	if err != nil {
		return nil, false, err
	}
	g, err := c.open(ctx, t, "Contents read access")
	if err != nil {
		return nil, false, err
	}
	branch, err := g.defaultBranch(ctx)
	if err != nil {
		return nil, false, err
	}
	in, err := g.inBranch(ctx, t.Commit, branch)
	if refusedWith(err, http.StatusNotFound) { // no history in common
		return objects, false, nil
	}
	return objects, in, err
}

// AgentSourceBlobs lists only the directories the paths are in: a listing of
// the whole tree is cut off in a large repository.
func (c *httpAgentResults) AgentSourceBlobs(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
	g, err := c.open(ctx, t, "Contents read access")
	if err != nil {
		return nil, err
	}
	type entry struct{ Path, Type, SHA string }
	trees := map[string]map[string]entry{} // by object ID
	list := func(sha string) (map[string]entry, error) {
		if tree, ok := trees[sha]; ok {
			return tree, nil
		}
		var listed struct {
			Tree      []entry `json:"tree"`
			Truncated bool    `json:"truncated"`
		}
		if err := g.call(ctx, http.MethodGet, "/git/trees/"+sha, "listing the commit's files", nil, &listed); err != nil {
			return nil, err
		}
		if listed.Truncated {
			return nil, status.Error(codes.FailedPrecondition, "githubd: a directory of the commit has too many files to list")
		}
		tree := make(map[string]entry, len(listed.Tree))
		for _, e := range listed.Tree {
			tree[e.Path] = e
		}
		trees[sha] = tree
		return tree, nil
	}
	out := map[string]string{}
	for _, name := range paths {
		at, parts := t.Commit, strings.Split(name, "/")
		for i, part := range parts {
			tree, err := list(at)
			if err != nil {
				return nil, err
			}
			e, ok := tree[part]
			if !ok {
				break
			}
			if i == len(parts)-1 || e.Type != "tree" {
				out[name] = e.SHA
				break
			}
			at = e.SHA
		}
	}
	return out, nil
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
	tree, err := g.writeTree(ctx, parent.Tree, pr.Files)
	if err != nil {
		return err
	}
	var made gitHubObject
	if err := g.call(ctx, http.MethodPost, "/git/commits", "writing the commit",
		map[string]any{"message": pr.Title, "tree": tree.SHA, "parents": []string{commit}}, &made); err != nil {
		return err
	}
	return g.call(ctx, http.MethodPost, "/git/refs", "creating the branch", map[string]string{"ref": "refs/heads/" + pr.Branch, "sha": made.SHA}, &ref)
}

// writeTree applies the changes to base. A path that takes the place of a
// removed directory, or lies below a removed file, is written in a second
// tree, because one tree cannot hold both.
func (g agentGitHub) writeTree(ctx context.Context, base gitHubObject, files []githubdgrpc.AgentFileChange) (gitHubObject, error) {
	entries, err := g.treeEntries(ctx, files)
	if err != nil {
		return base, err
	}
	first, second := splitReplaced(files, entries)
	for _, part := range [][]map[string]any{first, second} {
		if len(part) == 0 {
			continue
		}
		var tree gitHubObject
		if err := g.call(ctx, http.MethodPost, "/git/trees", "writing the changed files", map[string]any{"base_tree": base.SHA, "tree": part}, &tree); err != nil {
			return base, err
		}
		base = tree
	}
	return base, nil
}

// splitReplaced moves the entries that conflict with a deletion to second.
func splitReplaced(files []githubdgrpc.AgentFileChange, entries []map[string]any) (first, second []map[string]any) {
	deleted, above := map[string]bool{}, map[string]bool{} // removed files, and the directories they were in
	for _, f := range files {
		if f.Deleted {
			deleted[f.Path] = true
			for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
				above[dir] = true
			}
		}
	}
	for i, f := range files {
		replaces := !f.Deleted && above[f.Path]
		for dir := path.Dir(f.Path); dir != "." && !f.Deleted; dir = path.Dir(dir) {
			replaces = replaces || deleted[dir]
		}
		if replaces {
			second = append(second, entries[i])
		} else {
			first = append(first, entries[i])
		}
	}
	return first, second
}

// treeEntries sends text inline and everything else as a blob: the trees API
// takes only UTF-8 content.
func (g agentGitHub) treeEntries(ctx context.Context, files []githubdgrpc.AgentFileChange) ([]map[string]any, error) {
	entries := make([]map[string]any, len(files))
	uploads, ctx := errgroup.WithContext(ctx)
	uploads.SetLimit(api.AgentGitHubBlobUploads)
	for i, f := range files {
		entry := map[string]any{"path": f.Path, "type": "blob", "mode": f.Mode}
		entries[i] = entry
		switch {
		case f.Deleted:
			entry["mode"], entry["sha"] = agentrunproto.ModeFile, nil
		case utf8.Valid(f.Content):
			entry["content"] = string(f.Content)
		default:
			uploads.Go(func() error {
				var blob gitHubObject
				err := g.call(ctx, http.MethodPost, "/git/blobs", fmt.Sprintf("writing %s", f.Path),
					map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(f.Content)}, &blob)
				entry["sha"] = blob.SHA
				return err
			})
		}
	}
	return entries, uploads.Wait()
}
