package packagefirewall

import (
	"encoding/json"
	"errors"
)

// span is a part of a document, which is never copied: an index can be tens
// of megabytes, and the gateway holds many.
type span struct{ start, end int }

func (s span) of(raw []byte) []byte { return raw[s.start:s.end] }

// member is one "key": value of an object.
type member struct {
	key   string
	whole span
	value span
}

var errNotJSON = errors.New("not the JSON expected")

// members are the members of the object at s in raw, which json.Valid
// accepted.
func members(raw []byte, s span) ([]member, error) {
	i := skipSpace(raw, s.start)
	if i >= s.end || raw[i] != '{' {
		return nil, errNotJSON
	}
	var out []member
	for i = skipSpace(raw, i+1); i < s.end && raw[i] != '}'; i = skipSpace(raw, i) {
		if raw[i] == ',' {
			i++
			continue
		}
		keyEnd := skipValue(raw, i)
		m := member{whole: span{start: i}}
		if err := json.Unmarshal(raw[i:keyEnd], &m.key); err != nil {
			return nil, err
		}
		i = skipSpace(raw, skipSpace(raw, keyEnd)+1) // past the colon
		m.value = span{i, skipValue(raw, i)}
		i = m.value.end
		m.whole.end = i
		out = append(out, m)
	}
	return out, nil
}

// elements are the values of the array at s in raw.
func elements(raw []byte, s span) ([]span, error) {
	i := skipSpace(raw, s.start)
	if i >= s.end || raw[i] != '[' {
		return nil, errNotJSON
	}
	var out []span
	for i = skipSpace(raw, i+1); i < s.end && raw[i] != ']'; i = skipSpace(raw, i) {
		if raw[i] == ',' {
			i++
			continue
		}
		e := span{i, skipValue(raw, i)}
		out = append(out, e)
		i = e.end
	}
	return out, nil
}

func skipSpace(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\t' || raw[i] == '\r') {
		i++
	}
	return i
}

// skipValue is the index after the value that starts at i.
func skipValue(raw []byte, i int) int {
	depth := 0
	for i < len(raw) {
		switch raw[i] {
		case '"':
			for i++; i < len(raw) && raw[i] != '"'; i++ {
				if raw[i] == '\\' {
					i++
				}
			}
			i++
			if depth == 0 {
				return i
			}
			continue
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return i // after a number or a literal
			}
			if depth--; depth == 0 {
				return i + 1
			}
		case ',', ' ', '\n', '\t', '\r':
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return i
}

// named are the members called each of keys; a key given twice is an error,
// since readers differ in which one they take.
func named(all []member, keys ...string) (map[string]member, error) {
	out := map[string]member{}
	for _, m := range all {
		for _, k := range keys {
			if m.key != k {
				continue
			}
			if _, twice := out[k]; twice {
				return nil, errNotJSON
			}
			out[k] = m
		}
	}
	return out, nil
}

// withValues is raw with the values of some of its members replaced, in
// pieces that share raw's memory.
func withValues(raw []byte, all []member, values map[string][][]byte) [][]byte {
	var out [][]byte
	at := 0
	for _, m := range all {
		v, ok := values[m.key]
		if !ok {
			continue
		}
		out = append(append(out, raw[at:m.value.start]), v...)
		at = m.value.end
	}
	return append(out, raw[at:])
}

// joined are the parts of raw, between brackets and separated by commas.
func joined(raw []byte, open, end string, parts []span) [][]byte {
	out := [][]byte{[]byte(open)}
	for i, p := range parts {
		if i > 0 {
			out = append(out, []byte(","))
		}
		out = append(out, p.of(raw))
	}
	return append(out, []byte(end))
}
