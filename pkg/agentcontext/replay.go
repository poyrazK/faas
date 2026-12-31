package agentcontext

// Replay evaluations (ADR-20261218233807 §7.1) swap the block injection put
// in a captured request body for another version's rendered text. The
// block is a JSON string value (or the start of one), so its escaped form
// is replaced in place and the rest of the body is left byte for byte.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// ErrInjectedBlockNotFound is a body that does not hold the expected block,
// because the call was not injected with that text.
var ErrInjectedBlockNotFound = errors.New("agentcontext: the injected block is not in the request body")

// ReplaceInjected replaces the escaped text of the injected block in body
// with replacement's. It tries the encoding injection uses (no HTML
// escaping) and, in case a later step re-encoded the body, the default one.
func ReplaceInjected(body []byte, injected, replacement string) ([]byte, error) {
	if injected == "" {
		return nil, ErrInjectedBlockNotFound
	}
	for _, escapeHTML := range []bool{false, true} {
		old, err := escapedString(injected, escapeHTML)
		if err != nil {
			return nil, err
		}
		if bytes.Count(body, old) != 1 {
			continue
		}
		repl, err := escapedString(replacement, escapeHTML)
		if err != nil {
			return nil, err
		}
		return bytes.Replace(body, old, repl, 1), nil
	}
	return nil, ErrInjectedBlockNotFound
}

// noRulesBlock takes the place of a rules block when no rule of the other
// version applies: providers refuse an empty block.
const noRulesBlock = InjectMarker + "no rules for this task -->\n"

// ReplaceVersion gives a captured call the text it would have got from
// another version of its package. The other version's rules are matched
// again; one that was added by meaning stays, unless it now says that it is
// for something else.
func ReplaceVersion(format Format, body []byte, base, candidate Rendered) ([]byte, error) {
	conversation := ReadConversation(format, body)
	was, _ := base.Match(conversation)
	chosen, _ := candidate.Match(conversation)
	sent := Chosen{}
	for _, r := range base.Rules {
		// By its first line: a capture's text is redacted. The rest must be there
		// too, or the block cannot be replaced.
		if at := position(body, fmt.Sprintf("%s%s@%d/%s -->\n", InjectMarker, r.Package, r.Version, r.Path)); at >= 0 {
			sent[r.Path] = at
		}
	}
	for _, r := range base.Rules {
		_, got := sent[r.Path]
		_, matched := was[r.Path]
		if got && !matched && slices.ContainsFunc(candidate.Rules, func(c Rule) bool { return c.Path == r.Path && c.Description == r.Description }) {
			chosen[r.Path] = 0
		}
	}
	oldRules, _ := base.RulesBlock(sent)
	newRules, _ := candidate.RulesBlock(chosen)
	stable := candidate.Stable
	if oldRules == "" && newRules != "" {
		stable += "\n" + newRules
	}
	body, err := ReplaceInjected(body, base.Stable, stable)
	if err != nil || oldRules == "" {
		return body, err
	}
	if newRules == "" {
		newRules = noRulesBlock
	}
	return ReplaceInjected(body, oldRules, newRules)
}

// position is where a string of body holds text, or -1.
func position(body []byte, text string) int {
	for _, escapeHTML := range []bool{false, true} {
		if s, err := escapedString(text, escapeHTML); err == nil {
			if at := bytes.Index(body, s); at >= 0 {
				return at
			}
		}
	}
	return -1
}

// escapedString is s as it appears inside a JSON string, without quotes.
func escapedString(s string, escapeHTML bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(escapeHTML)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	out := bytes.TrimRight(buf.Bytes(), "\n")
	return out[1 : len(out)-1], nil
}
