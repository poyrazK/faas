package api

// Request rules of a sandbox's outbound HTTP(S) (ADR-20261226014200).
// apid checks them; the agent egress proxy applies them. They are not
// SandboxBrowserRequestRule, which a browser session applies in its guest.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Request rule actions.
const (
	SandboxRequestAllow   = "allow"
	SandboxRequestBlock   = "block"
	SandboxRequestForward = "forward"
)

// SandboxRequestRule decides what a session may ask of the hosts it names.
// The first rule that matches a request decides it; a request to a named
// host that no rule matches is allowed. Empty Methods and Path match any.
// SetHeaders, on allow only, replaces the request's headers of those names;
// its values are shown back, so a secret belongs in credentials.
type SandboxRequestRule struct {
	Hosts      []string          `json:"hosts"`
	Methods    []string          `json:"methods,omitempty"`
	Path       string            `json:"path,omitempty"`
	Action     string            `json:"action"`
	SetHeaders map[string]string `json:"set_headers,omitempty"`
	// Forward is where action forward sends the request.
	Forward *SandboxRequestForwardTo `json:"forward,omitempty"`
}

var sandboxRequestMethodPattern = regexp.MustCompile(`^[A-Z][A-Z-]{0,31}$`)

// sandboxNetworkRuleFixedHeaders frame a request, name its host or are the
// proxy's: a rule may not set them.
var sandboxNetworkRuleFixedHeaders = map[string]bool{
	"Host": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true, "Upgrade": true, "Te": true,
	"Trailer": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authorization": true, "Proxy-Authenticate": true,
	"Expect": true, "Content-Encoding": true, "Forwarded": true, "X-Forwarded-For": true, "X-Forwarded-Host": true,
	"X-Forwarded-Proto": true, "X-Http-Method": true, "X-Http-Method-Override": true, "X-Method-Override": true,
}

// ValidateSandboxRequestRules checks a session's rules against max, the
// plan's SandboxRequestRulesMax, and answers the first problem.
func ValidateSandboxRequestRules(rules []SandboxRequestRule, max int) *Problem {
	if len(rules) > max {
		return ErrValidation(fmt.Sprintf("network.request_rules takes at most %d rules on this plan; it has %d", max, len(rules))).
			WithLimit(int64(max), int64(len(rules))).WithDocs(PlansDocsURL)
	}
	for i, r := range rules {
		if err := r.check(); err != nil {
			return ErrValidation(fmt.Sprintf("network.request_rules[%d]%s", i, err))
		}
	}
	if n := len(SandboxRequestForwardSecrets(rules)); n > SandboxRequestForwardKeysMax {
		return ErrValidation(fmt.Sprintf("network.request_rules may name at most %d different forward secrets; they name %d", SandboxRequestForwardKeysMax, n)).
			WithLimit(int64(SandboxRequestForwardKeysMax), int64(n))
	}
	raw, err := json.Marshal(rules)
	if err != nil || len(raw) > SandboxRequestRulesMaxBytes {
		return ErrValidation(fmt.Sprintf("network.request_rules takes at most %d bytes together; it has %d", SandboxRequestRulesMaxBytes, len(raw))).
			WithLimit(int64(SandboxRequestRulesMaxBytes), int64(len(raw)))
	}
	return nil
}

func (r SandboxRequestRule) check() error {
	if len(r.Hosts) == 0 || len(r.Hosts) > SandboxCredentialHostsMax {
		return fmt.Errorf(".hosts takes 1 to %d hosts; it has %d", SandboxCredentialHostsMax, len(r.Hosts))
	}
	for _, h := range r.Hosts {
		if !ValidSandboxCredentialHost(h) {
			return fmt.Errorf(".hosts: %q must be a lowercase DNS name of at least two labels, or *. and one", h)
		}
	}
	if len(r.Methods) > SandboxRequestRuleMethodsMax {
		return fmt.Errorf(".methods takes at most %d methods", SandboxRequestRuleMethodsMax)
	}
	for _, m := range r.Methods {
		if !sandboxRequestMethodPattern.MatchString(m) || m == http.MethodConnect {
			return fmt.Errorf(".methods: %q must be an HTTP method in upper case, such as GET", m)
		}
	}
	if err := checkSandboxRequestPath(r.Path); err != nil {
		return err
	}
	if err := r.checkForward(); err != nil {
		return err
	}
	switch {
	case r.Action != SandboxRequestAllow && r.Action != SandboxRequestBlock && r.Action != SandboxRequestForward:
		return fmt.Errorf(".action must be allow, block or forward")
	case len(r.SetHeaders) > 0 && r.Action != SandboxRequestAllow:
		return fmt.Errorf(".set_headers goes with action allow")
	case len(r.SetHeaders) > SandboxCredentialFieldsMax:
		return fmt.Errorf(".set_headers takes at most %d headers", SandboxCredentialFieldsMax)
	}
	seen := map[string]bool{}
	for name, value := range r.SetHeaders {
		canonical := http.CanonicalHeaderKey(name)
		if !sandboxCredentialHeaderPattern.MatchString(name) || sandboxNetworkRuleFixedHeaders[canonical] || seen[canonical] {
			return fmt.Errorf(".set_headers: %q is not a header a rule can set, or is given twice", name)
		}
		seen[canonical] = true
		if len(value) > SandboxRequestRuleHeaderValueMaxBytes || strings.ContainsFunc(value, func(c rune) bool { return c < 0x20 || c > 0x7e }) {
			return fmt.Errorf(".set_headers: the value of %q must be printable ASCII of at most %d bytes", name, SandboxRequestRuleHeaderValueMaxBytes)
		}
	}
	return nil
}

func checkSandboxRequestPath(path string) error {
	if path == "" {
		return nil
	}
	if path[0] != '/' || len(path) > SandboxRequestRulePathMaxBytes {
		return fmt.Errorf(".path must start with / and take at most %d bytes", SandboxRequestRulePathMaxBytes)
	}
	if path == "/" || path == "/**" {
		return nil
	}
	segments := strings.Split(path[1:], "/")
	for i, s := range segments {
		switch {
		case s == "**" && i == len(segments)-1, s == "*":
		case s == "" && i == len(segments)-1: // a closing slash means nothing
		case s == "" || s == "." || s == ".." || strings.ContainsAny(s, "*?#%;\\") || strings.ContainsFunc(s, func(c rune) bool { return c < 0x21 || c == 0x7f }):
			return fmt.Errorf(".path: each part is plain text, * for any one part, or a final ** for everything below; write characters as they are, not percent-encoded")
		}
	}
	return nil
}

// SandboxRequestRuleHosts are the hosts rules name, sorted without repeats.
func SandboxRequestRuleHosts(rules []SandboxRequestRule) []string {
	var hosts []string
	for _, r := range rules {
		hosts = append(hosts, r.Hosts...)
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// ambiguousRequestPath spells a path servers read differently: an encoded
// slash, backslash, dot or NUL (encoded twice too), and path parameters.
var ambiguousRequestPath = regexp.MustCompile(`(?i)%(25)*(2e|2f|5c|3b|00)|[\\;]|//`)

// ErrSandboxRequestPath is a path no rule can judge.
var ErrSandboxRequestPath = fmt.Errorf("the request's path can be read in more than one way")

// SandboxRequestPath is a request's path as rules match it: decoded, without
// a closing slash. ErrSandboxRequestPath: servers would disagree on it.
func SandboxRequestPath(u *url.URL) (string, error) {
	raw := u.EscapedPath()
	if raw == "" || raw == "*" {
		return "/", nil
	}
	if raw[0] != '/' || ambiguousRequestPath.MatchString(raw) {
		return "", ErrSandboxRequestPath
	}
	path, err := url.PathUnescape(raw)
	if err != nil {
		return "", ErrSandboxRequestPath
	}
	for _, s := range strings.Split(path, "/") {
		if s == "." || s == ".." {
			return "", ErrSandboxRequestPath
		}
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path, nil
}

// MatchesPath reports whether path, from SandboxRequestPath, is one the rule
// covers.
func (r SandboxRequestRule) MatchesPath(path string) bool {
	if r.Path == "" || r.Path == "/**" {
		return true
	}
	want := strings.Split(strings.TrimSuffix(r.Path, "/"), "/")
	got := strings.Split(strings.TrimSuffix(path, "/"), "/")
	for i, w := range want {
		if w == "**" {
			return true
		}
		if i >= len(got) || (w != "*" && w != got[i]) {
			return false
		}
	}
	return len(got) == len(want)
}

// MatchesMethod reports whether the rule covers method.
func (r SandboxRequestRule) MatchesMethod(method string) bool {
	return len(r.Methods) == 0 || slices.Contains(r.Methods, strings.ToUpper(method))
}
