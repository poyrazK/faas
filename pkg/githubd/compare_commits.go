package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// ErrCommitsNotFound means GitHub has no such comparison for this
// installation: a commit is gone, or the repository is not shared with it.
var ErrCommitsNotFound = errors.New("githubd: commits not found")

// ComparedCommit is one commit of a comparison. Author is a login or the
// commit's author name; email addresses are never read.
type ComparedCommit struct {
	SHA     string
	Message string
	Author  string
	// Parents are the commits it was made on; the first is the branch it was
	// merged into.
	Parents []string
}

// CommitComparison is what head has that base does not.
type CommitComparison struct {
	// Total counts all of them; Commits holds the newest, oldest first.
	Total   int
	Commits []ComparedCommit
	// Behind counts the commits base has and head does not.
	Behind int
}

// CompareCommits lists the commits between two exact commits (ADR-20261225190000).
// Without paging parameters GitHub answers the newest 250 commits.
func CompareCommits(ctx context.Context, client HTTPClient, token, repository, base, head string) (CommitComparison, error) {
	if !api.ValidAgentRepository(repository) || !ci.ValidCommitSHA(base) || !ci.ValidCommitSHA(head) {
		return CommitComparison{}, fmt.Errorf("githubd: invalid commit comparison")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/compare/%s...%s", GitHubAPI, repository, base, head), nil)
	if err != nil {
		return CommitComparison{}, fmt.Errorf("githubd: compare commits: %w", err)
	}
	setGitHubHeaders(req, token)
	resp, err := client.Do(req)
	if err != nil {
		return CommitComparison{}, fmt.Errorf("githubd: compare commits: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return CommitComparison{}, ErrCommitsNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return CommitComparison{}, fmt.Errorf("githubd: compare commits: GitHub answered %d", resp.StatusCode)
	}
	var payload struct {
		Total   int `json:"total_commits"`
		Behind  int `json:"behind_by"`
		Commits []struct {
			SHA     string         `json:"sha"`
			Parents []gitHubObject `json:"parents"`
			Commit  struct {
				Message string `json:"message"`
				Author  struct {
					Name string `json:"name"`
				} `json:"author"`
			} `json:"commit"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"commits"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, api.ReleaseNotesCompareMaxBytes)).Decode(&payload); err != nil {
		return CommitComparison{}, fmt.Errorf("githubd: decode commit comparison: %w", err)
	}
	out := CommitComparison{Total: payload.Total, Behind: payload.Behind}
	for _, c := range payload.Commits {
		if !ci.ValidCommitSHA(c.SHA) {
			return CommitComparison{}, fmt.Errorf("githubd: commit comparison names an invalid commit")
		}
		commit := ComparedCommit{SHA: c.SHA, Message: c.Commit.Message, Author: c.Commit.Author.Name}
		if c.Author != nil && c.Author.Login != "" {
			commit.Author = c.Author.Login
		}
		for _, parent := range c.Parents {
			commit.Parents = append(commit.Parents, parent.SHA)
		}
		out.Commits = append(out.Commits, commit)
	}
	return out, nil
}
