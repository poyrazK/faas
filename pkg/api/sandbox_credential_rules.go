package api

// adr: 20261224200000 §3-§6 — credential request rules, and the npm, model,
// forward and rules uses of a sandbox credential.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// More SandboxCredential uses (ADR-20261224200000).
const (
	// SandboxCredentialUseNPM sends a registry token with package reads; the
	// guest needs no variable and no .npmrc.
	SandboxCredentialUseNPM = "npm"
	// SandboxCredentialUseModel gives the session one AI gateway integration
	// of the account: the SDK's base URL and a placeholder key.
	SandboxCredentialUseModel = "model"
	// SandboxCredentialUseForward sends chosen requests to the customer's
	// own HTTPS service, with placeholders and never a value.
	SandboxCredentialUseForward = "forward"
	// SandboxCredentialUseRules holds no value: only the requests its rules
	// allow reach its hosts, whichever credentials go with them.
	SandboxCredentialUseRules = "rules"
)

// SandboxForwardSignature signs a forwarded request, so its service knows
// Gregale sent it: v1= and the hex HMAC-SHA256, keyed with the forward's
// value, of v1, the request ID, the timestamp (Unix seconds), the session,
// the method and the URL the sandbox asked for, joined by newlines. The body
// streams, so it is not signed; TLS to the service protects it.
func SandboxForwardSignature(key, id, timestamp, sandboxID, method, requestURL string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(strings.Join([]string{"v1", id, timestamp, sandboxID, method, requestURL}, "\n")))
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// SandboxNPMRegistryHost is where an npm credential goes by default.
const SandboxNPMRegistryHost = "registry.npmjs.org"

// SandboxModelHost is the AI gateway's public host, where a model credential
// goes.
const SandboxModelHost = "ai.gregale.dev"

// SandboxRequestRulesFeature marks a sealed credential set and a broker
// registration that need request rules, npm or forwarding. A node from
// before them finds no placeholder in the marker and refuses the session.
const SandboxRequestRulesFeature = "request_rules"

// SandboxCredentialRule is one kind of request a credential allows. Every
// part that is set must match.
type SandboxCredentialRule struct {
	// Methods are HTTP methods in capitals; empty allows every method.
	Methods []string `json:"methods,omitempty"`
	// Paths are absolute paths, matched one segment at a time: * is one
	// segment and a final ** is the rest. Empty allows every path.
	Paths []string `json:"paths,omitempty"`
	// Query and Headers name parameters that must be sent with exactly the
	// value given.
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

var sandboxRuleMethodRE = regexp.MustCompile(`^[A-Z]{1,16}$`)

// ValidSandboxRulePath reports whether p is a rule path: absolute, no dot or
// empty segments, * only as a whole segment, ** only as the last.
func ValidSandboxRulePath(p string) bool {
	if len(p) > SandboxCredentialRulePathMaxBytes || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "?#\\") {
		return false
	}
	segs := strings.Split(p[1:], "/")
	for i, raw := range segs {
		s, err := url.PathUnescape(raw)
		last := i == len(segs)-1
		if err != nil || s == "." || s == ".." || s == "" && !last || raw == "**" && !last ||
			strings.Contains(raw, "*") && raw != "*" && raw != "**" {
			return false
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return false
			}
		}
	}
	return true
}

// ValidateSandboxCredentialRules checks the rules at names, answering the
// first problem.
func ValidateSandboxCredentialRules(at string, rules []SandboxCredentialRule) *Problem {
	if len(rules) > SandboxCredentialRulesMax {
		return ErrValidation(fmt.Sprintf("%s takes at most %d rules; it has %d", at, SandboxCredentialRulesMax, len(rules))).
			WithLimit(int64(SandboxCredentialRulesMax), int64(len(rules))).WithDocs(SandboxCredentialsDocsURL)
	}
	for i, r := range rules {
		at := fmt.Sprintf("%s[%d]", at, i)
		if len(r.Methods)+len(r.Paths)+len(r.Query)+len(r.Headers) == 0 {
			return ErrValidation(at + " is empty; give methods, paths, query or headers")
		}
		if n := max(len(r.Methods), len(r.Paths), len(r.Query), len(r.Headers)); n > SandboxCredentialRuleItemsMax {
			return ErrValidation(fmt.Sprintf("%s takes at most %d of each of methods, paths, query and headers", at, SandboxCredentialRuleItemsMax)).
				WithLimit(int64(SandboxCredentialRuleItemsMax), int64(n)).WithDocs(SandboxCredentialsDocsURL)
		}
		for _, m := range r.Methods {
			if !sandboxRuleMethodRE.MatchString(m) || m == "CONNECT" {
				return ErrValidation(fmt.Sprintf("%s.methods: %q must be an HTTP method in capitals", at, m))
			}
		}
		for _, p := range r.Paths {
			if !ValidSandboxRulePath(p) {
				return ErrValidation(fmt.Sprintf("%s.paths: %q must be an absolute path of at most %d bytes; * is one whole segment and "+
					"a final ** is the rest", at, p, SandboxCredentialRulePathMaxBytes))
			}
		}
		for k, v := range r.Query {
			if k == "" || len(k) > SandboxCredentialFieldNameMaxBytes || len(v) > SandboxCredentialRulePathMaxBytes {
				return ErrValidation(at + ".query needs a parameter name and a value of at most 256 bytes")
			}
		}
		for k, v := range r.Headers {
			if !sandboxCredentialHeaderPattern.MatchString(k) || strings.EqualFold(k, "Host") || len(v) > SandboxCredentialRulePathMaxBytes {
				return ErrValidation(at + ".headers needs a header name other than Host and a value of at most 256 bytes")
			}
		}
	}
	return nil
}

// ValidSandboxForwardURL is a forward credential's destination: an https URL
// of a DNS name, without credentials, query or fragment.
func ValidSandboxForwardURL(raw string) bool {
	if raw == "" || len(raw) > SandboxForwardURLMaxBytes {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		strings.HasPrefix(u.Hostname(), "*.") || !ValidSandboxCredentialHost(u.Hostname()) || !SandboxWebHost(u.Hostname()) {
		return false
	}
	p := u.Path
	return (u.Port() == "" || u.Port() == "443") && !strings.Contains(p, "//") && !slices.Contains(strings.Split(p, "/"), "..")
}

// NeedsRequestRules reports whether c needs a node that knows request rules,
// npm or forwarding.
func (c SandboxCredential) NeedsRequestRules() bool {
	return len(c.Allow) > 0 || c.Use == SandboxCredentialUseNPM || c.Use == SandboxCredentialUseModel ||
		c.Use == SandboxCredentialUseForward || c.Use == SandboxCredentialUseRules
}

// HasNoValue reports whether c is rules alone, with nothing to seal.
func (c SandboxCredential) HasNoValue() bool { return c.Use == SandboxCredentialUseRules }

// WithDefaults fills what a use implies: an npm credential's registry.
func (c SandboxCredential) WithDefaults() SandboxCredential {
	if c.Use == SandboxCredentialUseNPM && len(c.Hosts) == 0 {
		c.Hosts = []string{SandboxNPMRegistryHost}
	}
	return c
}

// validateSandboxSpecialCredential checks an npm, model, forward or rules
// credential: the fields that belong to its use, and no others.
func validateSandboxSpecialCredential(at string, c SandboxCredential) *Problem {
	if c.Env != "" || c.Name != "" || c.TOTP || len(c.Headers) > 0 || len(c.Query) > 0 {
		return ErrValidation(fmt.Sprintf("%s: a credential with use %s takes no env, name, totp, headers or query", at, c.Use))
	}
	if (c.URL != "") != (c.Use == SandboxCredentialUseForward) {
		return ErrValidation(at + ".url goes with use forward, which needs it")
	}
	if (c.Integration != "") != (c.Use == SandboxCredentialUseModel) {
		return ErrValidation(at + ".integration goes with use model, which needs it")
	}
	switch c.Use {
	case SandboxCredentialUseRules:
		if len(c.Allow) == 0 {
			return ErrValidation(at + ".allow: use rules needs the requests its hosts take; to close a host, use network.deny")
		}
		if c.Secret != nil || c.Value != "" {
			return ErrValidation(at + ": use rules takes no secret or value; to narrow a credential, give that credential allow")
		}
	case SandboxCredentialUseNPM:
		if len(c.Allow) > 0 {
			return ErrValidation(at + ": use npm takes no allow; its token goes only with package reads")
		}
		for _, h := range c.Hosts {
			if strings.HasPrefix(h, "*.") {
				return ErrValidation(at + ".hosts: name each npm registry host; use npm takes no *. host")
			}
		}
	case SandboxCredentialUseModel:
		if _, err := uuid.Parse(c.Integration); err != nil {
			return ErrValidation(at + ".integration must be the id of an AI integration")
		}
		if len(c.Hosts) > 0 || len(c.Allow) > 0 {
			return ErrValidation(at + ": use model takes no hosts or allow; it goes to its integration only")
		}
		if c.Value != "" && !strings.HasPrefix(c.Value, OutboundAIAccessTokenPrefix) {
			return ErrValidation(at + ".value must be an AI gateway access token (gregale ai tokens create), not a provider key")
		}
	case SandboxCredentialUseForward:
		if !ValidSandboxForwardURL(c.URL) {
			return ErrValidation(at + ".url must be an https URL of a public DNS name on port 443, without credentials, query or fragment")
		}
		for i, r := range c.Allow {
			if len(r.Query) > 0 || len(r.Headers) > 0 {
				return ErrValidation(fmt.Sprintf("%s.allow[%d]: a forward is chosen by methods and paths; the sandbox controls its query and headers", at, i))
			}
		}
	}
	return nil
}
