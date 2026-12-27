package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Release notes (ADR-20261225190000).

// States of a release's AI summary.
const (
	ReleaseNotesSummaryWriting = "writing"
	ReleaseNotesSummaryReady   = "ready"
	ReleaseNotesSummaryFailed  = "failed"
)

// ReleaseNotes is what a release brought since the release before it: the
// commits, pull requests and authors GitHub reports, and the release diff.
type ReleaseNotes struct {
	App string `json:"app"`
	// Commits are the new commits, newest first.
	Commits []ReleaseNotesCommit `json:"commits"`
	// RemovedCommits were in the earlier release and are not in this one, as
	// after a rollback.
	RemovedCommits []ReleaseNotesCommit `json:"removed_commits,omitempty"`
	// TotalCommits counts every new commit; Commits lists the newest
	// ReleaseNotesMaxCommits of them.
	TotalCommits int                       `json:"total_commits"`
	PullRequests []ReleaseNotesPullRequest `json:"pull_requests"`
	Authors      []string                  `json:"authors"`
	// CommitsKnown is false when the commits could not be read; CommitsNote
	// says why.
	CommitsKnown bool                 `json:"commits_known"`
	CommitsNote  string               `json:"commits_note,omitempty"`
	Changes      ReleaseDiff          `json:"changes"`
	Summary      *ReleaseNotesSummary `json:"summary,omitempty"`
}

// ReleaseNotesCommit is one commit. Author is a GitHub login or a commit
// author name, never an email address.
type ReleaseNotesCommit struct {
	SHA         string `json:"sha"`
	Subject     string `json:"subject"`
	Author      string `json:"author,omitempty"`
	URL         string `json:"url"`
	PullRequest int    `json:"pull_request,omitempty"`
}

// ReleaseNotesPullRequest is a pull request named by the release's commits.
type ReleaseNotesPullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
	URL    string `json:"url"`
}

// ReleaseNotesSummary is a short text a model wrote from the commit subjects.
type ReleaseNotesSummary struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Text       string     `json:"text,omitempty"`
	Model      string     `json:"model"`
	ErrorCode  string     `json:"error_code,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// CreateReleaseNotesSummaryRequest asks for an AI summary. Without an
// integration the account's Gregale-supplied models pay from its AI allowance.
type CreateReleaseNotesSummaryRequest struct {
	Against       string `json:"against,omitempty"`
	IntegrationID string `json:"integration_id,omitempty"`
	Model         string `json:"model,omitempty"`
	// Regenerate writes a new summary when a finished one exists.
	Regenerate bool `json:"regenerate,omitempty"`
}

func releaseNotesPath(deploymentID, suffix, against string) string {
	path := "/v1/deployments/" + url.PathEscape(deploymentID) + "/release-notes" + suffix
	if against != "" {
		path += "?" + url.Values{"against": {against}}.Encode()
	}
	return path
}

// GetReleaseNotes reads the notes of a release against the one before it, or
// against another release when set.
func (c *Client) GetReleaseNotes(ctx context.Context, deploymentID, against string) (ReleaseNotes, error) {
	var out ReleaseNotes
	return out, c.do(ctx, http.MethodGet, releaseNotesPath(deploymentID, "", against), nil, &out)
}

// GetReleaseNotesSummary reads the newest AI summary for the same pair.
func (c *Client) GetReleaseNotesSummary(ctx context.Context, deploymentID, against string) (ReleaseNotesSummary, error) {
	var out ReleaseNotesSummary
	return out, c.do(ctx, http.MethodGet, releaseNotesPath(deploymentID, "/summary", against), nil, &out)
}

// CreateReleaseNotesSummary asks a model to summarize the release's commits.
func (c *Client) CreateReleaseNotesSummary(ctx context.Context, deploymentID string, req CreateReleaseNotesSummaryRequest) (ReleaseNotesSummary, error) {
	var out ReleaseNotesSummary
	return out, c.do(ctx, http.MethodPost, releaseNotesPath(deploymentID, "/summary", ""), req, &out)
}

// markdownInert escapes someone else's text for Markdown: no HTML, no link,
// no table cell break, and no @mention, which would notify a person when the
// notes are posted on GitHub. GitHub turns bare addresses, #12 and GH-12 into
// links by itself, which only a character between their parts prevents, and it
// decodes entities first, so & is escaped too.
var markdownInert = strings.NewReplacer("\\", "\\\\", "&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_",
	"~", "\\~", "|", "\\|", "!", "\\!", "@", "@\u200b", "#", "#\u200b", "://", ":\u200b//", "GH-", "GH\u200b-", "\n", " ", "\r", " ")

var (
	// markdownWWW matches the start of an address without a scheme.
	markdownWWW = regexp.MustCompile(`(?i)\bwww\.`)
	// markdownListStart matches a line that would open a nested list or rule.
	markdownListStart = regexp.MustCompile(`^\s*([-+=]|\d+[.)])`)
)

// markdownText makes one line of someone else's text inert in Markdown.
func markdownText(s string) string {
	s = markdownWWW.ReplaceAllString(markdownInert.Replace(s), "www\u200b.")
	if markdownListStart.MatchString(s) {
		return "\u200b" + s
	}
	return s
}

func releaseNotesName(side ReleaseDiffSide) string {
	if side.Revision > 0 {
		return fmt.Sprintf("v%d", side.Revision)
	}
	return side.DeploymentID
}

// Markdown renders the notes for a changelog or a GitHub release.
func (n ReleaseNotes) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s %s\n\n", n.App, releaseNotesName(n.Changes.To))
	if n.Summary != nil && n.Summary.State == ReleaseNotesSummaryReady {
		b.WriteString(markdownText(n.Summary.Text) + "\n\n_Summary written by AI from the commit messages._\n\n")
	}
	if len(n.PullRequests) > 0 {
		b.WriteString("### Pull requests\n\n")
		for _, p := range n.PullRequests {
			fmt.Fprintf(&b, "- %s ([#%d](%s))%s\n", markdownText(p.Title), p.Number, p.URL, markdownAuthor(p.Author))
		}
		b.WriteString("\n")
	}
	n.markdownCommits(&b)
	if !n.CommitsKnown && n.CommitsNote != "" {
		b.WriteString("Commits: " + n.CommitsNote + ".\n\n")
	}
	if n.Changes.Summary != "" {
		b.WriteString("### Changes\n\n" + markdownText(n.Changes.Summary) + "\n\n")
	}
	if n.Changes.Code.CompareURL != "" {
		b.WriteString("[Full comparison](" + n.Changes.Code.CompareURL + ")\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func (n ReleaseNotes) markdownCommits(b *strings.Builder) {
	for _, list := range []struct {
		title string
		items []ReleaseNotesCommit
	}{{"Commits", n.directCommits()}, {"No longer included", n.RemovedCommits}} {
		if len(list.items) == 0 {
			continue
		}
		b.WriteString("### " + list.title + "\n\n")
		for _, c := range list.items {
			fmt.Fprintf(b, "- %s ([%s](%s))%s\n", markdownText(c.Subject), c.SHA[:min(7, len(c.SHA))], c.URL, markdownAuthor(c.Author))
		}
		b.WriteString("\n")
	}
	if more := n.TotalCommits - len(n.Commits); more > 0 {
		fmt.Fprintf(b, "%d older commits are not listed.\n\n", more)
	}
}

// directCommits are the commits no listed pull request already covers.
func (n ReleaseNotes) directCommits() []ReleaseNotesCommit {
	var out []ReleaseNotesCommit
	for _, c := range n.Commits {
		if c.PullRequest == 0 {
			out = append(out, c)
		}
	}
	return out
}

func markdownAuthor(author string) string {
	if author == "" {
		return ""
	}
	return " by " + markdownText(author)
}

// ReleaseNotesSummaryNotStarted is the error code of a summary that no worker
// took in time. It does not count against the daily limit.
const ReleaseNotesSummaryNotStarted = "release_notes_summary_not_started"
