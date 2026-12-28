// Package agentcontent prepares what an agent run read and wrote for its
// timeline (ADR-20261222121500 amendment 1). Every text is redacted before it
// is bounded, so a credential cut at the bound is not kept in part.
//
// Redaction is best effort: it finds published key formats, secret-named
// values, email addresses, payment cards and IBANs. It is not a promise that
// a recorded text holds no personal data, which is why recording is opt-in.
package agentcontent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/airedact"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Part is one side of an event's content. The zero Part has none.
type Part struct {
	Text      string
	Truncated bool
}

const (
	// scanMaxBytes bounds the free text one call redacts.
	scanMaxBytes = 256 << 10
	// blobMinBytes is the length from which an unbroken base64 string is
	// taken for file data, and replaced by its size.
	blobMinBytes = 1 << 10
)

// personalRules are pkg/redact's rules for personal data and addresses. The
// card rule takes any 13 to 19 digits, and an agent's owner needs the IP
// addresses it worked with; airedact finds emails, checksummed cards and
// IBANs instead.
var personalRules = []string{"email", "card", "phone", "ipv4"}

var credentialRules = sync.OnceValue(func() []redact.Pattern {
	return slices.DeleteFunc(redact.Default(), func(p redact.Pattern) bool { return slices.Contains(personalRules, p.Name) })
})

// redactPlain replaces credentials and personal data in plain text.
func redactPlain(text string) string {
	for _, rule := range credentialRules() {
		text = rule.Regex.ReplaceAllStringFunc(text, func(match string) string {
			if rule.Replacer == nil {
				return "[REDACTED:" + rule.Name + "]"
			}
			return rule.Replacer(rule.Regex.FindStringSubmatch(match))
		})
	}
	clean, _ := airedact.Redact([]byte(text), airedact.Kinds...)
	return string(clean)
}

// redactDepth is how many levels of escaping, or of JSON inside JSON strings,
// are searched for secrets.
const redactDepth = 4

// redactEscaped redacts text that may hold escaped text, such as a JSON
// fragment: an escape beside a secret, as in x\nPASSWORD=…, hides it. When
// unescaping uncovers one, the unescaped text is returned.
func redactEscaped(text string, depth int) string {
	plain := text
	if depth > 0 && strings.Contains(text, `\`) {
		plain = unescape(text)
	}
	if plain == text {
		return redactPlain(text)
	}
	if clean := redactEscaped(plain, depth-1); clean != plain {
		return clean
	}
	return text
}

var escape = regexp.MustCompile(`\\(?:u[0-9a-fA-F]{4}|[nrtbf"'/\\])`)

func unescape(text string) string {
	return storable(escape.ReplaceAllStringFunc(text, func(e string) string {
		switch e[1] {
		case 'u':
			code, _ := strconv.ParseUint(e[2:], 16, 16)
			return string(rune(code))
		case 'n', 'r':
			return "\n"
		case 't', 'b', 'f':
			return "\t"
		}
		return e[1:]
	}))
}

// Clean redacts text of any shape and returns it storable: valid UTF-8
// without NUL bytes. A JSON document, or a line that is one, is redacted
// value by value.
func Clean(text string) string { return clean(storable(text), redactDepth) }

func clean(text string, depth int) string {
	if depth == 0 {
		return redactPlain(text)
	}
	if doc, ok := redactJSON(text, depth); ok {
		return doc
	}
	var out, plain strings.Builder
	flush := func() {
		out.WriteString(redactEscaped(plain.String(), depth))
		plain.Reset()
	}
	for line := range strings.Lines(text) {
		if doc, ok := redactJSON(line, depth); ok {
			flush()
			out.WriteString(doc)
			if strings.HasSuffix(line, "\n") {
				out.WriteByte('\n')
			}
			continue
		}
		plain.WriteString(line)
	}
	flush()
	return out.String()
}

func storable(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", "")
}

// Text is the start of text, redacted.
func Text(text string) Part {
	text = storable(text)
	if doc, ok := redactJSON(text, redactDepth); ok {
		return Bound(doc, false)
	}
	return Bound(Clean(safetext.Truncate(text, scanMaxBytes)), len(text) > scanMaxBytes)
}

// Bound shortens text Clean has already redacted. cut says more is missing.
func Bound(clean string, cut bool) Part {
	return Part{Text: safetext.Truncate(clean, api.AgentRunContentPartMaxBytes), Truncated: cut || len(clean) > api.AgentRunContentPartMaxBytes}
}

// CutSlackBytes is what Tail may drop from text whose start is gone, on top
// of the part it returns.
const CutSlackBytes = 4 << 10

// Tail is the end of text, redacted. cut says earlier text is already gone,
// possibly half a secret, which no rule recognizes: the text then starts at
// its next line, or its next word when that line is long.
func Tail(text string, cut bool) Part {
	clean := CleanTail(text, cut)
	return Part{Text: safetext.TruncateTail(clean, api.AgentRunContentPartMaxBytes), Truncated: cut || len(clean) > api.AgentRunContentPartMaxBytes}
}

// CleanTail is Clean for text whose start may be gone, as in Tail, at its
// full length.
func CleanTail(text string, cut bool) string {
	if cut {
		text = dropCutStart(text)
	}
	return Clean(text)
}

func dropCutStart(text string) string {
	// The rest of a PEM block whose BEGIN line is gone.
	if end := strings.Index(text, "-----END "); end >= 0 && !strings.Contains(text[:end], "-----BEGIN ") {
		text = text[end:]
	}
	head := text[:min(len(text), CutSlackBytes)]
	if i := strings.IndexByte(head, '\n'); i >= 0 {
		return text[i+1:]
	}
	if i := strings.IndexAny(text[len(head):], WordEnds); i >= 0 {
		return text[len(head)+i+1:]
	}
	return ""
}

// WordEnds are the characters text is cut at when a line is too long to be
// kept whole. No published key format contains one.
const WordEnds = " \t\r\n\",;"

// secretKey matches the JSON keys, as snakeKey writes them, whose value is a
// credential whatever it looks like. It covers the names pkg/redact's
// secret_value rule finds in plain text.
var secretKey = regexp.MustCompile(`(?:password|passwd|passphrase|secret|credential|apikey|secretkey|accesskey|privatekey)s?$|` +
	`(?:^|[_\-. ])(?:pwd|token|authorization|cookies?|(?:api|access|private|secret)[_\-. ]?keys?)$|` +
	`(?:access|refresh|auth|id|session|bearer)token$`)

var camelHump = regexp.MustCompile(`([a-z0-9])([A-Z])|([A-Z])([A-Z][a-z])`)

// snakeKey is key in lower case with its camelCase words separated.
func snakeKey(key string) string {
	return strings.ToLower(camelHump.ReplaceAllString(key, "${1}${3}_${2}${4}"))
}

const redactedValue = "[REDACTED:secret_value]"

// redactJSON redacts a JSON object or array: its keys, every string and
// number, and whatever is under a secret-named key.
func redactJSON(text string, depth int) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" || (text[0] != '{' && text[0] != '[') {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return "", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false // more follows the document
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(redactValue(v, depth-1)) != nil {
		return "", false
	}
	return strings.TrimSuffix(out.String(), "\n"), true
}

func redactValue(v any, depth int) any {
	switch v := v.(type) {
	case string:
		if IsBlob(v) {
			return Blob(v)
		}
		return clean(storable(v), depth)
	case json.Number:
		if clean := redactPlain(v.String()); clean != v.String() {
			return clean
		}
	case []any:
		for i := range v {
			v[i] = redactValue(v[i], depth)
		}
	case map[string]any:
		return redactObject(v, depth)
	}
	return v
}

func redactObject(v map[string]any, depth int) map[string]any {
	out := make(map[string]any, len(v))
	named := secretPair(v)
	for _, key := range slices.Sorted(maps.Keys(v)) {
		value := v[key]
		if hasValue(value) && (key == named || secretKey.MatchString(snakeKey(key))) {
			value = redactedValue
		} else {
			value = redactValue(value, depth)
		}
		name := clean(storable(key), 1)
		for n := 2; ; n++ { // two keys may read the same once redacted
			if _, taken := out[name]; !taken {
				break
			}
			name = fmt.Sprintf("%s (%d)", clean(storable(key), 1), n)
		}
		out[name] = value
	}
	return out
}

// secretPair returns the key that holds the value of a secret-named pair,
// such as {"name":"DB_PASSWORD","value":"…"}.
func secretPair(v map[string]any) string {
	for _, keys := range [][2]string{{"name", "value"}, {"Name", "Value"}, {"key", "value"}, {"Key", "Value"}} {
		if name, ok := v[keys[0]].(string); ok && secretKey.MatchString(snakeKey(name)) {
			return keys[1]
		}
	}
	return ""
}

// hasValue reports whether v can hold a credential.
func hasValue(v any) bool {
	switch v := v.(type) {
	case string:
		return v != ""
	case json.Number:
		return true
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return false
}

// IsBlob reports whether s is file data rather than text: a base64 data URL,
// or a long unbroken base64 string.
func IsBlob(s string) bool {
	if strings.HasPrefix(s, "data:") {
		head, _, found := strings.Cut(s[:min(len(s), 256)], ",")
		if found && strings.HasSuffix(head, ";base64") {
			return true
		}
	}
	return len(s) >= blobMinBytes && strings.Trim(s, base64Alphabet) == ""
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=-_"

// Blob names file data by its size in place of its bytes.
func Blob(s string) string { return fmt.Sprintf("[%d bytes of data]", len(s)) }

// DayLimits are api.AgentRunContentDayMaxBytes keyed by plan name, as the
// statements that append content take them.
func DayLimits() (plans []string, maxBytes []int64) {
	for _, plan := range api.Plans {
		plans = append(plans, string(plan))
		maxBytes = append(maxBytes, api.AgentRunContentDayMaxBytes[plan.PlanIndex()])
	}
	return plans, maxBytes
}
