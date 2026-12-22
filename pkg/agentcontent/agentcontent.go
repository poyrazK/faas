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
	"fmt"
	"regexp"
	"slices"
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

// Redact replaces credentials and personal data in text, and returns it
// storable: valid UTF-8 without NUL bytes.
func Redact(text string) string {
	text = storable(text)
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

func storable(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", "")
}

// Text is the start of text, redacted. A JSON object or array is redacted
// value by value: an escape such as \n beside a secret would hide it.
func Text(text string) Part {
	if clean, ok := redactJSON([]byte(text)); ok {
		return bound(clean, false)
	}
	text = storable(text)
	cut := len(text) > scanMaxBytes
	return bound(Redact(safetext.Truncate(text, scanMaxBytes)), cut)
}

// Tail is the end of text, redacted. cut says earlier text is already gone.
func Tail(text string, cut bool) Part {
	clean := Redact(text)
	return Part{Text: safetext.TruncateTail(clean, api.AgentRunContentPartMaxBytes), Truncated: cut || len(clean) > api.AgentRunContentPartMaxBytes}
}

func bound(clean string, cut bool) Part {
	return Part{Text: safetext.Truncate(clean, api.AgentRunContentPartMaxBytes), Truncated: cut || len(clean) > api.AgentRunContentPartMaxBytes}
}

// secretKey matches the JSON keys whose value is a credential whatever it
// looks like.
var secretKey = regexp.MustCompile(`(?i)(?:^|[_\-.])(?:password|passwd|secret|token|authorization|cookie|api[_\-]?key|private[_\-]?key)$|apikey$|(?:access|refresh|auth|id)token$|clientsecret$`)

// redactJSON redacts every string and number of a JSON object or array, and
// each string under a secret-named key.
func redactJSON(raw []byte) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || (raw[0] != '{' && raw[0] != '[') {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.More() {
		return "", false
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(redactValue(v)) != nil {
		return "", false
	}
	return strings.TrimSuffix(out.String(), "\n"), true
}

func redactValue(v any) any {
	switch v := v.(type) {
	case string:
		if IsBlob(v) {
			return Blob(v)
		}
		return Redact(v)
	case json.Number:
		if clean := Redact(v.String()); clean != v.String() {
			return clean
		}
	case []any:
		for i := range v {
			v[i] = redactValue(v[i])
		}
	case map[string]any:
		for key := range v {
			if text, ok := v[key].(string); ok && text != "" && secretKey.MatchString(key) {
				v[key] = "[REDACTED:secret_value]"
				continue
			}
			v[key] = redactValue(v[key])
		}
	}
	return v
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
	return len(s) >= blobMinBytes && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+/=-_", r))
	}) < 0
}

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
