// adr: 20261222121500
package api

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// AgentSearch finds agent runs, and traces of outside agents, by what happened
// in them (ADR-20261222121500 amendment 9). Every field that is set must
// match.
type AgentSearch struct {
	// Tool and Model keep those that called them.
	Tool, Model string
	// MinCostMillicents is of the model spend, and of a trace's estimate.
	MinCostMillicents int64
	MinDuration       time.Duration
	// Since and Until are when a run was queued, and a trace first seen.
	Since, Until time.Time
	// Looped keeps those that did, or did not, keep repeating tool calls.
	Looped *bool
	// ScoreBelow keeps those with a score under it, of the name Score if set.
	Score      string
	ScoreBelow *float64
	// Text is looked for, without regard to case, in what was recorded.
	Text string
}

// IsZero reports that nothing is set.
func (s AgentSearch) IsZero() bool { return s == AgentSearch{} }

// Query adds the set fields to an API call's query.
func (s AgentSearch) Query(q url.Values) {
	for name, value := range map[string]string{"tool": s.Tool, "model": s.Model, "score": s.Score, "q": s.Text} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if s.MinCostMillicents > 0 {
		q.Set("min_cost_millicents", strconv.FormatInt(s.MinCostMillicents, 10))
	}
	if s.MinDuration > 0 {
		q.Set("min_duration_ms", strconv.FormatInt(s.MinDuration.Milliseconds(), 10))
	}
	for name, at := range map[string]time.Time{"since": s.Since, "until": s.Until} {
		if !at.IsZero() {
			q.Set(name, at.UTC().Format(time.RFC3339Nano))
		}
	}
	if s.Looped != nil {
		q.Set("looped", strconv.FormatBool(*s.Looped))
	}
	if s.ScoreBelow != nil {
		q.Set("score_below", strconv.FormatFloat(*s.ScoreBelow, 'g', -1, 64))
	}
}

// ParseAgentSearch reads and checks the fields of a request's query.
func ParseAgentSearch(q url.Values) (AgentSearch, *Problem) {
	s := AgentSearch{Tool: q.Get("tool"), Model: q.Get("model"), Score: q.Get("score"), Text: strings.TrimSpace(q.Get("q"))}
	for name, value := range map[string]string{"tool": s.Tool, "model": s.Model, "q": s.Text} {
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) || len(value) > 4*AgentTraceSearchMaxLen {
			return s, ErrValidation(name + " is not a usable text")
		}
	}
	if n := utf8.RuneCountInString(s.Text); q.Has("q") && (n < AgentTraceSearchMinLen || n > AgentTraceSearchMaxLen) {
		return s, ErrValidation(fmt.Sprintf("q must have %d to %d characters", AgentTraceSearchMinLen, AgentTraceSearchMaxLen))
	}
	var prob *Problem
	if s.MinCostMillicents, prob = searchNumber(q, "min_cost_millicents", MaxOutboundAICostMillicents); prob != nil {
		return s, prob
	}
	ms, prob := searchNumber(q, "min_duration_ms", math.MaxInt64/int64(time.Millisecond))
	if prob != nil {
		return s, prob
	}
	s.MinDuration = time.Duration(ms) * time.Millisecond
	for name, at := range map[string]*time.Time{"since": &s.Since, "until": &s.Until} {
		if raw := q.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return s, ErrValidation(name + " must be a time such as 2026-12-31T08:00:00Z")
			}
			*at = t.UTC()
		}
	}
	if raw := q.Get("looped"); raw != "" {
		looped, err := strconv.ParseBool(raw)
		if err != nil {
			return s, ErrValidation("looped must be true or false")
		}
		s.Looped = &looped
	}
	return s, searchScore(q.Get("score_below"), &s)
}

func searchNumber(q url.Values, name string, most int64) (int64, *Problem) {
	raw := q.Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 || n > most {
		return 0, ErrValidation(fmt.Sprintf("%s must be a whole number from 0 to %d", name, most))
	}
	return n, nil
}

func searchScore(below string, s *AgentSearch) *Problem {
	if below == "" {
		if s.Score != "" {
			return ErrValidation("score names the score that score_below applies to; give both")
		}
		return nil
	}
	value, err := strconv.ParseFloat(below, 64)
	if err != nil || !(value >= 0 && value <= 1) || s.Score != "" && !ValidAgentRunScoreName(s.Score) {
		return ErrValidation("score_below must be a number from 0 to 1, and score the name of a score")
	}
	s.ScoreBelow = &value
	return nil
}

// ErrAgentSearchTooSlow refuses a search that would read too much.
func ErrAgentSearchTooSlow() *Problem {
	return NewProblem(422, CodeValidation, "Search took too long",
		fmt.Sprintf("the search read for %s without an answer; narrow it with an agent, with since and until, or with fewer days", AgentTraceSearchTimeout))
}
