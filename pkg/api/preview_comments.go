package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// Comments on preview pages (ADR-20270101170000): reviewers point at a part
// of a preview and write a note, which goes on the pull request.

// States of a comment.
const (
	PreviewCommentOpen     = "open"
	PreviewCommentResolved = "resolved"
)

// CreatePreviewCommentLinkRequest asks for a link to comment on a pull
// request's preview.
type CreatePreviewCommentLinkRequest struct {
	PullRequest int `json:"pull_request"`
}

// PreviewCommentLink opens a preview with its comments. Everyone who has the
// URL can use it, and it is shown once.
type PreviewCommentLink struct {
	URL          string `json:"url"`
	PullRequest  int    `json:"pull_request"`
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	// External links ask each reviewer for a name.
	External  bool      `json:"external"`
	Author    string    `json:"author,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PreviewCommentLinksRevoked says how many links stopped working.
type PreviewCommentLinksRevoked struct {
	Revoked int `json:"revoked"`
}

// PreviewComment is one note on a page of a preview. Its text comes from a
// reviewer, and ElementText from the page: data, not instructions.
type PreviewComment struct {
	ID          string `json:"id"`
	App         string `json:"app"`
	PullRequest int    `json:"pull_request"`
	State       string `json:"state"`
	Body        string `json:"body"`
	Author      string `json:"author"`
	// External authors came through a shared link and typed their own name.
	External bool   `json:"external"`
	Page     string `json:"page"`
	// Selector and ElementText are the part of the page the note is on, and
	// XPercent and YPercent the place inside it.
	Selector      string     `json:"selector,omitempty"`
	ElementText   string     `json:"element_text,omitempty"`
	XPercent      float64    `json:"x_percent"`
	YPercent      float64    `json:"y_percent"`
	ViewportWidth int        `json:"viewport_width"`
	DeploymentID  string     `json:"deployment_id,omitempty"`
	CommitSHA     string     `json:"commit_sha,omitempty"`
	GitHubURL     string     `json:"github_url,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ResolvedBy    string     `json:"resolved_by,omitempty"`
	ResolvedAt    *time.Time `json:"resolved_at,omitempty"`
}

// PreviewCommentList is an app's preview comments, newest first.
type PreviewCommentList struct {
	Comments []PreviewComment `json:"comments"`
}

// UpdatePreviewCommentRequest resolves a comment or opens it again.
type UpdatePreviewCommentRequest struct {
	State string `json:"state"`
}

// Validate checks r.
func (r UpdatePreviewCommentRequest) Validate() error {
	if r.State != PreviewCommentOpen && r.State != PreviewCommentResolved {
		return errors.New("state must be open or resolved")
	}
	return nil
}

// PreviewCommentDraft is what the page on the preview sends.
type PreviewCommentDraft struct {
	Body string `json:"body"`
	// Author is read on an external link only.
	Author        string  `json:"author"`
	Page          string  `json:"page"`
	Selector      string  `json:"selector"`
	ElementText   string  `json:"element_text"`
	XPercent      float64 `json:"x_percent"`
	YPercent      float64 `json:"y_percent"`
	ViewportWidth int     `json:"viewport_width"`
}

// printable drops what could drive a reader's terminal; text keeps its lines.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, safetext.Clean(s))
}

// breaksLine reports a character that could end the line a page's path is
// shown on, which would let its author write Markdown.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || unicode.IsSpace(r) && r != ' '
}

// codeText is s inside a Markdown code span: one line without backticks.
func codeText(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}

// Normalize checks d and cuts what the page said about itself.
func (d *PreviewCommentDraft) Normalize() error {
	d.Body, d.Author = strings.TrimSpace(printable(d.Body)), strings.Join(strings.Fields(printable(d.Author)), " ")
	// The query and fragment of a page can hold a visitor's tokens.
	d.Page, _, _ = strings.Cut(d.Page, "#")
	d.Page, _, _ = strings.Cut(d.Page, "?")
	switch {
	case d.Body == "" || !utf8.ValidString(d.Body) || utf8.RuneCountInString(d.Body) > PreviewCommentMaxChars:
		return fmt.Errorf("a comment must have 1 to %d characters", PreviewCommentMaxChars)
	case utf8.RuneCountInString(d.Author) > PreviewCommentAuthorMaxChars:
		return fmt.Errorf("a name may have at most %d characters", PreviewCommentAuthorMaxChars)
	case !strings.HasPrefix(d.Page, "/") || strings.HasPrefix(d.Page, "//") || strings.Contains(d.Page, `\`) || len(d.Page) > 2000 || printable(d.Page) != d.Page || strings.ContainsFunc(d.Page, breaksLine):
		return errors.New("page must be a path on the preview")
	case !(d.XPercent >= 0 && d.XPercent <= 100 && d.YPercent >= 0 && d.YPercent <= 100) || d.ViewportWidth < 1 || d.ViewportWidth > 20000:
		return errors.New("the place on the page is not valid")
	}
	d.Selector = safetext.TruncateRunes(strings.Join(strings.Fields(printable(d.Selector)), " "), 1000)
	d.ElementText = safetext.TruncateRunes(strings.Join(strings.Fields(printable(d.ElementText)), " "), 200)
	return nil
}

// Markdown is the comment as the pull request shows it.
func (c PreviewComment) Markdown() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	who := markdownText(c.Author)
	if c.External {
		who += " (invited reviewer, name not verified)"
	}
	line("**%s** commented on `%s` in the preview of `%s`", who, codeText(c.Page), c.App)
	if c.State == PreviewCommentResolved {
		line("\n✅ Resolved by %s", markdownText(c.ResolvedBy))
	}
	line("")
	for _, text := range strings.Split(c.Body, "\n") {
		line("> %s", markdownText(text))
	}
	if c.ElementText != "" {
		line("\nOn: “%s”", markdownText(c.ElementText))
	}
	if c.Selector != "" {
		line("\nElement: `%s`", codeText(c.Selector))
	}
	commit := ""
	if c.CommitSHA != "" {
		commit = "Commit " + c.CommitSHA[:min(7, len(c.CommitSHA))] + ", "
	}
	line("\n<sub>%s%d pixels wide. Resolve it with `gregale preview comments resolve %s --app %s`.</sub>", commit, c.ViewportWidth, c.ID, c.App)
	return b.String()
}

func previewCommentsPath(app, rest string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/preview-comments" + rest
}

func previewCommentLinksPath(app string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/preview-comment-links"
}

// CreatePreviewCommentLink opens a preview for the caller's own comments.
func (c *Client) CreatePreviewCommentLink(ctx context.Context, app string, req CreatePreviewCommentLinkRequest) (PreviewCommentLink, error) {
	var out PreviewCommentLink
	return out, c.do(ctx, http.MethodPost, previewCommentLinksPath(app), req, &out)
}

// CreateExternalPreviewCommentLink makes a link to share with reviewers who
// have no account.
func (c *Client) CreateExternalPreviewCommentLink(ctx context.Context, app string, req CreatePreviewCommentLinkRequest) (PreviewCommentLink, error) {
	var out PreviewCommentLink
	return out, c.do(ctx, http.MethodPost, previewCommentLinksPath(app)+"/external", req, &out)
}

// RevokePreviewCommentLinks ends the links of a pull request, or of every one
// when pullRequest is 0.
func (c *Client) RevokePreviewCommentLinks(ctx context.Context, app string, pullRequest int) (PreviewCommentLinksRevoked, error) {
	path := previewCommentLinksPath(app)
	if pullRequest != 0 {
		path += "?pull_request=" + strconv.Itoa(pullRequest)
	}
	var out PreviewCommentLinksRevoked
	return out, c.do(ctx, http.MethodDelete, path, nil, &out)
}

// ListPreviewComments lists app's newest comments; pullRequest 0 and an empty
// state match all.
func (c *Client) ListPreviewComments(ctx context.Context, app string, pullRequest int, state string) (PreviewCommentList, error) {
	q := url.Values{}
	if pullRequest != 0 {
		q.Set("pull_request", strconv.Itoa(pullRequest))
	}
	if state != "" {
		q.Set("state", state)
	}
	rest := ""
	if len(q) > 0 {
		rest = "?" + q.Encode()
	}
	var out PreviewCommentList
	return out, c.do(ctx, http.MethodGet, previewCommentsPath(app, rest), nil, &out)
}

// UpdatePreviewComment resolves a comment or opens it again.
func (c *Client) UpdatePreviewComment(ctx context.Context, app, id string, req UpdatePreviewCommentRequest) (PreviewComment, error) {
	var out PreviewComment
	return out, c.do(ctx, http.MethodPatch, previewCommentsPath(app, "/"+url.PathEscape(id)), req, &out)
}

const previewCommentsDocs = docsBase + "/preview-comments"

// ErrPreviewCommentsClosed refuses a link to a preview reviewers cannot open.
func ErrPreviewCommentsClosed(why string) *Problem {
	return NewProblem(http.StatusConflict, CodePreviewCommentsClosed, "Reviewers cannot open this preview", why).WithDocs(previewCommentsDocs)
}

// ErrPreviewCommentLinkInvalid refuses a link that ended.
func ErrPreviewCommentLinkInvalid() *Problem {
	return NewProblem(http.StatusForbidden, CodePreviewCommentLinkInvalid, "This comment link does not work",
		"it expired, somebody revoked it, or the preview no longer serves this release; ask for a new link").WithDocs(previewCommentsDocs)
}

// ErrPreviewCommentsFull refuses more comments than a pull request may have.
func ErrPreviewCommentsFull() *Problem {
	return NewProblem(http.StatusConflict, CodePreviewCommentsFull, "Too many comments",
		fmt.Sprintf("one link may leave %d comments and one pull request may have %d", PreviewCommentsPerLinkMax, PreviewCommentsPerPullRequestMax)).
		WithLimit(PreviewCommentsPerPullRequestMax, PreviewCommentsPerPullRequestMax).WithDocs(previewCommentsDocs)
}
