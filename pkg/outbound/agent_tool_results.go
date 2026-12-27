package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Large tool results (ADR-20261027090016 amendment 6): a harness sends its
// whole conversation with every model call, so a large result is paid for
// again on each one. The gateway keeps such a result, answers with its start
// and end, and lets the run read the rest with gregale_read_result.

// agentToolResult is one kept result.
type agentToolResult struct {
	id, runID, accountID string
	text                 string
	expires              time.Time
	reads                int
}

// AgentToolResults keeps runs' large results in this process's memory: they
// may hold customer data, and nothing needs them once the run is over. A
// restart or a full store loses them, and the run is told so.
type AgentToolResults struct {
	mu sync.Mutex
	// kept is oldest first.
	kept []*agentToolResult
	now  func() time.Time

	events *prometheus.CounterVec
	saved  prometheus.Counter
}

// NewAgentToolResults returns an empty store with its metrics on reg.
func NewAgentToolResults(reg prometheus.Registerer) (*AgentToolResults, error) {
	s := &AgentToolResults{now: time.Now,
		events: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "outbound_capability_large_results_total",
			Help: "Large capability gateway results by event: kept, evicted before they expired, read, or missing when read (ADR-20261027090016 amendment 6)."}, []string{"event"}),
		saved: prometheus.NewCounter(prometheus.CounterOpts{Name: "outbound_capability_large_result_bytes_total",
			Help: "Bytes of large capability gateway results left out of the answers (ADR-20261027090016 amendment 6)."}),
	}
	for _, c := range []prometheus.Collector{s.events, s.saved} {
		if err := reg.Register(c); err != nil {
			return nil, fmt.Errorf("register large result metrics: %w", err)
		}
	}
	return s, nil
}

// keep stores text for the run and returns its ID. It drops expired results,
// then the account's oldest and then anyone's oldest until text fits.
func (s *AgentToolResults) keep(run AgentRunIdentity, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var total, account int
	for _, r := range s.kept {
		if now.Before(r.expires) {
			total += len(r.text)
			if r.accountID == run.AccountID {
				account += len(r.text)
			}
		}
	}
	live := make([]*agentToolResult, 0, len(s.kept)+1)
	for _, r := range s.kept {
		if !now.Before(r.expires) {
			continue
		}
		own := r.accountID == run.AccountID
		if own && account+len(text) > api.AgentToolResultsAccountMaxBytes {
			account -= len(r.text)
			total -= len(r.text)
			s.events.WithLabelValues("evicted").Inc()
			continue
		}
		live = append(live, r)
	}
	for len(live) > 0 && total+len(text) > api.AgentToolResultsMaxBytes {
		total -= len(live[0].text)
		live = live[1:]
		s.events.WithLabelValues("evicted").Inc()
	}
	kept := &agentToolResult{id: uuid.NewString(), runID: run.RunID, accountID: run.AccountID, text: text,
		expires: now.Add(time.Duration(api.AgentToolResultKeepSec) * time.Second)}
	s.kept = append(live, kept)
	s.events.WithLabelValues("kept").Inc()
	return kept.id
}

// read returns a result the same run left, and counts the read.
func (s *AgentToolResults) read(run AgentRunIdentity, id string) (text, refusal string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.kept {
		if r.id != id || r.runID != run.RunID || r.accountID != run.AccountID || !s.now().Before(r.expires) {
			continue
		}
		if r.reads >= api.AgentToolResultReadsMax {
			return "", fmt.Sprintf("this result was read %d times, the most allowed (AgentToolResultReadsMax)", r.reads)
		}
		r.reads++
		s.events.WithLabelValues("read").Inc()
		return r.text, ""
	}
	s.events.WithLabelValues("missing").Inc()
	return "", "no result with this id is kept for this run. It may have been dropped to make room. " +
		"Call the tool again only if that call changes nothing"
}

// keepsLargeResults says whether tool's large results are kept. A browser or
// desktop result is the state the next action works on, so the run always
// gets it whole.
func keepsLargeResults(tool string) bool {
	return tool != api.AgentCapabilityBrowser && tool != api.AgentCapabilityDesktop
}

// shorten returns text as the run is shown it: whole, or its start and end
// with how to read the rest.
func (s *AgentToolResults) shorten(run AgentRunIdentity, tool, text string) string {
	if s == nil || len(text) <= api.AgentToolResultInlineMaxBytes || !keepsLargeResults(tool) {
		return text
	}
	text = safetext.Clean(text)
	head := safetext.Truncate(text, api.AgentToolResultHeadBytes)
	tail := text[runeStart(text, len(text)-api.AgentToolResultTailBytes):]
	id := s.keep(run, text)
	s.saved.Add(float64(len(text) - len(head) - len(tail)))
	return fmt.Sprintf("[This result is %d bytes. Its first %d and last %d bytes are below. Call %s with id %q to read more: "+
		"set offset (%d is where the first part ends), or query to search it.]\n%s\n[... %d bytes left out ...]\n%s",
		len(text), len(head), len(tail), api.AgentCapabilityReadResult, id, len(head), head, len(text)-len(head)-len(tail), tail)
}

// runeStart is i, or the start of the character i is inside.
func runeStart(text string, i int) int {
	i = min(max(i, 0), len(text))
	for i > 0 && i < len(text) && !utf8.RuneStart(text[i]) {
		i--
	}
	return i
}

var readResultTool = &mcp.Tool{
	Name: api.AgentCapabilityReadResult,
	Description: "Read more of a large result that another tool of this server returned only in part. " +
		"Returns part of it from offset, or with query the places that contain the text. Kept only while this run lasts.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":     map[string]any{"type": "string", "description": "The id the shortened result named."},
			"offset": map[string]any{"type": "integer", "minimum": 0, "description": "The byte to start at. Default 0."},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentToolResultReadMaxBytes,
				"description": "The most bytes to return, without query."},
			"query": map[string]any{"type": "string", "minLength": 1, "maxLength": api.AgentToolResultQueryMaxBytes,
				"description": "Text to find, in any letter case. Not a pattern."},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	},
}

type readResultArgs struct {
	ID     string `json:"id"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Query  string `json:"query"`
}

// handler answers gregale_read_result. A read is not counted against the
// run's tool-call budget: the call that produced the result was, and each
// result bounds its own reads.
func (s *AgentToolResults) handler(run AgentRunIdentity) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in readResultArgs
		if err := json.Unmarshal(req.Params.Arguments, &in); err != nil || in.ID == "" || in.Offset < 0 || in.Limit < 0 {
			return errorResult(api.AgentCapabilityReadResult + ": send an id, and offset and limit as whole numbers of at least 0"), nil //nolint:nilerr // the refusal is the tool's answer.
		}
		if len(in.Query) > api.AgentToolResultQueryMaxBytes {
			return errorResult(fmt.Sprintf("%s: query is over %d bytes (AgentToolResultQueryMaxBytes)",
				api.AgentCapabilityReadResult, api.AgentToolResultQueryMaxBytes)), nil
		}
		text, refusal := s.read(run, in.ID)
		if refusal != "" {
			return errorResult(api.AgentCapabilityReadResult + ": " + refusal), nil
		}
		answer := resultPart(text, in.Offset, in.Limit)
		if in.Query != "" {
			answer = resultMatches(text, in.Query, in.Offset)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: answer}}}, nil
	}
}

// resultPart is text from offset, at most limit bytes.
func resultPart(text string, offset, limit int) string {
	if offset >= len(text) {
		return fmt.Sprintf("[The result ends at byte %d.]", len(text))
	}
	if limit <= 0 || limit > api.AgentToolResultReadMaxBytes {
		limit = api.AgentToolResultReadMaxBytes
	}
	start := runeStart(text, offset)
	end := runeStart(text, start+min(limit, len(text)-start))
	if end <= start { // limit is less than one character
		_, size := utf8.DecodeRuneInString(text[start:])
		end = start + size
	}
	next := "This is the end."
	if end < len(text) {
		next = fmt.Sprintf("Continue with offset %d.", end)
	}
	return fmt.Sprintf("[Bytes %d to %d of %d. %s]\n%s", start, end, len(text), next, text[start:end])
}

// resultMatches are the places from offset on that contain query, each with
// the text around it. A JSON result is one long line, so the text around a
// match is counted in bytes, not lines.
func resultMatches(text, query string, offset int) string {
	start := runeStart(text, offset)
	found := regexp.MustCompile(`(?i)`+regexp.QuoteMeta(safetext.Clean(query))).
		FindAllStringIndex(text[start:], api.AgentToolResultMatchesMax+1)
	if len(found) == 0 {
		return fmt.Sprintf("[Nothing from byte %d on contains %q.]", start, query)
	}
	var b strings.Builder
	shown := found[:min(len(found), api.AgentToolResultMatchesMax)]
	for _, m := range shown {
		from := runeStart(text, start+m[0]-api.AgentToolResultMatchContextBytes)
		to := runeStart(text, start+m[1]+api.AgentToolResultMatchContextBytes)
		fmt.Fprintf(&b, "[At byte %d]\n%s\n", start+m[0], text[from:to])
	}
	if len(found) > len(shown) {
		fmt.Fprintf(&b, "[There are more. Continue with offset %d.]", start+shown[len(shown)-1][1])
	} else {
		b.WriteString("[There are no more.]")
	}
	return b.String()
}
