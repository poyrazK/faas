package agentcontext

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Suggested fixes (ADR-20261218233807 amendment 15): apid stores what went
// wrong as SuggestEvidence, outboundd shows it to a model under short labels
// (F1, Q1) and stores the SuggestedFixes it can trace back to them.

// SuggestFailure is a failed run and why it failed.
type SuggestFailure struct {
	Run    string `json:"run"`
	Reason string `json:"reason"`
}

// SuggestTopic is a topic agents asked about and nobody answered.
type SuggestTopic struct {
	Key       string   `json:"key"`
	Topic     string   `json:"topic"`
	Questions []string `json:"questions"`
	Runs      []string `json:"runs"`
}

// SuggestEvidence is what a request for fixes is about.
type SuggestEvidence struct {
	Failures []SuggestFailure `json:"failures"`
	Topics   []SuggestTopic   `json:"topics"`
}

// Empty reports whether there is nothing to fix.
func (e SuggestEvidence) Empty() bool { return len(e.Failures) == 0 && len(e.Topics) == 0 }

// SuggestedFix is one correction and the runs and topic keys it is about.
type SuggestedFix struct {
	Reason     string   `json:"reason"`
	Correction string   `json:"correction"`
	Path       string   `json:"path"`
	Runs       []string `json:"runs"`
	Topics     []string `json:"topics"`
}

// ErrNoFixes means the model's answer is not the JSON it was asked for.
var ErrNoFixes = errors.New("agentcontext: the answer holds no list of fixes")

// Render writes the evidence for the model, one labelled line each.
func (e SuggestEvidence) Render() string {
	var b strings.Builder
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for i, f := range e.Failures {
		fmt.Fprintf(&b, "F%d failed run: %s\n", i+1, line(f.Reason))
	}
	for i, t := range e.Topics {
		fmt.Fprintf(&b, "Q%d unanswered, %s:", i+1, line(t.Topic))
		for _, q := range t.Questions {
			b.WriteString(" " + line(q))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// ParseFixes reads the model's {"fixes": [...]}, at most limit of them. A
// fix is dropped when it names no label of the evidence, or its correction
// is empty or too long: a person could not tell what it is based on. A path
// a proposal cannot edit is dropped, which leaves the default file.
func (e SuggestEvidence) ParseFixes(text string, limit int) ([]SuggestedFix, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return nil, ErrNoFixes
	}
	var reply struct {
		Fixes *[]struct {
			Evidence   []string `json:"evidence"`
			Reason     string   `json:"reason"`
			Correction string   `json:"correction"`
			Path       string   `json:"path"`
		} `json:"fixes"`
	}
	if json.Unmarshal([]byte(text[start:end+1]), &reply) != nil || reply.Fixes == nil {
		return nil, ErrNoFixes
	}
	out := []SuggestedFix{}
	for _, f := range *reply.Fixes {
		fix := SuggestedFix{Reason: cut(plainText(f.Reason), api.AgentContextSuggestReasonMaxBytes), Correction: plainText(f.Correction),
			Path: f.Path, Runs: []string{}, Topics: []string{}}
		for _, label := range f.Evidence {
			e.trace(label, &fix)
		}
		if len(out) == limit || len(fix.Runs) == 0 && len(fix.Topics) == 0 ||
			fix.Correction == "" || len(fix.Correction) > api.AgentContextSuggestFixMaxBytes {
			continue
		}
		if CheckEditPath(fix.Path) != nil || plainText(fix.Path) != fix.Path {
			fix.Path = ""
		}
		// Postgres bounds the stored answer.
		fix.Runs = fix.Runs[:min(len(fix.Runs), api.AgentContextSuggestFixRunsMax)]
		out = append(out, fix)
	}
	return out, nil
}

// trace adds what a label such as F2 or Q1 stands for to a fix.
func (e SuggestEvidence) trace(label string, fix *SuggestedFix) {
	if len(label) < 2 {
		return
	}
	n, err := strconv.Atoi(label[1:])
	if err != nil || n < 1 {
		return
	}
	add := func(list *[]string, values ...string) {
		for _, v := range values {
			if !slices.Contains(*list, v) {
				*list = append(*list, v)
			}
		}
	}
	switch {
	case label[0] == 'F' && n <= len(e.Failures):
		add(&fix.Runs, e.Failures[n-1].Run)
	case label[0] == 'Q' && n <= len(e.Topics):
		add(&fix.Topics, e.Topics[n-1].Key)
		add(&fix.Runs, e.Topics[n-1].Runs...)
	}
}

// plainText trims s and drops control characters, which Postgres refuses
// (NUL) or stores at six times their size.
func plainText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s))
}

// cut shortens s to at most n bytes of valid UTF-8.
func cut(s string, n int) string {
	if len(s) > n {
		s = s[:n]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
