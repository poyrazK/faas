package githubd

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

// An agent's pull request review (ADR-20261224190100).

type gitHubReview struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Type string `json:"type"`
	} `json:"user"`
}

type gitHubReviewComment struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Side      string `json:"side"`
	StartLine int    `json:"start_line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
	Body      string `json:"body"`
}

func (c *httpAgentResults) CreateAgentReview(ctx context.Context, t githubdgrpc.AgentTarget, review api.AgentReview) (githubdgrpc.AgentResult, error) {
	g, err := c.open(ctx, t, "Pull requests write access")
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	found, err := g.findReview(ctx, t)
	if err != nil || found.ID > 0 {
		return githubdgrpc.AgentResult{ID: found.ID, URL: found.HTMLURL}, err
	}
	pr, err := g.pullRequest(ctx, t.Number)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	commit, err := g.commit(ctx, t, pr)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	lines := g.commentable(ctx, pr.Base.SHA, commit)
	var inline []gitHubReviewComment
	var rest []api.AgentReviewComment
	for _, r := range review.Comments {
		if !lines.takes(r) {
			rest = append(rest, r)
			continue
		}
		comment := gitHubReviewComment{Path: r.Path, Line: r.Line, Side: r.Side, Body: r.Body}
		if r.StartLine > 0 {
			comment.StartLine, comment.StartSide = r.StartLine, r.Side
		}
		inline = append(inline, comment)
	}
	written, err := g.postReview(ctx, t, commit, review.Body, inline, rest)
	if refusedWith(err, http.StatusUnprocessableEntity) && len(inline) > 0 {
		// GitHub places comments by its own rules: keep the words at least.
		written, err = g.postReview(ctx, t, commit, review.Body, nil, review.Comments)
	}
	return githubdgrpc.AgentResult{ID: written.ID, URL: written.HTMLURL}, err
}

func (g agentGitHub) findReview(ctx context.Context, t githubdgrpc.AgentTarget) (gitHubReview, error) {
	for page := 1; page <= agentResultPagesMax; page++ {
		var reviews []gitHubReview
		path := fmt.Sprintf("/pulls/%d/reviews?per_page=%d&page=%d", t.Number, agentResultPageSize, page)
		if err := g.call(ctx, http.MethodGet, path, "listing the pull request's reviews", nil, &reviews); err != nil {
			return gitHubReview{}, err
		}
		for _, r := range reviews {
			if r.ID > 0 && r.User.Type == "Bot" && strings.Contains(r.Body, issueCommentMarker(t.Marker)) {
				return r, nil
			}
		}
		if len(reviews) < agentResultPageSize {
			break
		}
	}
	return gitHubReview{}, nil
}

func (g agentGitHub) postReview(ctx context.Context, t githubdgrpc.AgentTarget, commit, body string, inline []gitHubReviewComment, rest []api.AgentReviewComment) (gitHubReview, error) {
	payload := map[string]any{"commit_id": commit, "event": "COMMENT", "body": agentReviewBody(t.Marker, body, rest)}
	if len(inline) > 0 {
		payload["comments"] = inline
	}
	var written gitHubReview
	err := g.call(ctx, http.MethodPost, fmt.Sprintf("/pulls/%d/reviews", t.Number), "posting the review", payload, &written)
	if err == nil && written.ID <= 0 {
		err = status.Error(codes.Unknown, "githubd: GitHub's answer to the review was unreadable")
	}
	return written, err
}

// agentReviewBody is the summary, the comments that have no line in the
// diff, and the hidden marker, within GitHub's limit.
func agentReviewBody(marker, body string, rest []api.AgentReviewComment) string {
	var b strings.Builder
	b.WriteString(body)
	if len(rest) > 0 {
		b.WriteString("\n\n**On lines outside the diff**\n")
		for _, r := range rest {
			fmt.Fprintf(&b, "\n- `%s:%d`: %s", strings.ReplaceAll(r.Path, "`", ""), r.Line, strings.ReplaceAll(r.Body, "\n", "\n  "))
		}
	}
	const cut = "\n\n_(truncated by Gregale)_"
	text, room := b.String(), issueCommentBodyMaxBytes-len(issueCommentBody(marker, ""))
	if len(text) > room {
		text = truncateUTF8(text, room-len(cut)) + cut
	}
	return issueCommentBody(marker, strings.TrimSpace(text))
}

// diffLines are the lines of a diff that take a comment, by side, path and
// line, with the hunk each is in.
type diffLines map[string]int

func diffLineKey(side, path string, line int) string {
	return side + ":" + strconv.Itoa(line) + ":" + path
}

func (l diffLines) takes(c api.AgentReviewComment) bool {
	hunk, ok := l[diffLineKey(c.Side, c.Path, c.Line)]
	if !ok || c.StartLine == 0 {
		return ok
	}
	start, ok := l[diffLineKey(c.Side, c.Path, c.StartLine)]
	return ok && start == hunk
}

// commentable reads the comparison the pull request shows. When it cannot be
// read, no line takes a comment and all of them go in the review's body.
func (g agentGitHub) commentable(ctx context.Context, base, head string) diffLines {
	var compared struct {
		Files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Patch            string `json:"patch"`
		} `json:"files"`
	}
	lines := diffLines{}
	if err := g.call(ctx, http.MethodGet, "/compare/"+base+"..."+head, "comparing the commits", nil, &compared); err != nil {
		return lines
	}
	for _, f := range compared.Files {
		lines.addPatch(f.Filename, f.Patch)
	}
	return lines
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func (l diffLines) addPatch(path, patch string) {
	left, right, hunk := 0, 0, 0
	for _, line := range strings.Split(patch, "\n") {
		if m := hunkHeader.FindStringSubmatch(line); m != nil {
			left, _ = strconv.Atoi(m[1])
			right, _ = strconv.Atoi(m[2])
			hunk++
			continue
		}
		if hunk == 0 || line == "" {
			continue
		}
		switch line[0] {
		case '+':
			l[diffLineKey(api.AgentReviewSideRight, path, right)] = hunk
			right++
		case '-':
			l[diffLineKey(api.AgentReviewSideLeft, path, left)] = hunk
			left++
		case ' ':
			l[diffLineKey(api.AgentReviewSideRight, path, right)] = hunk
			l[diffLineKey(api.AgentReviewSideLeft, path, left)] = hunk
			left++
			right++
		}
	}
}
