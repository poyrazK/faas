package api

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// Brokered credentials (ADR-20261208174206): a session's secrets reach the
// guest only as placeholders, and the agent egress gateway's proxy swaps
// them for their values on requests to their hosts.

// SandboxCredential is one brokered credential of a create request. The
// value comes from exactly one of Secret and Value.
type SandboxCredential struct {
	// Env is the variable the guest sees, holding the placeholder.
	Env string `json:"env"`
	// Hosts are where the value may go: DNS names of at least two labels
	// that match themselves only, or *.name for every name below name.
	Hosts []string `json:"hosts"`
	// Secret names a value in one of the account's secret groups.
	Secret *SandboxCredentialSecret `json:"secret,omitempty"`
	// Value is the value itself; it is sealed at once and never returned.
	Value string `json:"value,omitempty"`
	// Headers and Query name the request headers and query parameters the
	// placeholder is swapped in besides Authorization.
	Headers []string `json:"headers,omitempty"`
	Query   []string `json:"query,omitempty"`
}

// SandboxCredentialSecret is a secret group value.
type SandboxCredentialSecret struct {
	Group string `json:"group"`
	Key   string `json:"key"`
}

// SandboxCredentialView is a session's credential as GET shows it: never
// the value.
type SandboxCredentialView struct {
	Env         string   `json:"env"`
	Hosts       []string `json:"hosts"`
	Headers     []string `json:"headers,omitempty"`
	Query       []string `json:"query,omitempty"`
	Placeholder string   `json:"placeholder"`
	// Source is group/key for a secret group value, or inline.
	Source string `json:"source"`
}

// SandboxCredentialSourceInline is the source of a value given inline.
const SandboxCredentialSourceInline = "inline"

// SandboxCredentialsSealed is what apid seals to the fleet recipient for a
// session (ADR-20261208174206 §6), bound to
// SandboxCredentialsNamespace(origin). Only vmmd opens it.
type SandboxCredentialsSealed struct {
	CACertPEM   string                    `json:"ca_cert_pem"`
	CAKeyPEM    string                    `json:"ca_key_pem"`
	Credentials []SandboxSealedCredential `json:"credentials"`
}

// SandboxSealedCredential is one credential inside the sealed blob.
type SandboxSealedCredential struct {
	Env         string `json:"env"`
	Placeholder string `json:"placeholder"`
	// Value is an inline value; ValueSealed is a secret group value that
	// secretd sealed on its own to the same namespace (ADR-20261208174206
	// §4), which vmmd opens as well. Exactly one is set.
	Value       string   `json:"value,omitempty"`
	ValueSealed []byte   `json:"value_sealed,omitempty"`
	Hosts       []string `json:"hosts"`
	Headers     []string `json:"headers,omitempty"`
	Query       []string `json:"query,omitempty"`
}

// SandboxCredentialsNamespace binds a session's sealed credentials to its
// credential set, a UUID apid draws at admission that a fork keeps.
func SandboxCredentialsNamespace(set string) string { return "sandbox-credentials/" + set }

// SandboxCredentialPlaceholderPrefix starts every placeholder.
const SandboxCredentialPlaceholderPrefix = "gregale_ph_"

var (
	sandboxCredentialEnvPattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	sandboxCredentialHeaderPattern = regexp.MustCompile(fmt.Sprintf("^[!#$%%&'*+.^_`|~0-9A-Za-z-]{1,%d}$", SandboxCredentialFieldNameMaxBytes))
	sandboxCredentialPlaceholderRE = regexp.MustCompile(`^gregale_ph_[a-z2-7]{32}$`)
)

// ValidSandboxCredentialPlaceholder is apid's placeholder form.
func ValidSandboxCredentialPlaceholder(s string) bool {
	return sandboxCredentialPlaceholderRE.MatchString(s)
}

// ValidSandboxCredentialHost is a lowercase DNS name of at least two
// labels, or *. and one; never an address.
func ValidSandboxCredentialHost(h string) bool {
	name := strings.TrimPrefix(h, "*.")
	if name == "" || len(name) > 253 || h != strings.ToLower(h) || !strings.Contains(name, ".") {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return false
			}
		}
	}
	return true
}

// sandboxCredentialReservedEnv are names the platform sets in the guest.
var sandboxCredentialReservedEnv = map[string]bool{
	"HOME": true, "USER": true, "PATH": true, "SHELL": true, "TERM": true,
	"NODE_EXTRA_CA_CERTS": true, "SSL_CERT_FILE": true, "REQUESTS_CA_BUNDLE": true, "CURL_CA_BUNDLE": true,
	"DENO_CERT": true, "GREGALE_FORKED_FROM": true,
}

// SandboxCredentialsDocsURL is the docs page credential limit errors link.
const SandboxCredentialsDocsURL = "https://github.com/poyrazK/faas/blob/main/docs/sandbox-migration.md#keep-api-keys-out-of-the-sandbox"

// ValidSandboxCredentialValue is a value the proxy can put in a header or
// a query: SandboxCredentialValueMinBytes to SandboxCredentialValueMaxBytes
// of printable ASCII. It also
// bounds the value's JSON encoding at twice its length (ADR-20261208174206
// §6), which the registration's size cap counts on.
func ValidSandboxCredentialValue(v string) bool {
	if len(v) < SandboxCredentialValueMinBytes || len(v) > SandboxCredentialValueMaxBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// ValidateSandboxCredentials checks a create request's credentials and
// answers the first problem, nil when they are all good.
func ValidateSandboxCredentials(creds []SandboxCredential) *Problem {
	if len(creds) > SandboxCredentialsMax {
		return ErrValidation(fmt.Sprintf("a session takes at most %d credentials; this request has %d", SandboxCredentialsMax, len(creds))).
			WithLimit(int64(SandboxCredentialsMax), int64(len(creds))).WithDocs(SandboxCredentialsDocsURL)
	}
	seen := map[string]bool{}
	for i, c := range creds {
		at := fmt.Sprintf("credentials[%d]", i)
		if !sandboxCredentialEnvPattern.MatchString(c.Env) || sandboxCredentialReservedEnv[strings.ToUpper(c.Env)] ||
			strings.HasPrefix(strings.ToUpper(c.Env), "GREGALE_") {
			return ErrValidation(at + ".env must be an environment variable name the platform does not set")
		}
		if seen[c.Env] {
			return ErrValidation(at + ".env repeats another credential's")
		}
		seen[c.Env] = true
		if len(c.Hosts) == 0 || len(c.Hosts) > SandboxCredentialHostsMax {
			return ErrValidation(fmt.Sprintf("%s.hosts takes 1 to %d hosts; it has %d", at, SandboxCredentialHostsMax, len(c.Hosts))).
				WithLimit(int64(SandboxCredentialHostsMax), int64(len(c.Hosts))).WithDocs(SandboxCredentialsDocsURL)
		}
		for _, h := range c.Hosts {
			if !ValidSandboxCredentialHost(h) {
				return ErrValidation(fmt.Sprintf("%s.hosts: %q must be a lowercase DNS name of at least two labels, or *. and one", at, h))
			}
		}
		if (c.Secret == nil) == (c.Value == "") {
			return ErrValidation(at + " needs exactly one of secret and value")
		}
		if c.Secret != nil && (strings.TrimSpace(c.Secret.Group) == "" || strings.TrimSpace(c.Secret.Key) == "") {
			return ErrValidation(at + ".secret needs a group and a key")
		}
		if c.Value != "" && !ValidSandboxCredentialValue(c.Value) {
			return ErrValidation(fmt.Sprintf("%s.value must be %d to %d bytes of printable ASCII; it is %d bytes", at,
				SandboxCredentialValueMinBytes, SandboxCredentialValueMaxBytes, len(c.Value))).
				WithLimit(int64(SandboxCredentialValueMaxBytes), int64(len(c.Value))).WithDocs(SandboxCredentialsDocsURL)
		}
		if n := max(len(c.Headers), len(c.Query)); n > SandboxCredentialFieldsMax {
			return ErrValidation(fmt.Sprintf("%s takes at most %d headers and %d query names; it has %d", at,
				SandboxCredentialFieldsMax, SandboxCredentialFieldsMax, n)).
				WithLimit(int64(SandboxCredentialFieldsMax), int64(n)).WithDocs(SandboxCredentialsDocsURL)
		}
		for _, h := range c.Headers {
			if !sandboxCredentialHeaderPattern.MatchString(h) || strings.EqualFold(h, "Host") {
				return ErrValidation(fmt.Sprintf("%s.headers: %q is not a header name the proxy swaps in", at, h))
			}
		}
		for _, q := range c.Query {
			if q == "" || len(q) > SandboxCredentialFieldNameMaxBytes || strings.ContainsAny(q, "&=#\x00") {
				return ErrValidation(fmt.Sprintf("%s.query: %q is not a query parameter name", at, q))
			}
		}
	}
	return nil
}

// SandboxCredentialHostAllowed reports whether a credential host falls
// under an egress allow rule (ADR-20261208174206 §7): a rule matches its
// name and every name below it, and a *. host falls under a rule when its
// parent does.
func SandboxCredentialHostAllowed(host string, allow []string) bool {
	name := strings.TrimPrefix(host, "*.")
	for _, rule := range allow {
		if name == rule || strings.HasSuffix(name, "."+rule) {
			return true
		}
	}
	return false
}

// SandboxCredentialHostRule is the egress allow rule a credential host
// adds: the name itself, or the parent of a *. host.
func SandboxCredentialHostRule(host string) string { return strings.TrimPrefix(host, "*.") }
