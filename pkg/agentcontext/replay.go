package agentcontext

// Replay evaluations (ADR-20261218233807 §7.1) swap the block injection put
// in a captured request body for another version's rendered text. The
// block is a JSON string value (or the start of one), so its escaped form
// is replaced in place and the rest of the body is left byte for byte.

import (
	"bytes"
	"encoding/json"
	"errors"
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
