package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// OutcomeTextMax bounds an outcome message a tool result carries.
const OutcomeTextMax = 1024

// BrowseTaskEnd is what an ended gregale_browse task left: the command's
// exit code and output, and how its session ended. ExitCode is nil when the
// command never reported.
type BrowseTaskEnd struct {
	SandboxID      string
	URL            string
	ExitCode       *int
	Output         []byte
	OutcomeCode    string
	OutcomeMessage string
}

// BrowseResult is gregale_browse's result, the same behind every door: the
// page as gregale-browser fetch read it, or why it could not. ResultURL is
// the RAP door's, whose inbox holds less than a fetch.
type BrowseResult struct {
	SandboxID string               `json:"sandbox_id"`
	URL       string               `json:"url"`
	FinalURL  string               `json:"final_url,omitempty"`
	Status    int                  `json:"status,omitempty"`
	Title     string               `json:"title,omitempty"`
	Text      string               `json:"text,omitempty"`
	Truncated bool                 `json:"truncated,omitempty"`
	ResultURL string               `json:"result_url,omitempty"`
	Error     string               `json:"error,omitempty"`
	Outcome   *api.AgentRunOutcome `json:"outcome,omitempty"`
}

// browseFetch is gregale-browser fetch's output.
type browseFetch struct {
	URL       string `json:"url"`
	FinalURL  string `json:"final_url"`
	Status    int    `json:"status"`
	Title     string `json:"title"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// BrowseEnd reads what the task left: the fetch when the command exited 0
// with its JSON, and otherwise the command's output as the error, with how
// the session ended.
func BrowseEnd(end BrowseTaskEnd) BrowseResult {
	result := BrowseResult{SandboxID: end.SandboxID, URL: end.URL}
	var fetch browseFetch
	if end.ExitCode != nil && *end.ExitCode == 0 && json.Unmarshal(end.Output, &fetch) == nil {
		result.FinalURL, result.Status, result.Title, result.Text, result.Truncated = fetch.FinalURL, fetch.Status, fetch.Title,
			fetch.Text, fetch.Truncated
		return result
	}
	switch {
	case end.ExitCode == nil:
		result.Error = "the browser did not finish the fetch"
	case len(end.Output) > 0:
		result.Error = string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
	default:
		result.Error = fmt.Sprintf("the fetch exited %d", *end.ExitCode)
	}
	if end.OutcomeCode != "" {
		result.Outcome = &api.AgentRunOutcome{Code: end.OutcomeCode, Message: ShortenTo(end.OutcomeMessage, OutcomeTextMax)}
	}
	return result
}

// JSON is the result as the tool result's text.
func (r BrowseResult) JSON() string {
	text, _ := json.Marshal(r)
	return string(text)
}

// Shorter drops a quarter of the result's text and error, and of its title
// once those are gone. It reports false when nothing is left to drop.
func (r BrowseResult) Shorter() (BrowseResult, bool) {
	if r.Text == "" && r.Error == "" && r.Title == "" {
		return r, false
	}
	// Each pass keeps three quarters, so a 256 KiB output fits in a few
	// dozen passes. The title goes last.
	if r.Text == "" && r.Error == "" {
		r.Title = Shorten(r.Title)
	}
	r.Text, r.Error = Shorten(r.Text), Shorten(r.Error)
	r.Truncated = true
	return r, true
}

// Shorten keeps the first three quarters of s, on a rune boundary.
func Shorten(s string) string {
	return ShortenTo(s, len(s)*3/4)
}

// ShortenTo keeps at most the first n bytes of s, on a rune boundary.
func ShortenTo(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
