package githubd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

// Revert takes the changes of one commit out of a branch.
type Revert struct {
	Branch string
	// Head is the branch's commit the revert is made on.
	Head  string
	Files []githubdgrpc.AgentFileChange
}

var (
	// ErrAlreadyReverted means the branch has none of the commit's changes.
	ErrAlreadyReverted = errors.New("githubd: the branch no longer has this change")
	// ErrRevertBranch means the branch to revert on does not exist.
	ErrRevertBranch = errors.New("githubd: no such branch")
)

// RevertRefusedError says why a commit cannot be reverted by itself. Its
// text is for the person who asked.
type RevertRefusedError struct {
	Reason string
	// Conflicts are the files that were changed again after the commit.
	Conflicts []string
}

func (e *RevertRefusedError) Error() string { return "githubd: revert refused: " + e.Reason }

// treeFile is the version of a file in a commit; the zero value means none.
type treeFile struct{ mode, kind, sha string }

// BuildRevert reads what a pull request that undoes commit must contain
// (ADR-20270101150000). It restores a file only when the branch still holds
// the version the commit wrote, so it never drops somebody's later work.
func BuildRevert(ctx context.Context, client HTTPClient, token, repository, branch, commit string) (Revert, error) {
	change, err := ReadCommitChange(ctx, client, token, repository, commit, api.AgentRepositoryChangesMaxFiles)
	if err != nil {
		return Revert{}, err
	}
	switch {
	case change.Truncated:
		return Revert{}, &RevertRefusedError{Reason: fmt.Sprintf("the change touches more than %d files", api.AgentRepositoryChangesMaxFiles)}
	case len(change.Parents) == 0 || len(change.Files) == 0:
		return Revert{}, &RevertRefusedError{Reason: "the commit changes no files that can be put back"}
	}
	if branch == "" {
		var repo struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := readRepository(ctx, client, token, repository, "", &repo); err != nil {
			return Revert{}, fmt.Errorf("githubd: read repository: %w", err)
		}
		branch = repo.DefaultBranch
	}
	var ref struct {
		Object gitHubObject `json:"object"`
	}
	if err := readRepository(ctx, client, token, repository, branchPath(branch), &ref); err != nil {
		if errors.Is(err, ErrCommitsNotFound) {
			return Revert{}, ErrRevertBranch
		}
		return Revert{}, fmt.Errorf("githubd: read branch: %w", err)
	}
	if !ci.ValidCommitSHA(ref.Object.SHA) {
		return Revert{}, errors.New("githubd: the branch names an invalid commit")
	}
	out := Revert{Branch: branch, Head: ref.Object.SHA}
	out.Files, err = revertFiles(ctx, client, token, repository, change, ref.Object.SHA)
	return out, err
}

func revertFiles(ctx context.Context, client HTTPClient, token, repository string, change CommitChange, head string) ([]githubdgrpc.AgentFileChange, error) {
	wanted := map[string]bool{}
	for _, f := range change.Files {
		wanted[f.Path] = true
		if f.PreviousPath != "" {
			wanted[f.PreviousPath] = true
		}
	}
	trees := make([]map[string]treeFile, 3)
	reads, readCtx := errgroup.WithContext(ctx)
	for i, commit := range []string{change.Parents[0], change.SHA, head} {
		reads.Go(func() (err error) {
			trees[i], err = readTree(readCtx, client, token, repository, commit, wanted)
			return err
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	before, after, now := trees[0], trees[1], trees[2]
	var restore []string
	var conflicts []string
	for path := range wanted {
		switch {
		case before[path] == after[path], now[path] == before[path]: // untouched, or undone already
		case now[path] != after[path]:
			conflicts = append(conflicts, path)
		default:
			restore = append(restore, path)
		}
	}
	slices.Sort(restore)
	slices.Sort(conflicts)
	switch {
	case len(conflicts) > 0:
		return nil, &RevertRefusedError{Conflicts: conflicts, Reason: "later commits changed the same files: " + shortList(conflicts)}
	case len(restore) == 0:
		return nil, ErrAlreadyReverted
	}
	files := make([]githubdgrpc.AgentFileChange, len(restore))
	blobs, blobCtx := errgroup.WithContext(ctx)
	blobs.SetLimit(api.AgentGitHubBlobUploads)
	// A pull request holds a bounded change, so files past that size are not
	// kept in memory to be refused later.
	var kept atomic.Int64
	for i, path := range restore {
		old := before[path]
		if old == (treeFile{}) {
			files[i] = githubdgrpc.AgentFileChange{Path: path, Deleted: true}
			continue
		}
		if old.kind != "blob" {
			return nil, &RevertRefusedError{Reason: path + " is a submodule"}
		}
		blobs.Go(func() error {
			content, err := readBlob(blobCtx, client, token, repository, old.sha)
			if err != nil {
				return err
			}
			if kept.Add(int64(len(content))) > api.AgentRepositoryChangesMaxBytes {
				return &RevertRefusedError{Reason: fmt.Sprintf("the files to put back hold more than %d MB", api.AgentRepositoryChangesMaxBytes>>20)}
			}
			files[i] = githubdgrpc.AgentFileChange{Path: path, Mode: old.mode, Content: content}
			return nil
		})
	}
	return files, blobs.Wait()
}

// readTree finds the wanted files in a commit.
func readTree(ctx context.Context, client HTTPClient, token, repository, commit string, wanted map[string]bool) (map[string]treeFile, error) {
	var listed struct {
		Tree []struct {
			Path, Mode, Type, SHA string
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if err := readRepository(ctx, client, token, repository, "/git/trees/"+commit+"?recursive=1", &listed); err != nil {
		return nil, fmt.Errorf("githubd: list a commit's files: %w", err)
	}
	if listed.Truncated {
		return nil, &RevertRefusedError{Reason: "the repository has too many files to compare"}
	}
	out := map[string]treeFile{}
	for _, e := range listed.Tree {
		if wanted[e.Path] && e.Type != "tree" {
			out[e.Path] = treeFile{mode: e.Mode, kind: e.Type, sha: e.SHA}
		}
	}
	return out, nil
}

func readBlob(ctx context.Context, client HTTPClient, token, repository, sha string) ([]byte, error) {
	var content []byte
	err := readRepositoryAs(ctx, client, token, repository, "/git/blobs/"+sha, "application/vnd.github.raw+json", func(body io.Reader) (err error) {
		content, err = io.ReadAll(io.LimitReader(body, api.AgentRepositoryChangesMaxBytes+1))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("githubd: read a file's earlier version: %w", err)
	}
	if len(content) > api.AgentRepositoryChangesMaxBytes {
		return nil, &RevertRefusedError{Reason: "one of the files is too large"}
	}
	return content, nil
}

// shortList names the first few paths.
func shortList(paths []string) string {
	const most = 5
	if len(paths) <= most {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:most], ", "), len(paths)-most)
}

// RevertCommit is BuildRevert with the daemon's HTTP client.
func RevertCommit(ctx context.Context, token, repository, branch, commit string) (Revert, error) {
	return BuildRevert(ctx, NewHTTPClient(), token, repository, branch, commit)
}
