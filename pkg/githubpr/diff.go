// Package githubpr reads what a pull request changes, for an agent run about
// it (ADR-20261027090010 amendment 2) and for a test case saved from one
// (ADR-20261223120000 §10). The run's checkout is one commit with no history,
// so without this an agent cannot see the change.
package githubpr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// ErrNotFound means GitHub has no such pull request or commit, or does not
// show it to the caller.
var ErrNotFound = errors.New("GitHub has no such pull request or commit")

// errDiffTooLarge is GitHub refusing to build a diff (HTTP 406).
var errDiffTooLarge = errors.New("GitHub refused the diff as too large")

// Query names a pull request and the commit to compare with its base branch.
// The pull request's current head is used when HeadSHA is empty or not one of
// its commits; the answer says which was. With Exact, HeadSHA is used as it is:
// a test case keeps the commit it was saved with, and after a force push
// GitHub no longer lists that commit under the pull request.
type Query struct {
	Repository   string
	Number       int64
	HeadSHA      string
	Exact        bool
	MaxDiffBytes int64
}

// Diff is a pull request's text and its diff at HeadSHA. TooLarge means
// GitHub refused to build the diff.
type Diff struct {
	Title, Body               string
	BaseRef, BaseSHA, HeadSHA string
	Diff                      []byte
	Truncated, TooLarge       bool
}

// inputFile is /input/pull_request.json.
type inputFile struct {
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

// InputFile is the content of the run's pull_request.json. checkout is the
// commit of the run's repository, empty when it has none or another one.
func (d Diff) InputFile(repository string, number int64, checkout string) ([]byte, error) {
	file := inputFile{Repository: repository, Number: number, Title: d.Title, Description: d.Body,
		BaseRef: d.BaseRef, BaseSHA: d.BaseSHA, HeadSHA: d.HeadSHA, Diff: "complete",
		CheckoutMatches: checkout != "" && checkout == d.HeadSHA}
	switch {
	case d.TooLarge:
		file.Diff = "too_large"
	case d.Truncated:
		file.Diff = "truncated"
	}
	return json.Marshal(file)
}

// Client reads pull requests from GitHub's API. Header sets the headers of
// each request, the credential included.
type Client struct {
	HTTP interface {
		Do(*http.Request) (*http.Response, error)
	}
	API    string
	Header func(*http.Request)
}

// jsonMaxBytes bounds the pull request object that is decoded.
const jsonMaxBytes = 1 << 20

// Read returns the pull request's text and diff.
func (c Client) Read(ctx context.Context, q Query) (Diff, error) {
	raw, _, err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", q.Repository, q.Number), "", jsonMaxBytes)
	if err != nil {
		return Diff{}, err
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
		return Diff{}, api.ErrSourceRefUnavailable("GitHub returned an unreadable pull request.")
	}
	head := pr.Head.SHA
	switch {
	case q.HeadSHA == "" || q.HeadSHA == head:
	case q.Exact:
		head = q.HeadSHA
	default:
		// Another commit's diff would be presented as the pull request's.
		ours, err := c.HasCommit(ctx, q)
		if err != nil {
			return Diff{}, err
		}
		if ours {
			head = q.HeadSHA
		}
	}
	if !ci.ValidCommitSHA(pr.Base.SHA) || !ci.ValidCommitSHA(head) {
		return Diff{}, api.ErrSourceRefUnavailable("GitHub returned an unreadable pull request.")
	}
	out := Diff{Title: truncateUTF8(pr.Title, api.GitHubEventTitleMaxBytes),
		Body: truncateUTF8(pr.Body, api.AgentPullRequestBodyMaxBytes), BaseRef: pr.Base.Ref, BaseSHA: pr.Base.SHA, HeadSHA: head}
	// Three dots compare from the merge base, as the pull request page does.
	// The commit is the run's own: the pull request may have moved on.
	diff, truncated, err := c.get(ctx, fmt.Sprintf("/repos/%s/compare/%s...%s", q.Repository, pr.Base.SHA, head),
		"application/vnd.github.diff", q.MaxDiffBytes)
	if errors.Is(err, errDiffTooLarge) {
		out.TooLarge = true
		return out, nil
	}
	if err != nil {
		return Diff{}, err
	}
	if truncated {
		diff = diff[:bytes.LastIndexByte(diff, '\n')+1]
	}
	out.Diff, out.Truncated = diff, truncated
	return out, nil
}

// IsPullRequest reports whether number is a pull request, and not an issue:
// the two share their numbers.
func (c Client) IsPullRequest(ctx context.Context, repository string, number int64) (bool, error) {
	raw, _, err := c.get(ctx, fmt.Sprintf("/repos/%s/issues/%d", repository, number), "", jsonMaxBytes)
	if err != nil {
		return false, err
	}
	var issue struct {
		PullRequest *struct{} `json:"pull_request"`
	}
	if err := json.Unmarshal(raw, &issue); err != nil {
		return false, api.ErrSourceRefUnavailable("GitHub returned an unreadable issue.")
	}
	return issue.PullRequest != nil, nil
}

// GitHub lists at most 250 commits of a pull request.
const (
	pullRequestCommitsPerPage   = 100
	pullRequestCommitPages      = 3
	pullRequestCommitsPageBytes = 4 << 20
)

// HasCommit reports whether q.HeadSHA is one of the pull request's commits.
func (c Client) HasCommit(ctx context.Context, q Query) (bool, error) {
	for page := 1; page <= pullRequestCommitPages; page++ {
		raw, _, err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/commits?per_page=%d&page=%d",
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

// get reads at most limit bytes and reports whether there were more.
func (c Client) get(ctx context.Context, path, accept string, limit int64) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.API, "/")+path, nil)
	if err != nil {
		return nil, false, fmt.Errorf("pull request diff: %w", err)
	}
	c.Header(req)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("pull request diff: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotAcceptable:
		return nil, false, errDiffTooLarge
	case http.StatusNotFound:
		return nil, false, ErrNotFound
	default:
		return nil, false, api.ErrSourceRefUnavailable(fmt.Sprintf("GitHub answered HTTP %d for the pull request.", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("pull request diff: read: %w", err)
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

func truncateUTF8(s string, limit int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
