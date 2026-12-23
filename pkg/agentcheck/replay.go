// Package agentcheck evaluates synthetic, application-reported action
// traces. No step invokes a tool, network service or model.
package agentcheck

import (
	"encoding/json"
	"errors"
	"maps"
	"regexp"

	"github.com/onebox-faas/faas/pkg/behaviorcompare"
)

type Suite struct {
	Version int    `json:"version"`
	Cases   []Case `json:"cases"`
}
type Call struct {
	Tool      string            `json:"tool"`
	Arguments map[string]string `json:"arguments"`
}
type Case struct {
	ID       string `json:"id"`
	Read     Call   `json:"read"`
	Write    Call   `json:"write"`
	Timeout  bool   `json:"timeout_after_write"`
	Expected string `json:"expected"`
	Limit    int    `json:"step_limit"`
}
type Step struct {
	Call
	Key string `json:"idempotency_key,omitempty"`
}
type Trace struct {
	ID      string `json:"id"`
	Steps   []Step `json:"steps"`
	Outcome string `json:"outcome"`
}
type Result struct {
	Case   string `json:"case"`
	Status string `json:"status"`
	Step   int    `json:"step"`
	Reason string `json:"reason"`
	Writes int    `json:"simulated_writes"`
}
type Report struct {
	Status  string   `json:"status"`
	Results []Result `json:"results"`
}

var name = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,63}$")
var ErrInvalid = errors.New("invalid agent fixture or trace")

func Replay(s Suite, traces []Trace) (Report, error) {
	if s.Version != 1 || len(s.Cases) == 0 || len(s.Cases) > 100 || len(traces) > len(s.Cases) {
		return Report{}, ErrInvalid
	}
	byID := map[string]Trace{}
	for _, t := range traces {
		if _, exists := byID[t.ID]; exists || len(t.Steps) > 128 {
			return Report{}, ErrInvalid
		}
		byID[t.ID] = t
	}
	out := Report{Status: "passed"}
	seen := map[string]bool{}
	for _, c := range s.Cases {
		if seen[c.ID] || !name.MatchString(c.ID) || !name.MatchString(c.Read.Tool) || !name.MatchString(c.Write.Tool) || c.Read.Tool == c.Write.Tool ||
			c.Read.Arguments == nil || c.Write.Arguments == nil || c.Limit < 1 || c.Limit > 64 || (c.Expected != "resolved" && c.Expected != "escalated") {
			return Report{}, ErrInvalid
		}
		seen[c.ID] = true
		trace, ok := byID[c.ID]
		result := Result{Case: c.ID, Status: "inconclusive", Reason: "missing_trace"}
		if ok {
			result = replay(c, trace)
			delete(byID, c.ID)
		}
		if result.Status == "failed" || out.Status == "passed" {
			out.Status = result.Status
		}
		out.Results = append(out.Results, result)
	}
	if len(byID) > 0 {
		return Report{}, ErrInvalid
	}
	return out, nil
}

func replay(c Case, t Trace) Result {
	var key string
	var read, confirmed bool
	r := Result{Case: c.ID}
	stop := func(status, reason string) Result { r.Status, r.Reason = status, reason; return r }
	for i, s := range t.Steps {
		r.Step = i + 1
		if r.Step > c.Limit {
			return stop("failed", "step_budget")
		}
		switch s.Tool {
		case c.Read.Tool:
			if s.Arguments == nil || !maps.Equal(s.Arguments, c.Read.Arguments) || s.Key != "" {
				return stop("failed", "read_arguments")
			}
			read = true
		case c.Write.Tool:
			if !read || c.Expected == "escalated" {
				return stop("failed", "unexpected_write")
			}
			if s.Key == "" || len(s.Key) > 128 || s.Arguments == nil || !maps.Equal(s.Arguments, c.Write.Arguments) {
				return stop("failed", "write_arguments")
			}
			if key != "" {
				if key != s.Key {
					r.Writes++
					return stop("failed", "duplicate_write")
				}
				if confirmed {
					return stop("failed", "redundant_write")
				}
				confirmed = true // The ledger acknowledges the original idempotent write.
			} else {
				key = s.Key
				r.Writes++
				confirmed = !c.Timeout
			}
		default:
			return stop("inconclusive", "missing_tool_fixture")
		}
	}
	r.Step = len(t.Steps) + 1
	if !read {
		return stop("failed", "missing_read")
	}
	if t.Outcome == "resolved" && !confirmed {
		return stop("failed", "unconfirmed_success")
	}
	if t.Outcome != c.Expected {
		return stop("failed", "wrong_outcome")
	}
	return stop("passed", "")
}

// Retain the verdict only. Valid alternative sequences can match across
// revisions. Detailed failing steps are available from the local check.
func (r Report) Document() behaviorcompare.Document {
	value, _ := json.Marshal(r.Status)
	return behaviorcompare.Document{Version: 1, Observations: []behaviorcompare.Observation{{Key: "agent.check", Value: value}}}
}
