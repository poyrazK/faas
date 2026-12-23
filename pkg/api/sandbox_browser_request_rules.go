package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Sandbox browser request control (ADR-20261214102716).

// Request rule actions (§1).
const (
	SandboxBrowserRequestRuleBlock  = "block"
	SandboxBrowserRequestRuleModify = "modify"
	SandboxBrowserRequestRuleMock   = "mock"
)

// SandboxBrowserRequestRuleActions are the actions a rule may take.
var SandboxBrowserRequestRuleActions = []string{
	SandboxBrowserRequestRuleBlock, SandboxBrowserRequestRuleModify, SandboxBrowserRequestRuleMock}

// SandboxBrowserRequestResourceTypes are the resource types a rule may
// match, as Chromium names them in lower case.
var SandboxBrowserRequestResourceTypes = []string{
	"document", "stylesheet", "image", "media", "font", "script",
	"xhr", "fetch", "websocket", "manifest", "other"}

// SandboxBrowserRequestRulePresetID is the id of the block rule
// block_resource_types becomes, after the caller's rules (§1).
const SandboxBrowserRequestRulePresetID = "preset"

// Problem codes (§3, §8, Consequences).
const (
	CodeSandboxBrowserRequestRulesUnavailable = "sandbox_browser_request_rules_unavailable"
	CodeSandboxBrowserRequestRulesPending     = "sandbox_browser_request_rules_pending"
	CodeSandboxBrowserRequestRulesUnsupported = "sandbox_browser_request_rules_unsupported"
	CodeSandboxBrowserRequestRuleSecret       = "sandbox_browser_request_rule_secret"
	CodeSandboxBrowserRequestRulesNotRunning  = "sandbox_browser_request_rules_not_running"
	CodeSandboxBrowserRequestRulesFailed      = "sandbox_browser_request_rules_failed"
)

// ErrSandboxBrowserRequestRulesUnavailable refuses request rules while
// FAAS_SANDBOX_BROWSER_REQUEST_RULES is off (§8): an older guest or vmmd
// would drop them rather than refuse them.
func ErrSandboxBrowserRequestRulesUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxBrowserRequestRulesUnavailable,
		"Browser request rules are not available",
		"blocking, changing and mocking a browser session's requests is not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}

// SandboxBrowserActionRequestRules is the action kind the live route queues
// (§3). It is not one of SandboxBrowserActionKinds: callers change rules
// through the route, never as a posted action.
const SandboxBrowserActionRequestRules = "request_rules"

// SandboxBrowserRequestRulesAction is a request_rules action's fields: Get
// reads the guest's list and hits; otherwise Rules (the effective list)
// replaces it at Revision.
type SandboxBrowserRequestRulesAction struct {
	Get      bool                        `json:"get,omitempty"`
	Revision int64                       `json:"revision,omitempty"`
	Rules    []SandboxBrowserRequestRule `json:"rules,omitempty"`
	// Resync replaces the guest's rules whatever revision it holds: a
	// session restored from a fork's or checkpoint's capture holds the
	// rules of the capture's time, which may carry any revision (§3). Only
	// the store queues one; the HTTP API never takes it.
	Resync bool `json:"resync,omitempty"`
}

// ValidateSandboxBrowserRequestRulesAction says why a is not a
// request_rules action's fields, or "".
func ValidateSandboxBrowserRequestRulesAction(a *SandboxBrowserRequestRulesAction) string {
	switch {
	case a == nil:
		return "request_rules needs its rules or get"
	case a.Get:
		if a.Revision != 0 || a.Rules != nil || a.Resync {
			return "request_rules get takes no rules"
		}
		return ""
	case a.Revision < 1:
		return "request_rules needs a revision of 1 or more"
	}
	// The effective list may hold the preset rule, which the caller's
	// rules can't: check it as the guest gets it. It is only ever the last
	// rule, as Effective builds it, so nothing else hides under its id.
	var own []SandboxBrowserRequestRule
	var preset []string
	for i, r := range a.Rules {
		if r.ID != SandboxBrowserRequestRulePresetID {
			own = append(own, r)
			continue
		}
		want := SandboxBrowserRequestRule{ID: SandboxBrowserRequestRulePresetID, Action: SandboxBrowserRequestRuleBlock, ResourceTypes: r.ResourceTypes}
		if i != len(a.Rules)-1 || len(r.ResourceTypes) == 0 || !reflect.DeepEqual(r, want) {
			return "the preset rule is the last rule and blocks resource_types only"
		}
		preset = r.ResourceTypes
	}
	if p := ValidateSandboxBrowserRequestRules(SandboxBrowserRequestRules{RequestRules: own, BlockResourceTypes: preset}); p != nil {
		return p.Detail
	}
	return ""
}

// SandboxBrowserRequestRule is one request rule (§1). URL is a glob over the
// whole URL as Playwright's route globs (** any run, * any run without a /,
// the rest literal); ResourceTypes and Methods narrow it. Block takes nothing more;
// modify takes SetHeaders, RemoveHeaders and RedirectURL; mock takes Status,
// Headers and at most one of Body, BodyBase64 and BodyPath.
type SandboxBrowserRequestRule struct {
	ID            string            `json:"id"`
	URL           string            `json:"url,omitempty"`
	ResourceTypes []string          `json:"resource_types,omitempty"`
	Methods       []string          `json:"methods,omitempty"`
	Action        string            `json:"action"`
	SetHeaders    map[string]string `json:"set_headers,omitempty"`
	RemoveHeaders []string          `json:"remove_headers,omitempty"`
	RedirectURL   string            `json:"redirect_url,omitempty"`
	Status        int               `json:"status,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	Body          string            `json:"body,omitempty"`
	BodyBase64    string            `json:"body_base64,omitempty"`
	BodyPath      string            `json:"body_path,omitempty"`
}

// SandboxBrowserRequestRules is a session's rule list as create and the
// live route take it (§3): the caller's rules and the resource-type preset.
type SandboxBrowserRequestRules struct {
	RequestRules       []SandboxBrowserRequestRule `json:"request_rules,omitempty"`
	BlockResourceTypes []string                    `json:"block_resource_types,omitempty"`
}

// Empty reports whether r has no rules at all.
func (r SandboxBrowserRequestRules) Empty() bool {
	return len(r.RequestRules) == 0 && len(r.BlockResourceTypes) == 0
}

// Effective is the ordered list the guest applies: the caller's rules, then
// the preset's block rule when there is one.
func (r SandboxBrowserRequestRules) Effective() []SandboxBrowserRequestRule {
	out := slices.Clone(r.RequestRules)
	if len(r.BlockResourceTypes) > 0 {
		out = append(out, SandboxBrowserRequestRule{
			ID: SandboxBrowserRequestRulePresetID, Action: SandboxBrowserRequestRuleBlock,
			ResourceTypes: slices.Clone(r.BlockResourceTypes)})
	}
	return out
}

// SandboxBrowserRequestRuleHits is a rule and the requests it handled since
// the session started (§5).
type SandboxBrowserRequestRuleHits struct {
	ID   string `json:"id"`
	Hits int64  `json:"hits"`
}

// SandboxBrowserRequestRulesView is GET and PUT
// /v1/sandboxes/{id}/browser/request-rules: the stored list, its revision,
// the one the guest runs and each rule's hits when the guest answered.
type SandboxBrowserRequestRulesView struct {
	SandboxBrowserRequestRules
	Revision        int64                           `json:"revision"`
	AppliedRevision int64                           `json:"applied_revision"`
	Hits            []SandboxBrowserRequestRuleHits `json:"hits,omitempty"`
}

var (
	sandboxRequestRuleIDRE     = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
	sandboxRequestHeaderNameRE = regexp.MustCompile(`^[!#$%&'*+.^_` + "`" + `|~0-9A-Za-z-]{1,256}$`)
	sandboxRequestMethodRE     = regexp.MustCompile(`^[A-Z]{1,16}$`)
	// A secret header's value is one placeholder, after at most a scheme
	// word ("Bearer ") or a cookie name ("sid="), so no literal secret rides
	// beside it (§2).
	sandboxCredentialInValueRE = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9-]{0,31} |[A-Za-z0-9_.-]{1,64}=)?gregale_ph_[a-z2-7]{32}$`)
)

// sandboxRequestFixedHeaders can't be set or removed by a rule (§1).
var sandboxRequestFixedHeaders = []string{
	"host", "content-length", "transfer-encoding", "connection", "keep-alive",
	"proxy-connection", "te", "trailer", "upgrade"}

// sandboxRequestSecretHeaders and sandboxRequestSecretWords are the network
// capture's secret header names (ADR-20261206083500 §2, amendment 1); the
// guest's secretHeader keeps the same lists.
var (
	sandboxRequestSecretHeaders = []string{"cookie", "set-cookie", "authorization", "proxy-authorization",
		"x-api-key", "x-auth-token", "x-csrf-token"}
	sandboxRequestSecretWords = []string{"token", "secret", "password", "passwd", "session", "auth", "key",
		"signature", "credential", "csrf", "xsrf"}
)

// SandboxBrowserSecretHeader reports whether the capture redacts a header
// named name, so a rule may set it only to a credential placeholder (§2).
func SandboxBrowserSecretHeader(name string) bool {
	n := strings.ToLower(name)
	if slices.Contains(sandboxRequestSecretHeaders, n) {
		return true
	}
	for _, w := range sandboxRequestSecretWords {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// SandboxBrowserRequestRulesProblem is a rule list's validation failure:
// Code is invalid_request, or CodeSandboxBrowserRequestRuleSecret for a
// literal secret in a header.
type SandboxBrowserRequestRulesProblem struct {
	Code   string
	Detail string
}

// ValidateSandboxBrowserRequestRules says why r is not a rule list a
// session may run, or nil. Store, apid and vmmd apply the same rules.
func ValidateSandboxBrowserRequestRules(r SandboxBrowserRequestRules) *SandboxBrowserRequestRulesProblem {
	bad := func(format string, a ...any) *SandboxBrowserRequestRulesProblem {
		return &SandboxBrowserRequestRulesProblem{Code: "invalid_request", Detail: fmt.Sprintf(format, a...)}
	}
	if n := len(r.Effective()); n > SandboxBrowserRequestRulesMax {
		return bad("request_rules holds at most %d rules (block_resource_types counts as one), got %d; see %s",
			SandboxBrowserRequestRulesMax, n, SandboxBrowserDocsURL)
	}
	if p := validResourceTypes("block_resource_types", r.BlockResourceTypes); p != "" {
		return bad("%s", p)
	}
	seen := map[string]bool{}
	for i, rule := range r.RequestRules {
		where := fmt.Sprintf("request_rules[%d]", i)
		if !sandboxRequestRuleIDRE.MatchString(rule.ID) || rule.ID == SandboxBrowserRequestRulePresetID {
			return bad("%s.id is 1-64 of a-z, 0-9, _ and - (and not %q)", where, SandboxBrowserRequestRulePresetID)
		}
		if seen[rule.ID] {
			return bad("%s.id %q is used twice", where, rule.ID)
		}
		seen[rule.ID] = true
		if p := validateRequestRule(where, rule); p != nil {
			return p
		}
	}
	b, err := json.Marshal(r.Effective())
	if err != nil {
		return bad("request_rules: %v", err)
	}
	if len(b) > SandboxBrowserRequestRulesMaxBytes {
		return bad("request_rules is at most %d bytes as JSON, got %d; put large mock bodies in a /workspace file (body_path); see %s",
			SandboxBrowserRequestRulesMaxBytes, len(b), SandboxBrowserDocsURL)
	}
	return nil
}

func validateRequestRule(where string, rule SandboxBrowserRequestRule) *SandboxBrowserRequestRulesProblem {
	bad := func(format string, a ...any) *SandboxBrowserRequestRulesProblem {
		return &SandboxBrowserRequestRulesProblem{Code: "invalid_request", Detail: where + "." + fmt.Sprintf(format, a...)}
	}
	switch {
	case rule.URL == "" && len(rule.ResourceTypes) == 0:
		return bad("url is required unless resource_types is set")
	case utf8.RuneCountInString(rule.URL) > SandboxBrowserRequestRuleGlobMaxChars:
		return bad("url is at most %d characters", SandboxBrowserRequestRuleGlobMaxChars)
	case strings.ContainsAny(rule.URL, " \t\r\n\x00"):
		return bad("url holds no spaces or control characters")
	}
	if p := validResourceTypes("resource_types", rule.ResourceTypes); p != "" {
		return bad("%s", p)
	}
	for _, m := range rule.Methods {
		if !sandboxRequestMethodRE.MatchString(m) {
			return bad("methods holds upper-case HTTP methods, got %q", m)
		}
	}
	modify := rule.SetHeaders != nil || rule.RemoveHeaders != nil || rule.RedirectURL != ""
	mock := rule.Status != 0 || rule.Headers != nil || rule.Body != "" || rule.BodyBase64 != "" || rule.BodyPath != ""
	switch rule.Action {
	case SandboxBrowserRequestRuleBlock:
		if modify || mock {
			return bad("action block takes no headers, redirect, status or body")
		}
	case SandboxBrowserRequestRuleModify:
		if mock {
			return bad("action modify takes set_headers, remove_headers and redirect_url, not a status or body")
		}
		if !modify {
			return bad("action modify needs set_headers, remove_headers or redirect_url")
		}
		return validateModify(bad, rule)
	case SandboxBrowserRequestRuleMock:
		if modify {
			return bad("action mock takes status, headers and a body, not set_headers, remove_headers or redirect_url")
		}
		return validateMock(bad, rule)
	default:
		return bad("action is one of %s", strings.Join(SandboxBrowserRequestRuleActions, ", "))
	}
	return nil
}

func validateModify(bad func(string, ...any) *SandboxBrowserRequestRulesProblem, rule SandboxBrowserRequestRule) *SandboxBrowserRequestRulesProblem {
	if p := validHeaders(bad, "set_headers", rule.SetHeaders, true); p != nil {
		return p
	}
	if len(rule.RemoveHeaders) > SandboxBrowserRequestRuleHeadersMax {
		return bad("remove_headers holds at most %d names", SandboxBrowserRequestRuleHeadersMax)
	}
	for _, name := range rule.RemoveHeaders {
		if !sandboxRequestHeaderNameRE.MatchString(name) || slices.Contains(sandboxRequestFixedHeaders, strings.ToLower(name)) {
			return bad("remove_headers can't hold %q", name)
		}
	}
	if rule.RedirectURL != "" {
		u, err := url.Parse(rule.RedirectURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			len(rule.RedirectURL) > SandboxBrowserRequestRuleGlobMaxChars || strings.ContainsAny(rule.RedirectURL, " \t\r\n") {
			return bad("redirect_url is an absolute http or https URL")
		}
	}
	return nil
}

func validateMock(bad func(string, ...any) *SandboxBrowserRequestRulesProblem, rule SandboxBrowserRequestRule) *SandboxBrowserRequestRulesProblem {
	if rule.Status != 0 && (rule.Status < 100 || rule.Status > 599) {
		return bad("status is 100-599, got %d", rule.Status)
	}
	if p := validHeaders(bad, "headers", rule.Headers, false); p != nil {
		return p
	}
	sources := 0
	for _, s := range []string{rule.Body, rule.BodyBase64, rule.BodyPath} {
		if s != "" {
			sources++
		}
	}
	if sources > 1 {
		return bad("body, body_base64 and body_path are exclusive")
	}
	switch {
	case rule.BodyBase64 != "":
		b, err := base64.StdEncoding.DecodeString(rule.BodyBase64)
		if err != nil {
			return bad("body_base64 is not standard base64")
		}
		if len(b) > SandboxBrowserRequestRuleMockBodyMaxBytes {
			return bad("body_base64 decodes to at most %d bytes, got %d; use body_path for larger bodies",
				SandboxBrowserRequestRuleMockBodyMaxBytes, len(b))
		}
	case len(rule.Body) > SandboxBrowserRequestRuleMockBodyMaxBytes:
		return bad("body is at most %d bytes, got %d; use body_path for larger bodies",
			SandboxBrowserRequestRuleMockBodyMaxBytes, len(rule.Body))
	case rule.Body != "" && !utf8.ValidString(rule.Body):
		return bad("body is UTF-8 text; send binary bodies as body_base64")
	case rule.BodyPath != "" && !ValidSandboxUploadPath(rule.BodyPath):
		return bad("body_path is a clean absolute path under /workspace")
	}
	return nil
}

func validHeaders(bad func(string, ...any) *SandboxBrowserRequestRulesProblem, field string, h map[string]string, request bool) *SandboxBrowserRequestRulesProblem {
	if len(h) > SandboxBrowserRequestRuleHeadersMax {
		return bad("%s holds at most %d headers", field, SandboxBrowserRequestRuleHeadersMax)
	}
	for name, value := range h {
		switch {
		case !sandboxRequestHeaderNameRE.MatchString(name):
			return bad("%s has an invalid header name %q", field, name)
		case request && slices.Contains(sandboxRequestFixedHeaders, strings.ToLower(name)):
			return bad("%s can't set %s", field, http.CanonicalHeaderKey(name))
		case utf8.RuneCountInString(value) > SandboxBrowserRequestRuleHeaderValueMaxChars:
			return bad("%s.%s is at most %d characters", field, name, SandboxBrowserRequestRuleHeaderValueMaxChars)
		case strings.ContainsAny(value, "\r\n\x00"):
			return bad("%s.%s holds no line breaks", field, name)
		case request && SandboxBrowserSecretHeader(name) && !sandboxCredentialInValueRE.MatchString(value):
			return &SandboxBrowserRequestRulesProblem{Code: CodeSandboxBrowserRequestRuleSecret, Detail: fmt.Sprintf(
				"%s.%s carries a secret, so its value must be a brokered credential's placeholder "+
					"(gregale_ph_..., optionally after a scheme such as \"Bearer \" or a cookie name such as \"sid=\"), "+
					"which the egress gateway swaps for the value; a literal secret would be "+
					"stored and shown on reads; see %s", field, name, SandboxBrowserDocsURL)}
		}
	}
	return nil
}

func validResourceTypes(field string, types []string) string {
	for _, t := range types {
		if !slices.Contains(SandboxBrowserRequestResourceTypes, t) {
			return fmt.Sprintf("%s holds %s, got %q", field, strings.Join(SandboxBrowserRequestResourceTypes, ", "), t)
		}
	}
	return ""
}
