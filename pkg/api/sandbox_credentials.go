package api

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 TOTP is HMAC-SHA-1, what authenticator apps use.
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// Brokered credentials (ADR-20261208174206): a session's secrets reach the
// guest only as placeholders, and the agent egress gateway's proxy swaps
// them for their values on requests to their hosts.

// SandboxCredential is one credential of a create request. The value
// comes from exactly one of Secret and Value, except that rules have none. A brokered credential (Use
// empty or broker) reaches the guest as a placeholder the egress proxy
// swaps; a typed one (Use type, ADR-20261124075005 amendment 27 §2) is
// typed into a desktop's focused field on one of Hosts, never swapped.
type SandboxCredential struct {
	// Use is broker (the default), type, npm, model, forward or rules.
	Use string `json:"use,omitempty"`
	// Env is the variable the guest sees, holding the placeholder; only a
	// brokered credential has one.
	Env string `json:"env,omitempty"`
	// Name is what an agent asks for to type a typed credential.
	Name string `json:"name,omitempty"`
	// TOTP marks a typed credential whose value is a TOTP seed: the current
	// code is typed instead.
	TOTP bool `json:"totp,omitempty"`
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
	// Allow narrows a brokered credential to the requests of these rules; a
	// request to its hosts that no rule allows is refused with 403
	// (ADR-20261224200000 §3). For a forward it chooses the requests.
	Allow []SandboxCredentialRule `json:"allow,omitempty"`
	// Integration is a model credential's AI integration (§5).
	Integration string `json:"integration,omitempty"`
	// URL is where a forward sends its requests (§6).
	URL string `json:"url,omitempty"`
}

// SandboxCredentialSecret is a secret group value.
type SandboxCredentialSecret struct {
	Group string `json:"group"`
	Key   string `json:"key"`
}

// SandboxCredentialView is a session's credential as GET shows it: never
// the value.
type SandboxCredentialView struct {
	// Use, Name and TOTP are a typed credential's (amendment 27 §2); a
	// brokered one has Env and Placeholder instead.
	Use         string   `json:"use,omitempty"`
	Env         string   `json:"env,omitempty"`
	Name        string   `json:"name,omitempty"`
	TOTP        bool     `json:"totp,omitempty"`
	Hosts       []string `json:"hosts"`
	Headers     []string `json:"headers,omitempty"`
	Query       []string `json:"query,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	// Allow, Integration and URL are the request's (ADR-20261224200000).
	Allow       []SandboxCredentialRule `json:"allow,omitempty"`
	Integration string                  `json:"integration,omitempty"`
	URL         string                  `json:"url,omitempty"`
	// Registry is a project registry credential's registry
	// (ADR-20261207161113 §12), whose source is project:<slug>.
	Registry string `json:"registry,omitempty"`
	// Source is group/key for a secret group value, inline, or empty for
	// rules, which have no value.
	Source string `json:"source"`
}

// SandboxCredentialSourceInline is the source of a value given inline.
const SandboxCredentialSourceInline = "inline"

// SandboxCredentialsSealed is what apid seals to the fleet recipient for a
// session (ADR-20261208174206 §6), bound to
// SandboxCredentialsNamespace(origin). Only vmmd opens it.
type SandboxCredentialsSealed struct {
	// CACertPEM and CAKeyPEM are the broker CA's, made only when the session
	// has a brokered credential.
	CACertPEM   string                    `json:"ca_cert_pem,omitempty"`
	CAKeyPEM    string                    `json:"ca_key_pem,omitempty"`
	Credentials []SandboxSealedCredential `json:"credentials"`
	// Typed are the session's typed credentials (ADR-20261124075005
	// amendment 27 §2); vmmd opens one when a type_secret action asks.
	Typed []SandboxTypedCredential `json:"typed,omitempty"`
	// Packages are the session's package rules (ADR-20270101150000), with a
	// SandboxPackageRulesFeature marker at the front of Credentials. The CA
	// then covers the registries too.
	Packages *SandboxPackages `json:"packages,omitempty"`
	// Exposed are the values an agent run's process gets
	// (ADR-20261226200000 §6). A session has none.
	Exposed []SandboxExposedValue `json:"exposed,omitempty"`
}

// SandboxExposedValue is one of them, by the name of its variable.
type SandboxExposedValue struct {
	Env   string `json:"env"`
	Value string `json:"value"`
}

// SandboxTypedCredential is one typed credential inside the sealed blob.
// Exactly one of Value and ValueSealed is set, as for a brokered one.
type SandboxTypedCredential struct {
	Name        string   `json:"name"`
	Value       string   `json:"value,omitempty"`
	ValueSealed []byte   `json:"value_sealed,omitempty"`
	Hosts       []string `json:"hosts"`
	TOTP        bool     `json:"totp,omitempty"`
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
	// DockerRegistry and DockerUsername mark a project registry credential
	// for the session's Docker Engine (ADR-20261207161113 §12): it has no
	// Env, and guest-init writes the username and placeholder into the
	// Docker config under DockerRegistry.
	DockerRegistry string `json:"docker_registry,omitempty"`
	DockerUsername string `json:"docker_username,omitempty"`
	// Requires is set on the markers that come first in a set: the features
	// (SandboxRequestRulesFeature, SandboxPackageRulesFeature) a node must
	// know to run it. A marker has no other field.
	Requires string `json:"requires,omitempty"`
	// Use, Allow and URL are the request's npm, forward or rules use, rules and
	// forward URL. Vars are plain variables the guest gets with it.
	Use   string                  `json:"use,omitempty"`
	Allow []SandboxCredentialRule `json:"allow,omitempty"`
	URL   string                  `json:"url,omitempty"`
	Vars  map[string]string       `json:"vars,omitempty"`
}

// SandboxRegistryCredentials names a project's stored private-registry
// credentials to broker to a Docker session (ADR-20261207161113 §12):
// registries as they are stored, Docker Hub as any of its names.
type SandboxRegistryCredentials struct {
	Project    string   `json:"project"`
	Registries []string `json:"registries"`
}

// SandboxCredentialSourceProjectPrefix starts the source of a project
// registry credential: project:<slug>.
const SandboxCredentialSourceProjectPrefix = "project:"

// ValidateSandboxRegistryCredentials checks r's shape; apid resolves the
// project and secretd the credentials.
func ValidateSandboxRegistryCredentials(r *SandboxRegistryCredentials) *Problem {
	if r == nil {
		return nil
	}
	if strings.TrimSpace(r.Project) == "" {
		return ErrValidation("registry_credentials.project names the project that stores the credentials")
	}
	if len(r.Registries) == 0 || len(r.Registries) > SandboxRegistryCredentialsMax {
		return ErrValidation(fmt.Sprintf("registry_credentials.registries takes 1 to %d registries; it has %d",
			SandboxRegistryCredentialsMax, len(r.Registries))).
			WithLimit(int64(SandboxRegistryCredentialsMax), int64(len(r.Registries))).WithDocs(SandboxCredentialsDocsURL)
	}
	seen := map[string]bool{}
	for i, reg := range r.Registries {
		if !ValidSandboxCredentialHost(reg) || strings.HasPrefix(reg, "*.") {
			return ErrValidation(fmt.Sprintf("registry_credentials.registries[%d]: %q must be a lowercase registry host, "+
				"as the project stores it (ghcr.io, docker.io)", i, reg))
		}
		key := reg
		if DockerHubRegistry(reg) {
			key = "docker.io"
		}
		if seen[key] {
			return ErrValidation(fmt.Sprintf("registry_credentials.registries[%d] repeats another registry", i))
		}
		seen[key] = true
	}
	return nil
}

// SandboxCredentialsNamespace binds a session's sealed credentials to its
// credential set, a UUID apid draws at admission that a fork keeps.
func SandboxCredentialsNamespace(set string) string { return "sandbox-credentials/" + set }

// SandboxCredential uses.
const (
	SandboxCredentialUseBroker = "broker"
	SandboxCredentialUseType   = "type"
)

// Typed reports whether c is a typed credential.
func (c SandboxCredential) Typed() bool { return c.Use == SandboxCredentialUseType }

// SandboxCredentialPlaceholderPrefix starts every placeholder.
const SandboxCredentialPlaceholderPrefix = "gregale_ph_"

var (
	sandboxCredentialEnvPattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	sandboxCredentialHeaderPattern = regexp.MustCompile(fmt.Sprintf("^[!#$%%&'*+.^_`|~0-9A-Za-z-]{1,%d}$", SandboxCredentialFieldNameMaxBytes))
	sandboxCredentialPlaceholderRE = regexp.MustCompile(`^gregale_ph_[a-z2-7]{32}$`)
	sandboxTypedCredentialNameRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// ValidSandboxTypedCredentialName is a typed credential's name form.
func ValidSandboxTypedCredentialName(s string) bool {
	return sandboxTypedCredentialNameRE.MatchString(s)
}

// ValidSandboxTypedCredentialValue is a value a desktop can type: 1 to
// SandboxTypedCredentialValueMaxBytes of printable ASCII.
func ValidSandboxTypedCredentialValue(v string) bool {
	if v == "" || len(v) > SandboxTypedCredentialValueMaxBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// SandboxTOTPSeed decodes a TOTP seed: base32, either case, spaces and
// padding ignored, of SandboxTypedCredentialTOTPSeedMinBytes to
// SandboxTypedCredentialTOTPSeedMaxBytes.
func SandboxTOTPSeed(seed string) ([]byte, bool) {
	clean := strings.ToUpper(strings.NewReplacer(" ", "", "=", "", "-", "").Replace(seed))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil || len(key) < SandboxTypedCredentialTOTPSeedMinBytes || len(key) > SandboxTypedCredentialTOTPSeedMaxBytes {
		return nil, false
	}
	return key, true
}

// SandboxTOTPCode is seed's RFC 6238 code at t: HMAC-SHA-1, 30 s steps, six
// digits, what authenticator apps show.
func SandboxTOTPCode(seed string, t time.Time) (string, bool) {
	key, ok := SandboxTOTPSeed(seed)
	if !ok {
		return "", false
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(t.Unix()/30)) //nolint:gosec // Unix time is positive.
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1_000_000), true
}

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
	seen, names := map[string]bool{}, map[string]bool{}
	for i, c := range creds {
		at := fmt.Sprintf("credentials[%d]", i)
		special := false
		switch c.Use {
		case "", SandboxCredentialUseBroker, SandboxCredentialUseType:
			if c.Integration != "" || c.URL != "" {
				return ErrValidation(at + ": integration goes with use model, and url with use forward")
			}
		case SandboxCredentialUseNPM, SandboxCredentialUseModel, SandboxCredentialUseForward, SandboxCredentialUseRules:
			special = true
		default:
			return ErrValidation(at + ".use must be broker, type, npm, model, forward or rules")
		}
		if c.Typed() {
			if p := validateSandboxTypedCredential(at, c, names); p != nil {
				return p
			}
			continue
		}
		if special {
			if p := validateSandboxSpecialCredential(at, c); p != nil {
				return p
			}
		} else if p := validateSandboxCredentialEnv(at, c, seen); p != nil {
			return p
		}
		c = c.WithDefaults()
		if p := ValidateSandboxCredentialRules(at+".allow", c.Allow); p != nil {
			return p
		}
		if c.Use != SandboxCredentialUseModel && (len(c.Hosts) == 0 || len(c.Hosts) > SandboxCredentialHostsMax) {
			return ErrValidation(fmt.Sprintf("%s.hosts takes 1 to %d hosts; it has %d", at, SandboxCredentialHostsMax, len(c.Hosts))).
				WithLimit(int64(SandboxCredentialHostsMax), int64(len(c.Hosts))).WithDocs(SandboxCredentialsDocsURL)
		}
		for _, h := range c.Hosts {
			if !ValidSandboxCredentialHost(h) {
				return ErrValidation(fmt.Sprintf("%s.hosts: %q must be a lowercase DNS name of at least two labels, or *. and one", at, h))
			}
		}
		if !c.HasNoValue() && (c.Secret == nil) == (c.Value == "") {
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

// validateSandboxCredentialEnv checks a brokered credential's variable and
// notes it in seen.
func validateSandboxCredentialEnv(at string, c SandboxCredential, seen map[string]bool) *Problem {
	if c.Name != "" || c.TOTP {
		return ErrValidation(at + ": name and totp go with use type")
	}
	if !sandboxCredentialEnvPattern.MatchString(c.Env) || sandboxCredentialReservedEnv[strings.ToUpper(c.Env)] ||
		strings.HasPrefix(strings.ToUpper(c.Env), "GREGALE_") {
		return ErrValidation(at + ".env must be an environment variable name the platform does not set")
	}
	if seen[c.Env] {
		return ErrValidation(at + ".env repeats another credential's")
	}
	seen[c.Env] = true
	return nil
}

// validateSandboxTypedCredential checks a typed credential (amendment 27
// §2): a name, sites, one value source, and no broker fields.
func validateSandboxTypedCredential(at string, c SandboxCredential, names map[string]bool) *Problem {
	if !ValidSandboxTypedCredentialName(c.Name) {
		return ErrValidation(at + ".name must be 1 to 64 lowercase letters, digits, _ or -, starting with a letter or digit")
	}
	if names[c.Name] {
		return ErrValidation(at + ".name repeats another typed credential's")
	}
	names[c.Name] = true
	if c.Env != "" || len(c.Headers) > 0 || len(c.Query) > 0 || len(c.Allow) > 0 {
		return ErrValidation(at + ": a typed credential takes no env, headers, query or allow; it is typed, never swapped")
	}
	if len(c.Hosts) == 0 || len(c.Hosts) > SandboxCredentialHostsMax {
		return ErrValidation(fmt.Sprintf("%s.hosts takes 1 to %d sites; it has %d", at, SandboxCredentialHostsMax, len(c.Hosts))).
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
	if c.Value == "" {
		return nil
	}
	if !ValidSandboxTypedCredentialValue(c.Value) {
		return ErrValidation(fmt.Sprintf("%s.value must be 1 to %d bytes of printable ASCII; it is %d bytes", at,
			SandboxTypedCredentialValueMaxBytes, len(c.Value))).
			WithLimit(int64(SandboxTypedCredentialValueMaxBytes), int64(len(c.Value))).WithDocs(SandboxCredentialsDocsURL)
	}
	if _, ok := SandboxTOTPSeed(c.Value); c.TOTP && !ok {
		return ErrValidation(fmt.Sprintf("%s.value must be a TOTP seed: base32 of %d to %d bytes", at,
			SandboxTypedCredentialTOTPSeedMinBytes, SandboxTypedCredentialTOTPSeedMaxBytes))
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

// SandboxCredentialHostReachable reports whether an allow list opens port
// 443 of host or, for a *. host, of any name below its parent. An empty
// list opens every host.
func SandboxCredentialHostReachable(host string, allow []string) bool {
	if len(allow) == 0 {
		return true
	}
	parent, wildcard := strings.CutPrefix(host, "*.")
	for _, s := range allow {
		r, err := ParseSandboxEgressRule(s)
		if err != nil || r.Domain == "" || (r.Port != 0 && r.Port != 443) {
			continue
		}
		if SandboxEgressRuleMatches(r.Domain, parent) || (wildcard && SandboxEgressRuleMatches(parent, r.Domain)) {
			return true
		}
	}
	return false
}

// SandboxCredentialHostRule is the egress allow rule a credential host
// adds: the name itself, or the parent of a *. host.
func SandboxCredentialHostRule(host string) string { return strings.TrimPrefix(host, "*.") }
