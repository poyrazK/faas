package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// gitHubFilesPerPage is the most files GitHub lists of a commit at once.
const gitHubFilesPerPage = 100

// CommitFile is one file a commit changed. SHA names its content after the
// commit, or before it when the commit removed the file.
type CommitFile struct {
	Path         string `json:"filename"`
	PreviousPath string `json:"previous_filename"`
	Status       string `json:"status"`
	SHA          string `json:"sha"`
	Patch        string `json:"patch"`
}

// CommitChange is what a commit changed against its first parent.
type CommitChange struct {
	SHA     string
	Parents []string
	Files   []CommitFile
	// Truncated means the commit changed more files than were read.
	Truncated bool
}

// ReadCommitChange lists the files a commit changed, at most maxFiles
// (ADR-20270101150000).
func ReadCommitChange(ctx context.Context, client HTTPClient, token, repository, sha string, maxFiles int) (CommitChange, error) {
	if !api.ValidAgentRepository(repository) || !ci.ValidCommitSHA(sha) {
		return CommitChange{}, errors.New("githubd: invalid commit")
	}
	out := CommitChange{}
	for page := 1; ; page++ {
		var payload struct {
			SHA     string         `json:"sha"`
			Parents []gitHubObject `json:"parents"`
			Files   []CommitFile   `json:"files"`
		}
		path := fmt.Sprintf("/commits/%s?per_page=%d&page=%d", sha, gitHubFilesPerPage, page)
		if err := readRepository(ctx, client, token, repository, path, &payload); err != nil {
			return CommitChange{}, fmt.Errorf("githubd: read commit: %w", err)
		}
		if page == 1 {
			out.SHA = payload.SHA
			for _, p := range payload.Parents {
				out.Parents = append(out.Parents, p.SHA)
			}
		}
		out.Files = append(out.Files, payload.Files...)
		if len(out.Files) > maxFiles {
			out.Files, out.Truncated = out.Files[:maxFiles], true
			return out, nil
		}
		if len(payload.Files) < gitHubFilesPerPage {
			return out, nil
		}
	}
}

// readRepository reads one JSON answer below a repository. ErrCommitsNotFound
// means the object is gone or the installation cannot see the repository.
func readRepository(ctx context.Context, client HTTPClient, token, repository, path string, out any) error {
	return readRepositoryAs(ctx, client, token, repository, path, "", func(body io.Reader) error {
		if err := json.NewDecoder(body).Decode(out); err != nil {
			return fmt.Errorf("decode GitHub's answer: %w", err)
		}
		return nil
	})
}

func readRepositoryAs(ctx context.Context, client HTTPClient, token, repository, path, accept string, read func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, GitHubAPI+"/repos/"+repository+path, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	setGitHubHeaders(req, token)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return read(io.LimitReader(resp.Body, api.ReleaseNotesCompareMaxBytes))
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		return ErrCommitsNotFound
	}
	return fmt.Errorf("GitHub answered %d", resp.StatusCode)
}

func branchPath(branch string) string {
	return "/git/ref/heads/" + (&url.URL{Path: branch}).EscapedPath()
}
