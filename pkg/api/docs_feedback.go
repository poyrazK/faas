package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// CodeDocsFeedbackLimit refuses a docs report past DocsFeedbackPerDay.
const CodeDocsFeedbackLimit = "docs_feedback_limit"

// DocsFeedbackRequest is POST /v1/docs/feedback: one report about a page of
// the customer docs that is wrong, missing something or unclear
// (ADR-20261223190000).
type DocsFeedbackRequest struct {
	// Page is the docs page slug, such as rollouts.
	Page string `json:"page"`
	// Section is the heading's anchor or text, when one section is wrong.
	Section string `json:"section,omitempty"`
	// Feedback says what is wrong and what the page should say.
	Feedback string `json:"feedback"`
}

// DocsFeedbackReceipt confirms a stored report.
type DocsFeedbackReceipt struct {
	ID         string    `json:"id"`
	Page       string    `json:"page"`
	Section    string    `json:"section,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

// DocsFeedbackItem is one stored report, as an operator reads it. Feedback is
// untrusted text a customer or their agent wrote.
type DocsFeedbackItem struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"account_id"`
	Page       string    `json:"page"`
	Section    string    `json:"section,omitempty"`
	Feedback   string    `json:"feedback"`
	ReceivedAt time.Time `json:"received_at"`
}

// DocsFeedbackList is GET /v1/admin/docs-feedback, newest first.
type DocsFeedbackList struct {
	Items []DocsFeedbackItem `json:"items"`
	// Truncated is true when the limit cut the list.
	Truncated bool `json:"truncated"`
}

// ErrDocsFeedbackLimit is an account past its reports for the day.
func ErrDocsFeedbackLimit(limit, used int) *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeDocsFeedbackLimit, "Docs feedback limit reached",
		fmt.Sprintf("An account can send %d docs reports in 24 hours; this one has sent %d. Try again tomorrow.", limit, used)).
		WithLimit(int64(limit), int64(used)).
		WithDocs(docsBase + "/mcp#report-a-problem-with-the-docs")
}

// SubmitDocsFeedback reports a docs page via POST /v1/docs/feedback.
func (c *Client) SubmitDocsFeedback(ctx context.Context, req DocsFeedbackRequest) (DocsFeedbackReceipt, error) {
	var out DocsFeedbackReceipt
	return out, c.do(ctx, http.MethodPost, "/v1/docs/feedback", req, &out)
}

// ListDocsFeedback reads docs reports via GET /v1/admin/docs-feedback. since
// and limit take the server's defaults when zero, and an empty page matches
// every page. Operator-only.
func (c *Client) ListDocsFeedback(ctx context.Context, since time.Duration, page string, limit int) (DocsFeedbackList, error) {
	v := url.Values{}
	if since > 0 {
		v.Set("since", since.String())
	}
	if page != "" {
		v.Set("page", page)
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/admin/docs-feedback"
	if encoded := v.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DocsFeedbackList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
