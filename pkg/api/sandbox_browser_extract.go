package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Sandbox browser structured extraction (ADR-20261210083758).

// SandboxBrowserActionExtract reads the active tab's text and has a model
// on the caller's AI gateway integration answer it as JSON matching the
// caller's schema (§1).
const SandboxBrowserActionExtract = "extract"

// SandboxBrowserExtract is an extract action's arguments (§1).
type SandboxBrowserExtract struct {
	// IntegrationID is one of the account's customer AI integrations; the
	// call runs on its provider key, budgets and caps.
	IntegrationID string `json:"integration_id"`
	// Model is a model the integration serves.
	Model string `json:"model"`
	// Instruction says what to extract, beside the schema.
	Instruction string `json:"instruction,omitempty"`
	// Selector narrows the page to the elements it matches.
	Selector string `json:"selector,omitempty"`
	// Schema is a JSON Schema (draft 2020-12) whose top level is an object.
	Schema json.RawMessage `json:"schema"`
}

// SandboxBrowserExtractPage is what the guest reads for an extract action
// (§2): the page as compact Markdown, its URL and title.
type SandboxBrowserExtractPage struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SandboxBrowserExtractUsage is an extraction's model usage (§4); its cost
// is on the integration's usage, under the sandbox-extract caller.
type SandboxBrowserExtractUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	Calls        int   `json:"calls"`
}

// SandboxBrowserExtracted is an extract action's result (§4).
type SandboxBrowserExtracted struct {
	Data          json.RawMessage            `json:"data"`
	URL           string                     `json:"url"`
	Title         string                     `json:"title,omitempty"`
	PageTruncated bool                       `json:"page_truncated"`
	IntegrationID string                     `json:"integration_id"`
	Model         string                     `json:"model"`
	AIRequestID   string                     `json:"ai_request_id,omitempty"`
	Usage         SandboxBrowserExtractUsage `json:"usage"`
}

// SandboxBrowserExtractFailed is an extract action that ended without data
// (§3): a stable code and why. Detail may quote the model's answer.
type SandboxBrowserExtractFailed struct {
	Code   string                      `json:"code"`
	Detail string                      `json:"detail"`
	Usage  *SandboxBrowserExtractUsage `json:"usage,omitempty"`
}

// Extract action codes (§1–§3). A gateway refusal ends the action with the
// gateway's own outbound_ai_* code.
const (
	CodeSandboxExtractUnavailable     = "sandbox_extract_unavailable"
	CodeSandboxExtractIntegration     = "sandbox_extract_integration_not_found"
	CodeSandboxExtractSelectorNoMatch = "sandbox_extract_selector_no_match"
	CodeSandboxExtractInvalidOutput   = "sandbox_extract_invalid_output"
	CodeSandboxExtractTimeout         = "sandbox_extract_timeout"
	CodeSandboxExtractFailed          = "sandbox_extract_failed"
)

// sandboxExtractIntegrationID is an AI gateway integration ID: a UUID.
var sandboxExtractIntegrationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidateSandboxBrowserExtract says why e is not what kind takes, or "".
// Store, apid and vmmd apply the same rules; apid and outboundd also
// compile the schema (sandboxextract.CompileSchema).
func ValidateSandboxBrowserExtract(kind string, e *SandboxBrowserExtract) string {
	if kind != SandboxBrowserActionExtract {
		if e != nil {
			return kind + " takes no extract"
		}
		return ""
	}
	if e == nil {
		return "extract needs extract.integration_id, extract.model and extract.schema"
	}
	switch {
	case !sandboxExtractIntegrationID.MatchString(e.IntegrationID):
		return "extract.integration_id must be an AI gateway integration ID"
	case e.Model == "" || utf8.RuneCountInString(e.Model) > SandboxBrowserExtractModelMaxChars || !printableLine(e.Model):
		return "extract.model must be 1 to " + strconv.Itoa(SandboxBrowserExtractModelMaxChars) + " printable characters"
	case utf8.RuneCountInString(e.Instruction) > SandboxBrowserExtractInstructionMaxChars || !utf8.ValidString(e.Instruction) ||
		strings.ContainsRune(e.Instruction, 0):
		return "extract.instruction is at most " + strconv.Itoa(SandboxBrowserExtractInstructionMaxChars) + " characters of UTF-8"
	case e.Selector != "" && ValidateSandboxBrowserExtractSelector(e.Selector) != "":
		return ValidateSandboxBrowserExtractSelector(e.Selector)
	}
	return ValidateSandboxJSONSchema("extract.schema", e.Schema)
}

// ValidateSandboxJSONSchema says why schema, the field named field, is not
// a schema an extraction or a desktop run takes, or "": a JSON Schema whose
// top level is an object, within SandboxBrowserExtractSchemaMaxBytes and
// SandboxBrowserExtractSchemaMaxDepth levels.
func ValidateSandboxJSONSchema(field string, schema json.RawMessage) string {
	switch {
	case len(schema) == 0:
		return field + " is a JSON Schema whose top level is an object"
	case len(schema) > SandboxBrowserExtractSchemaMaxBytes:
		return field + " is at most " + strconv.Itoa(SandboxBrowserExtractSchemaMaxBytes) + " bytes"
	case bytes.Contains(schema, []byte(`\u0000`)):
		// Postgres keeps no NUL in jsonb.
		return field + ` has a NUL character (\u0000)`
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(schema, &top); err != nil {
		return field + " is a JSON Schema whose top level is an object"
	}
	if t, ok := top["type"]; !ok || !bytes.Equal(bytes.TrimSpace(t), []byte(`"object"`)) {
		return field + `'s top level must be "type": "object"`
	}
	if jsonDepth(schema) > SandboxBrowserExtractSchemaMaxDepth*2 {
		return field + " nests deeper than " + strconv.Itoa(SandboxBrowserExtractSchemaMaxDepth) + " levels"
	}
	return ""
}

// ValidateSandboxBrowserExtractSelector says why sel is not a selector an
// extract takes, or "": 1 to SandboxBrowserExtractSelectorMaxChars
// printable characters. vmmd checks it again before the guest gets it.
func ValidateSandboxBrowserExtractSelector(sel string) string {
	if sel == "" || utf8.RuneCountInString(sel) > SandboxBrowserExtractSelectorMaxChars || !printableLine(sel) {
		return "extract.selector is a CSS selector of 1 to " + strconv.Itoa(SandboxBrowserExtractSelectorMaxChars) + " printable characters"
	}
	return ""
}

// printableLine reports whether s is UTF-8 with no control characters.
func printableLine(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// jsonDepth is how deep raw's objects and arrays nest. A schema level is an
// object holding properties or items, so a schema nests half as deep.
func jsonDepth(raw []byte) int {
	depth, deepest, inString, escaped := 0, 0, false, false
	for _, c := range raw {
		switch {
		case escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
		case c == '{' || c == '[':
			depth++
			deepest = max(deepest, depth)
		case c == '}' || c == ']':
			depth--
		}
	}
	return deepest
}

// ErrSandboxExtractUnavailable refuses extract while it is switched off on
// this installation (§7).
func ErrSandboxExtractUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxExtractUnavailable, "Browser extraction is not available",
		"browser extract actions are not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}

// ErrSandboxExtractIntegration refuses an extract whose integration is not
// one of the account's customer AI integrations (§1).
func ErrSandboxExtractIntegration(id string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeSandboxExtractIntegration, "AI integration not found",
		"extract.integration_id "+id+" is not one of this account's AI gateway integrations; list them with gregale ai integration list").
		WithDocs(SandboxBrowserDocsURL)
}
