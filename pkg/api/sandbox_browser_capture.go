package api

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Sandbox browser network and console capture (ADR-20261206083500).

// The read action kinds of a browser session's capture (§4).
const (
	SandboxBrowserActionNetwork     = "network"
	SandboxBrowserActionConsole     = "console"
	SandboxBrowserActionNetworkBody = "network_body"
	SandboxBrowserActionHAR         = "har"
)

// SandboxBrowserCaptureKinds are the capture read kinds.
var SandboxBrowserCaptureKinds = []string{SandboxBrowserActionNetwork, SandboxBrowserActionConsole,
	SandboxBrowserActionNetworkBody, SandboxBrowserActionHAR}

// SandboxBrowserReadBudgetKinds are the action kinds that count against
// SandboxBrowserCaptureReadsMax rather than the session's action cap: the
// capture reads, and request_rules (ADR-20261214102716 §3), which reads or
// replaces the rules without acting on a page.
var SandboxBrowserReadBudgetKinds = append(slices.Clone(SandboxBrowserCaptureKinds), SandboxBrowserActionRequestRules)

// IsSandboxBrowserReadBudgetKind reports whether kind counts against
// SandboxBrowserCaptureReadsMax.
func IsSandboxBrowserReadBudgetKind(kind string) bool {
	return slices.Contains(SandboxBrowserReadBudgetKinds, kind)
}

// IsSandboxBrowserCaptureKind reports whether kind reads the capture.
func IsSandboxBrowserCaptureKind(kind string) bool {
	return slices.Contains(SandboxBrowserCaptureKinds, kind)
}

// SandboxBrowserConsoleLevels are the levels a console read takes.
var SandboxBrowserConsoleLevels = []string{"all", "warning", "error"}

// SandboxBrowserCapture is a capture read's fields, each kind using its own:
// network's Limit, After, URLContains and ErrorsOnly; console's Limit, After
// and Level; network_body's Entry; har's Path.
type SandboxBrowserCapture struct {
	Limit       int    `json:"limit,omitempty"`
	After       int64  `json:"after,omitempty"`
	URLContains string `json:"url_contains,omitempty"`
	ErrorsOnly  bool   `json:"errors_only,omitempty"`
	Level       string `json:"level,omitempty"`
	Entry       int64  `json:"entry,omitempty"`
	Path        string `json:"path,omitempty"`
}

// ValidSandboxHARPath reports whether p is a path har may write: a clean
// path under /workspace that ends .har.
func ValidSandboxHARPath(p string) bool {
	return ValidSandboxUploadPath(p) && strings.HasSuffix(p, ".har") && len(p) > len("/workspace/.har")
}

// ValidateSandboxBrowserCapture says why c is not a read kind takes, or "".
// Store, apid and vmmd apply the same rules.
func ValidateSandboxBrowserCapture(kind string, c SandboxBrowserCapture) string {
	if c.Limit < 0 || c.Limit > SandboxBrowserCaptureReadMax {
		return fmt.Sprintf("limit must be 1-%d", SandboxBrowserCaptureReadMax)
	}
	if c.After < 0 {
		return "after must be a previous read's next_after, 0 or more"
	}
	switch kind {
	case SandboxBrowserActionNetwork:
		if c.URLContains != "" && (utf8.RuneCountInString(c.URLContains) > SandboxBrowserValueMaxChars ||
			!utf8.ValidString(c.URLContains) || strings.ContainsRune(c.URLContains, 0)) {
			return fmt.Sprintf("url_contains must be at most %d characters", SandboxBrowserValueMaxChars)
		}
	case SandboxBrowserActionConsole:
		if c.Level != "" && !slices.Contains(SandboxBrowserConsoleLevels, c.Level) {
			return "level must be one of " + strings.Join(SandboxBrowserConsoleLevels, ", ")
		}
	case SandboxBrowserActionNetworkBody:
		if c.Entry < 1 {
			return "network_body needs the entry (seq) of a request from a network read"
		}
	case SandboxBrowserActionHAR:
		if c.Path != "" && !ValidSandboxHARPath(c.Path) {
			return "path must be a clean path under /workspace ending .har"
		}
	default:
		return "kind must be one of " + strings.Join(SandboxBrowserCaptureKinds, ", ")
	}
	return ""
}

// SandboxBrowserNetworkEntry is one request a network read returns (§1).
// State is pending, done or failed; header values of secret headers read
// [redacted] (§2).
type SandboxBrowserNetworkEntry struct {
	Seq             int64             `json:"seq"`
	Tab             int               `json:"tab,omitempty"`
	State           string            `json:"state"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	URLTruncated    bool              `json:"url_truncated,omitempty"`
	Type            string            `json:"type,omitempty"`
	Status          int               `json:"status,omitempty"`
	StatusText      string            `json:"status_text,omitempty"`
	MIMEType        string            `json:"mime_type,omitempty"`
	Error           string            `json:"error,omitempty"`
	FromCache       bool              `json:"from_cache,omitempty"`
	Initiator       string            `json:"initiator,omitempty"`
	StartedAt       string            `json:"started_at"`
	DurationMS      float64           `json:"duration_ms,omitempty"`
	EncodedBytes    int64             `json:"encoded_bytes,omitempty"`
	RequestHeaders  map[string]string `json:"request_headers,omitempty"`
	ResponseHeaders map[string]string `json:"response_headers,omitempty"`
	RequestBodySize int64             `json:"request_body_bytes,omitempty"`
	HasBody         bool              `json:"has_body,omitempty"`
}

// SandboxBrowserNetworkPage is a network read's result. Its entries are in
// the order they last changed and NextAfter continues after the last one, so
// a request read while pending is read again once it ends: a reader keeps
// entries by Seq (ADR-20261206083500 amendment 1).
type SandboxBrowserNetworkPage struct {
	Entries   []SandboxBrowserNetworkEntry `json:"entries"`
	NextAfter int64                        `json:"next_after"`
	Dropped   int64                        `json:"dropped"`
	Pending   int                          `json:"pending"`
}

// SandboxBrowserConsoleEntry is one console entry: Source is console (a
// console API call), exception (uncaught) or log (the browser's own).
type SandboxBrowserConsoleEntry struct {
	Seq           int64  `json:"seq"`
	Tab           int    `json:"tab,omitempty"`
	Time          string `json:"time"`
	Level         string `json:"level"`
	Source        string `json:"source"`
	Text          string `json:"text"`
	TextTruncated bool   `json:"text_truncated,omitempty"`
	URL           string `json:"url,omitempty"`
	Line          int    `json:"line,omitempty"`
}

// SandboxBrowserConsolePage is a console read's result.
type SandboxBrowserConsolePage struct {
	Entries   []SandboxBrowserConsoleEntry `json:"entries"`
	NextAfter int64                        `json:"next_after"`
	Dropped   int64                        `json:"dropped"`
}

// SandboxBrowserNetworkBody is a network_body read's result: Body is text,
// or base64 when Encoding says so.
type SandboxBrowserNetworkBody struct {
	Entry     int64  `json:"entry"`
	MIMEType  string `json:"mime_type,omitempty"`
	Encoding  string `json:"encoding"`
	Body      string `json:"body"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SandboxBrowserHAR is a har action's result: the file it wrote.
type SandboxBrowserHAR struct {
	Path    string `json:"path"`
	Entries int    `json:"entries"`
	Bytes   int64  `json:"bytes"`
}
