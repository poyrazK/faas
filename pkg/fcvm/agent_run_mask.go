package fcvm

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// Gregale replaces the secrets an agent's code exposes to itself in what the
// run writes: its log, its result and its files (ADR-20261226200000 §6). It
// finds a value as it is and as JSON writes it. Code that encodes a value, or
// takes it apart, hides it from this.

const (
	agentSecretMaskText = "***"
	// The OutputReceiver stream names of a run's log.
	agentStdout = "stdout"
	agentStderr = "stderr"
)

// agentSecretMask finds the values. The zero mask changes nothing.
type agentSecretMask struct {
	// forms are what to look for, the longest first; first has the bytes
	// they begin with.
	forms [][]byte
	first [256]bool
}

func newAgentSecretMask(values map[string]string) *agentSecretMask {
	m := &agentSecretMask{}
	seen := map[string]bool{}
	for _, value := range values {
		forms := []string{value}
		for _, escapeHTML := range []bool{false, true} {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(escapeHTML)
			if enc.Encode(value) == nil {
				quoted := strings.TrimSuffix(b.String(), "\n")
				forms = append(forms, quoted[1:len(quoted)-1])
			}
		}
		for _, form := range forms {
			if form != "" && !seen[form] {
				seen[form] = true
				m.forms = append(m.forms, []byte(form))
				m.first[form[0]] = true
			}
		}
	}
	slices.SortFunc(m.forms, func(a, b []byte) int { return len(b) - len(a) })
	return m
}

// scan returns b with the values replaced, and the end of b that may be the
// start of one.
func (m *agentSecretMask) scan(b []byte) (out, held []byte) {
	out = make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if !m.first[b[i]] {
			out = append(out, b[i])
			i++
			continue
		}
		match := 0
		for _, form := range m.forms {
			if len(b)-i < len(form) && bytes.HasPrefix(form, b[i:]) {
				return out, slices.Clone(b[i:])
			}
			if match == 0 && bytes.HasPrefix(b[i:], form) {
				match = len(form)
			}
		}
		if match > 0 {
			out = append(out, agentSecretMaskText...)
			i += match
			continue
		}
		out = append(out, b[i])
		i++
	}
	return out, nil
}

// end masks what scan held once nothing follows it. A log that was cut off
// can end inside a value, so in one a long enough start counts as the value.
func (m *agentSecretMask) end(held []byte, cut bool) []byte {
	var out []byte
	for len(held) > 0 {
		match := 0
		for _, form := range m.forms {
			if bytes.HasPrefix(held, form) {
				match = len(form)
				break
			}
			if cut && len(held) >= api.SandboxCredentialValueMinBytes && bytes.HasPrefix(form, held) {
				match = len(held)
				break
			}
		}
		if match > 0 {
			out = append(out, agentSecretMaskText...)
			held = held[match:]
			continue
		}
		out = append(out, held[0])
		held = held[1:]
	}
	return out
}

func (m *agentSecretMask) bytes(b []byte, cut bool) []byte {
	if len(m.forms) == 0 || len(b) == 0 {
		return b
	}
	out, held := m.scan(b)
	return append(out, m.end(held, cut)...)
}

// receiver masks stdout and stderr on their way to receive, also a value that
// arrives in pieces. flush passes on what it still holds.
func (m *agentSecretMask) receiver(receive agentrunproto.OutputReceiver) (masked agentrunproto.OutputReceiver, flush func(context.Context) error) {
	if receive == nil || len(m.forms) == 0 {
		return receive, func(context.Context) error { return nil }
	}
	held := map[string][]byte{}
	masked = func(ctx context.Context, stream string, chunk []byte) error {
		if stream != agentStdout && stream != agentStderr {
			return receive(ctx, stream, chunk)
		}
		var out []byte
		out, held[stream] = m.scan(append(held[stream], chunk...))
		if len(out) == 0 {
			return nil
		}
		return receive(ctx, stream, out)
	}
	return masked, func(ctx context.Context) error {
		for _, stream := range []string{agentStdout, agentStderr} {
			rest := m.end(held[stream], true)
			delete(held, stream)
			if len(rest) == 0 {
				continue
			}
			if err := receive(ctx, stream, rest); err != nil {
				return err
			}
		}
		return nil
	}
}

// result masks a finished run's result.
func (m *agentSecretMask) result(r agentrunproto.Result) agentrunproto.Result {
	if len(m.forms) == 0 {
		return r
	}
	r.Stdout, r.Stderr = m.bytes(r.Stdout, true), m.bytes(r.Stderr, true)
	r.FailureMessage = string(m.bytes([]byte(r.FailureMessage), true))
	r.Result = m.json(r.Result)
	files := make([]agentrunproto.OutputFile, len(r.Files))
	for i, f := range r.Files {
		files[i] = agentrunproto.NewOutputFile(string(m.bytes([]byte(f.Name), false)), m.bytes(f.Content, false))
	}
	r.Files = files
	return r
}

// json masks the strings and numbers of a JSON value, so that it stays JSON.
func (m *agentSecretMask) json(raw json.RawMessage) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if len(raw) == 0 || dec.Decode(&value) != nil {
		return raw // the exchange refused a result that is not JSON
	}
	changed := false
	value = m.walk(value, &changed)
	if !changed {
		return raw
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return nil
	}
	return bytes.TrimSpace(b.Bytes())
}

func (m *agentSecretMask) walk(value any, changed *bool) any {
	text := func(s string) string {
		masked := string(m.bytes([]byte(s), false))
		*changed = *changed || masked != s
		return masked
	}
	switch v := value.(type) {
	case string:
		return text(v)
	case json.Number:
		if s := text(v.String()); s != v.String() {
			return s
		}
	case []any:
		for i := range v {
			v[i] = m.walk(v[i], changed)
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[text(key)] = m.walk(item, changed)
		}
		return out
	}
	return value
}
