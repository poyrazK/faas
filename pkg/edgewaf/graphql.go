package edgewaf

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// graphqlValues rewrites a GraphQL request so a check scores its values, not
// its query text (ADR-831 amendment 26). The query text is GraphQL syntax
// (braces, parentheses, field names) that SQL and RCE signatures such as CRS
// 942190, 932235 and 942290 read as an attack; what a client can inject is
// in the values. Each query text becomes the string literals it contains;
// variables, operationName and extensions are kept as sent. The gateway
// marks a sample GraphQL only for a GraphQL endpoint's path (s.GraphQL,
// never from the client's Content-Type), where the server rejects any name
// outside its schema and ignores comments, so dropping them loses no attack
// surface; text that is not GraphQL is scored as sent. A URI the
// check would not score whole is left alone, so it is still reported as
// uninspected.
func graphqlValues(s gateway.WAFSample) gateway.WAFSample {
	if !s.GraphQL {
		return s
	}
	if !api.EdgeWAFURIExceedsInspection(s.URI) {
		// Re-escaping can lengthen the URI; keep it as sent rather than
		// report a URI the gateway accepted as uninspected.
		if uri := graphqlURI(s.URI); !api.EdgeWAFURIExceedsInspection(uri) {
			s.URI = uri
		}
	}
	if len(s.Body) == 0 {
		return s
	}
	mediaType, _, err := mime.ParseMediaType(s.Header.Get("Content-Type"))
	if err != nil {
		return s
	}
	var body []byte
	switch {
	case mediaType == "application/graphql":
		literals, ok := graphqlLiterals(string(s.Body))
		if !ok {
			return s
		}
		body = literalsJSON(literals)
	case jsonMediaType(mediaType):
		var ok bool
		if body, ok = graphqlJSONBody(s.Body, s.BodyTruncated); !ok {
			return s
		}
	default:
		return s
	}
	s.Header = s.Header.Clone()
	s.Header.Set("Content-Type", "application/json")
	// Keep the length header: CRS 920180 scores a POST without one.
	s.Header.Set("Content-Length", strconv.Itoa(len(body)))
	s.Body = body
	return s
}

func jsonMediaType(mediaType string) bool {
	return mediaType == "application/json" || (strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json"))
}

// graphqlURI replaces each query parameter named query with one parameter
// per string literal of its GraphQL text; the other parameters are kept as
// sent.
func graphqlURI(uri string) string {
	path, rawQuery, ok := strings.Cut(uri, "?")
	if !ok || !strings.Contains(rawQuery, "query=") {
		return uri
	}
	fragment := ""
	if i := strings.IndexByte(rawQuery, '#'); i >= 0 {
		rawQuery, fragment = rawQuery[:i], rawQuery[i:]
	}
	var out []string
	changed := false
	for _, pair := range strings.Split(rawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		if n, err := url.QueryUnescape(name); err != nil || n != "query" {
			out = append(out, pair)
			continue
		}
		text, err := url.QueryUnescape(value)
		if err != nil {
			out = append(out, pair)
			continue
		}
		literals, ok := graphqlLiterals(text)
		if !ok {
			out = append(out, pair)
			continue
		}
		changed = true
		for _, lit := range literals {
			out = append(out, "query="+url.QueryEscape(lit))
		}
	}
	if !changed {
		return uri
	}
	return path + "?" + strings.Join(out, "&") + fragment
}

// graphqlJSONBody rewrites a GraphQL-over-HTTP JSON body (one request
// object, or a batch array of them): each "query" string becomes an array
// of its string literals and the other members are kept. A body the check
// cut short (truncated) keeps what it holds: a member cut inside its value
// is kept as a string of its raw bytes, so its content is still scored.
// Every other byte must be read: a body that is not GraphQL-shaped (no
// query string), is not valid JSON, or holds anything after its value is
// returned as is (ok=false) and scored as sent, so nothing a lenient
// parser behind the gateway might read goes unscored.
func graphqlJSONBody(body []byte, truncated bool) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return body, false
	}
	var out bytes.Buffer
	found := false
	switch tok {
	case json.Delim('{'):
		found, err = graphqlObject(dec, body, &out)
	case json.Delim('['):
		found, err = graphqlBatch(dec, body, &out)
	default:
		return body, false
	}
	if !found {
		return body, false
	}
	if err != nil {
		if !truncated || !cutShort(err) {
			return body, false
		}
		return out.Bytes(), true
	}
	if rest := body[dec.InputOffset():]; len(bytes.TrimSpace(rest)) > 0 {
		return body, false
	}
	return out.Bytes(), true
}

// cutShort reports whether a decoder error is the body ending early.
func cutShort(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// graphqlBatch copies a batch array (its '[' already read) to out.
func graphqlBatch(dec *json.Decoder, body []byte, out *bytes.Buffer) (found bool, err error) {
	out.WriteByte('[')
	defer out.WriteByte(']')
	for i := 0; ; i++ {
		t, err := dec.Token()
		if err != nil {
			return found, err
		}
		if t == json.Delim(']') {
			return found, nil
		}
		if t != json.Delim('{') {
			return false, errNotGraphQL
		}
		if i > 0 {
			out.WriteByte(',')
		}
		f, err := graphqlObject(dec, body, out)
		found = found || f
		if err != nil {
			return found, err
		}
	}
}

var errNotGraphQL = errors.New("not a GraphQL request")

// graphqlObject copies one object's members (its '{' already read) to out,
// the query string replaced by its literals, and closes it. It reports
// whether the object held a query string, and the error that stopped it
// before the object's end.
//
// The query's literals are written after the other members: the in-path
// check scores a bounded number of fields in order (amendment 22), and a
// query with many literals must not push variables past that bound.
func graphqlObject(dec *json.Decoder, body []byte, out *bytes.Buffer) (found bool, err error) {
	members := 0
	member := func(key string) {
		if members > 0 {
			out.WriteByte(',')
		}
		members++
		writeJSONString(out, key)
		out.WriteByte(':')
	}
	var query []byte
	out.WriteByte('{')
	defer func() {
		if query != nil {
			member("query")
			out.Write(query)
		}
		out.WriteByte('}')
	}()
	for {
		keyTok, err := dec.Token()
		if err != nil {
			return found, err
		}
		if keyTok == json.Delim('}') {
			return found, nil
		}
		key, ok := keyTok.(string)
		if !ok {
			return found, errNotGraphQL
		}
		valueAt := dec.InputOffset()
		if key == "query" && found {
			// A second query: a parser keeping either one must find it
			// scored, so the body is scored as sent.
			return found, errNotGraphQL
		}
		if key == "query" {
			text, isString, err := nextString(dec, body, valueAt)
			if isString {
				found = true
				if literals, ok := graphqlLiterals(text); ok {
					query = literalsJSON(literals)
				} else {
					query = marshalRaw(text)
				}
				if err != nil {
					return found, err
				}
				continue
			}
		}
		member(key)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			// Cut inside the value: keep its raw bytes as a string.
			writeJSONString(out, string(bytes.TrimLeft(body[valueAt:], " \t\r\n:")))
			return found, err
		}
		out.Write(raw)
	}
}

// nextString reads the next value as a string (isString). A string cut
// short by the end of the body is returned as far as it goes, with the
// decoder's error.
func nextString(dec *json.Decoder, body []byte, at int64) (text string, isString bool, err error) {
	rest := bytes.TrimLeft(body[at:], " \t\r\n:")
	if len(rest) == 0 || rest[0] != '"' {
		return "", false, nil
	}
	tok, err := dec.Token()
	if err != nil {
		return partialJSONString(string(rest)), true, err
	}
	s, ok := tok.(string)
	return s, ok, nil
}

// partialJSONString decodes a JSON string cut before its closing quote,
// dropping an escape the cut split.
func partialJSONString(raw string) string {
	raw = strings.TrimPrefix(raw, `"`)
	if i := strings.LastIndexByte(raw, '\\'); i >= 0 && len(raw)-i < 6 {
		raw = raw[:i]
	}
	var s string
	if json.Unmarshal([]byte(`"`+raw+`"`), &s) != nil {
		return raw
	}
	return s
}

// graphqlLiterals returns the string values in a GraphQL document, in
// order: quoted and block strings, an unterminated last one as far as it
// goes. Names, numbers and punctuation are dropped; comments are skipped.
// Text holding a byte GraphQL has no token for (a quote mark ', a
// semicolon, a slash, ...) is not GraphQL: ok is false and the caller scores
// it as sent, so SQL sent to a GraphQL endpoint is still read whole.
func graphqlLiterals(doc string) (out []string, ok bool) {
	for i := 0; i < len(doc); {
		switch c := doc[i]; {
		case c == '#':
			for i < len(doc) && doc[i] != '\n' && doc[i] != '\r' {
				i++
			}
		case strings.HasPrefix(doc[i:], `"""`):
			lit, next := blockString(doc, i)
			out = append(out, lit)
			if next < 0 {
				return out, true
			}
			i = next
		case c == '"':
			j := i + 1
			for j < len(doc) && doc[j] != '"' && doc[j] != '\n' {
				if doc[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(doc) {
				return append(out, partialJSONString(doc[i:])), true
			}
			if doc[j] != '"' {
				// A line break ends no GraphQL string: not GraphQL.
				return nil, false
			}
			var s string
			if json.Unmarshal([]byte(doc[i:j+1]), &s) != nil {
				s = doc[i+1 : j]
			}
			out = append(out, s)
			i = j + 1
		case graphqlTokenByte(c):
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

// blockString reads the """block string""" at doc[i:]: its value, and
// where the document continues (-1 when the string runs to the end).
func blockString(doc string, i int) (string, int) {
	from := i + 3
	for {
		k := strings.Index(doc[from:], `"""`)
		if k < 0 {
			return strings.ReplaceAll(doc[i+3:], `\"""`, `"""`), -1
		}
		if k > 0 && doc[from+k-1] == '\\' {
			from += k + 3
			continue
		}
		return strings.ReplaceAll(doc[i+3:from+k], `\"""`, `"""`), from + k + 3
	}
}

// graphqlTokenByte reports whether c can appear in GraphQL outside strings
// and comments: names, numbers, punctuators, white space and commas
// (GraphQL spec §2.1), and the bytes of a UTF-8 byte order mark.
func graphqlTokenByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c >= 0x80:
		return c == 0xEF || c == 0xBB || c == 0xBF
	}
	return strings.IndexByte("_ \t\r\n,!$&()...:=@[]{}|-+.", c) >= 0
}

// literalsJSON encodes literals as a JSON array, [] when there are none.
func literalsJSON(literals []string) []byte {
	if literals == nil {
		literals = []string{}
	}
	return marshalRaw(literals)
}

func writeJSONString(out *bytes.Buffer, s string) {
	out.Write(marshalRaw(s))
}

// marshalRaw encodes v as JSON without escaping <, > and &, so rules that
// read the raw request body see an injected tag as sent.
func marshalRaw(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
