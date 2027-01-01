package agentproxy

// Credential brokering (ADR-20261208174206): a session's brokered
// credentials reach the guest only as placeholders. For a brokered host the
// proxy terminates TLS with a leaf from the session's own name-constrained
// CA and swaps each placeholder for its value in the places the credential
// names, on the way out only.

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// Broker limits are pkg/api/limits.go's (ADR-20261208174206 §1, §5).
var (
	BrokerCredentialsMax  = api.SandboxCredentialsMax
	BrokerHostsMax        = api.SandboxCredentialHostsMax
	BrokerValueMaxBytes   = api.SandboxCredentialValueMaxBytes
	BrokerFieldsMax       = api.SandboxCredentialFieldsMax
	brokerLeafValidity    = time.Duration(api.SandboxCredentialLeafValidityHours) * time.Hour
	brokerLeafRenewBefore = time.Hour
)

// OutcomeBrokerTLS is a brokered connection whose TLS handshake with the
// VM failed: a client that does not trust the session's CA, or pins.
const OutcomeBrokerTLS = "broker_tls"

// placeholderPattern is apid's placeholder: gregale_ph_ and 32 lowercase
// base32 characters.
var placeholderPattern = regexp.MustCompile(`^gregale_ph_[a-z2-7]{32}$`)

// headerNamePattern is an HTTP field name (RFC 9110 token).
var headerNamePattern = regexp.MustCompile(fmt.Sprintf("^[!#$%%&'*+.^_`|~0-9A-Za-z-]{1,%d}$", api.SandboxCredentialFieldNameMaxBytes))

// BrokerCredential is one credential as vmmd registers it.
type BrokerCredential struct {
	Placeholder string   `json:"placeholder"`
	Value       string   `json:"value"`
	Hosts       []string `json:"hosts"`
	Headers     []string `json:"headers,omitempty"`
	Query       []string `json:"query,omitempty"`
	// Name is what a refusal calls the credential: its variable, or its use.
	Name string `json:"name,omitempty"`
	// Use is npm, forward or rules, or empty for one swapped by placeholder. Allow
	// are its rules and URL a forward's service (ADR-20261224200000).
	Use   string                      `json:"use,omitempty"`
	Allow []api.SandboxCredentialRule `json:"allow,omitempty"`
	URL   string                      `json:"url,omitempty"`
	// Requires is set on the marker that comes first in a spec with any of
	// the three. A proxy from before them finds no placeholder in it and
	// refuses the registration, so rules are never silently dropped.
	Requires string `json:"requires,omitempty"`
}

// needsRequestRules reports whether an older proxy would broker c too
// widely.
func (c BrokerCredential) needsRequestRules() bool {
	return c.Use != "" || len(c.Allow) > 0 || c.URL != ""
}

// RequestRulesMarker is the marker of a spec that needs request rules.
func RequestRulesMarker() BrokerCredential {
	return BrokerCredential{Requires: api.SandboxRequestRulesFeature}
}

// PackageRulesFeature is what a spec with package rules requires.
const PackageRulesFeature = api.SandboxPackageRulesFeature

// PackageRulesMarker is the marker of a spec with package rules: a proxy
// from before them refuses the spec rather than drop them.
func PackageRulesMarker() BrokerCredential { return BrokerCredential{Requires: PackageRulesFeature} }

// BrokerSpec is the broker half of a registration: the session's CA and
// its credentials. It travels only inside the agent tunnel and lives only
// in memory.
type BrokerSpec struct {
	CACertPEM   string             `json:"ca_cert_pem"`
	CAKeyPEM    string             `json:"ca_key_pem"`
	Credentials []BrokerCredential `json:"credentials"`
	// Packages are the session's package rules (ADR-20270101150000), with
	// PackageRulesMarker among the markers Credentials starts with. They
	// need no credential.
	Packages *packagefirewall.Policy `json:"packages,omitempty"`
}

// brokered is how many credentials the gateway must answer that it brokers:
// all but the markers, which are none.
func (s *BrokerSpec) brokered() int {
	n := 0
	for _, c := range s.Credentials {
		if c.Requires == "" {
			n++
		}
	}
	return n
}

// Broker is a registration's parsed broker.
type Broker struct {
	ca    *x509.Certificate
	caKey crypto.Signer
	creds []BrokerCredential
	// packages are the session's package rules, or nil.
	packages *packagefirewall.Firewall

	now func() time.Time

	mu     sync.Mutex
	leaves map[string]*tls.Certificate
	// leafKey is every leaf's key: a host certificate costs one signature,
	// not a key generation too.
	leafKey *ecdsa.PrivateKey
	// spec is the registration's spec as sent, so a renewal that sends the
	// same one keeps this broker and its certificates.
	spec [sha256.Size]byte
	// sent is the spec itself, for a hand-off's successor (handoff.go).
	sent BrokerSpec
}

// source is the spec b was made from; nil without a broker.
func (b *Broker) source() *BrokerSpec {
	if b == nil {
		return nil
	}
	return &b.sent
}

// Same reports whether o was made from the same spec as b.
func (b *Broker) Same(o *Broker) bool { return b != nil && o != nil && b.spec == o.spec }

// ErrBrokerCAExpired is a session CA past its NotAfter (ADR-20261208174206
// §5): a session's forks keep its CA, so a chain of them can outlive it.
var ErrBrokerCAExpired = errors.New("the session's broker CA has expired")

// ErrBadBroker refuses a broker spec vmmd should never send.
var ErrBadBroker = errors.New("bad credential broker")

// NewBroker checks spec and parses its CA.
func NewBroker(spec BrokerSpec, now func() time.Time) (*Broker, error) {
	if now == nil {
		now = time.Now
	}
	specCreds, marks := spec.Credentials, map[string]bool{}
	for len(specCreds) > 0 && specCreds[0].Requires != "" {
		need := specCreds[0].Requires
		if need != api.SandboxRequestRulesFeature && need != PackageRulesFeature || marks[need] {
			return nil, fmt.Errorf("%w: it needs %q, which this proxy does not know or already has", ErrBadBroker, need)
		}
		specCreds, marks[need] = specCreds[1:], true
	}
	marked := marks[api.SandboxRequestRulesFeature]
	if marks[PackageRulesFeature] != (spec.Packages != nil) {
		return nil, fmt.Errorf("%w: package rules and their marker go together", ErrBadBroker)
	}
	if len(specCreds) == 0 && (spec.Packages == nil || marked) || len(specCreds) > BrokerCredentialsMax {
		return nil, fmt.Errorf("%w: 1 to %d credentials", ErrBadBroker, BrokerCredentialsMax)
	}
	seen := map[string]bool{}
	creds := make([]BrokerCredential, 0, len(specCreds))
	for i, c := range specCreds {
		if !placeholderPattern.MatchString(c.Placeholder) || seen[c.Placeholder] {
			return nil, fmt.Errorf("%w: credential %d: bad or repeated placeholder", ErrBadBroker, i)
		}
		seen[c.Placeholder] = true
		if c.Use == api.SandboxCredentialUseRules {
			if c.Value != "" || len(c.Allow) == 0 {
				return nil, fmt.Errorf("%w: credential %d: rules have no value, and at least one rule", ErrBadBroker, i)
			}
		} else if !api.ValidSandboxCredentialValue(c.Value) {
			return nil, fmt.Errorf("%w: credential %d: a value is %d to %d bytes of printable ASCII", ErrBadBroker, i,
				api.SandboxCredentialValueMinBytes, BrokerValueMaxBytes)
		}
		if len(c.Hosts) == 0 || len(c.Hosts) > BrokerHostsMax {
			return nil, fmt.Errorf("%w: credential %d: 1 to %d hosts", ErrBadBroker, i, BrokerHostsMax)
		}
		hosts := make([]string, 0, len(c.Hosts))
		for _, h := range c.Hosts {
			if !ValidBrokerHost(h) {
				return nil, fmt.Errorf("%w: credential %d: bad host %q", ErrBadBroker, i, h)
			}
			hosts = append(hosts, h)
		}
		if len(c.Headers) > BrokerFieldsMax || len(c.Query) > BrokerFieldsMax {
			return nil, fmt.Errorf("%w: credential %d: at most %d headers and %d query names", ErrBadBroker, i, BrokerFieldsMax, BrokerFieldsMax)
		}
		headers := make([]string, 0, len(c.Headers))
		for _, h := range c.Headers {
			if !headerNamePattern.MatchString(h) {
				return nil, fmt.Errorf("%w: credential %d: bad header name %q", ErrBadBroker, i, h)
			}
			headers = append(headers, http.CanonicalHeaderKey(h))
		}
		for _, q := range c.Query {
			if q == "" || len(q) > api.SandboxCredentialFieldNameMaxBytes || strings.ContainsAny(q, "&=#\x00") {
				return nil, fmt.Errorf("%w: credential %d: bad query name %q", ErrBadBroker, i, q)
			}
		}
		if err := checkRequestRules(c, marked); err != nil {
			return nil, fmt.Errorf("%w: credential %d: %w", ErrBadBroker, i, err)
		}
		creds = append(creds, BrokerCredential{Placeholder: c.Placeholder, Value: c.Value, Hosts: hosts, Headers: headers,
			Query: append([]string(nil), c.Query...), Name: c.Name, Use: c.Use, Allow: c.Allow, URL: c.URL})
	}
	ca, key, err := parseBrokerCA(spec.CACertPEM, spec.CAKeyPEM)
	if err != nil {
		return nil, err
	}
	if !now().Before(ca.NotAfter) {
		return nil, ErrBrokerCAExpired
	}
	packages, err := newPackageRules(spec.Packages, ca, now)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return &Broker{ca: ca, caKey: key, creds: creds, packages: packages, now: now, leaves: map[string]*tls.Certificate{}, spec: sha256.Sum256(raw), sent: spec}, nil
}

// checkRequestRules checks c's use, rules and forward URL.
func checkRequestRules(c BrokerCredential, marked bool) error {
	switch {
	case c.Requires != "":
		return errors.New("a marker comes first")
	case c.needsRequestRules() && !marked:
		return errors.New("rules, npm and forwards need the marker")
	case c.Use != "" && c.Use != api.SandboxCredentialUseNPM && c.Use != api.SandboxCredentialUseForward && c.Use != api.SandboxCredentialUseRules:
		return fmt.Errorf("unknown use %q", c.Use)
	case (c.Use == api.SandboxCredentialUseForward) != (c.URL != ""), c.URL != "" && !api.ValidSandboxForwardURL(c.URL):
		return errors.New("a forward, and only one, has an https URL")
	}
	if prob := api.ValidateSandboxCredentialRules("allow", c.Allow); prob != nil {
		return errors.New(prob.Detail)
	}
	return nil
}

func parseBrokerCA(certPEM, keyPEM string) (*x509.Certificate, crypto.Signer, error) {
	cb, _ := pem.Decode([]byte(certPEM))
	kb, _ := pem.Decode([]byte(keyPEM))
	if cb == nil || cb.Type != "CERTIFICATE" || kb == nil {
		return nil, nil, fmt.Errorf("%w: the CA needs a PEM certificate and key", ErrBadBroker)
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || !cert.IsCA || !cert.BasicConstraintsValid {
		return nil, nil, fmt.Errorf("%w: the CA certificate is not a CA", ErrBadBroker)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		if parsed, err = x509.ParseECPrivateKey(kb.Bytes); err != nil {
			return nil, nil, fmt.Errorf("%w: the CA key: %w", ErrBadBroker, err)
		}
	}
	signer, ok := parsed.(crypto.Signer)
	if !ok {
		return nil, nil, fmt.Errorf("%w: the CA key cannot sign", ErrBadBroker)
	}
	pub, ok := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(cert.PublicKey) {
		return nil, nil, fmt.Errorf("%w: the CA key is not the certificate's", ErrBadBroker)
	}
	return cert, signer, nil
}

// ValidBrokerHost is a credential host: a DNS name of at least two labels,
// or *. and one.
func ValidBrokerHost(h string) bool {
	return validHostname(strings.TrimPrefix(h, "*.")) && h == strings.ToLower(h)
}

// brokerHostMatches: a name matches itself; *.example.com matches every
// name below example.com, not example.com itself.
func brokerHostMatches(rule, host string) bool {
	if suffix, ok := strings.CutPrefix(rule, "*."); ok {
		return strings.HasSuffix(host, "."+suffix)
	}
	return rule == host
}

// credentialsFor are the credentials that may go to host.
func (b *Broker) credentialsFor(host string) []BrokerCredential {
	var out []BrokerCredential
	for _, c := range b.creds {
		for _, rule := range c.Hosts {
			if brokerHostMatches(rule, host) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// Brokers reports whether any credential may go to host, or package rules
// read it: only then is a connection to it terminated.
func (b *Broker) Brokers(host string) bool {
	return b != nil && (len(b.credentialsFor(host)) > 0 || b.packages.Active() && packagefirewall.Guards(host))
}

// leaf is host's certificate from the session's CA, cached until an hour
// before it expires.
func (b *Broker) leaf(host string) (*tls.Certificate, error) {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if c, ok := b.leaves[host]; ok && now.Add(brokerLeafRenewBefore).Before(c.Leaf.NotAfter) {
		return c, nil
	}
	if b.leafKey == nil {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		b.leafKey = key
	}
	key := b.leafKey
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	if !now.Before(b.ca.NotAfter) {
		// A fork outlived its source's CA: no client would take the leaf.
		return nil, ErrBrokerCAExpired
	}
	notAfter := now.Add(brokerLeafValidity)
	if notAfter.After(b.ca.NotAfter) {
		notAfter = b.ca.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, b.ca, &key.PublicKey, b.caKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{Certificate: [][]byte{der, b.ca.Raw}, PrivateKey: key, Leaf: leaf}
	if len(b.leaves) >= api.AgentEgressBrokerLeavesMax {
		// A full cache drops one certificate; a name that comes back costs
		// one signature.
		for h := range b.leaves {
			delete(b.leaves, h)
			break
		}
	}
	b.leaves[host] = c
	return c, nil
}

// scrubPair is a form of a value the request carried and what the response
// gets in its place.
type scrubPair struct{ secret, placeholder string }

// rewrite swaps the placeholders of creds in req, where each credential
// allows, adds an npm token to a package read without one, and returns how many it swapped and every form of a
// value it put in (for scrubbing the response): the value, its query and
// path escapes, and a Basic token that carries it.
func rewrite(req *http.Request, creds []BrokerCredential) (int, []scrubPair) {
	var swaps int
	var used []scrubPair
	for _, c := range creds {
		n := 0
		if c.Use == api.SandboxCredentialUseNPM {
			if (req.Method != http.MethodGet && req.Method != http.MethodHead) || len(req.Header.Values("Authorization")) > 0 {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+c.Value)
			n++
		} else if vals := req.Header.Values("Authorization"); len(vals) > 0 {
			out := make([]string, len(vals))
			for i, v := range vals {
				var k int
				out[i], k = swapAuthorization(v, c.Placeholder, c.Value)
				n += k
				if k > 0 && len(v) > 6 && strings.EqualFold(v[:6], "basic ") {
					used = append(used, scrubPair{strings.TrimSpace(out[i][6:]), strings.TrimSpace(v[6:])})
				}
			}
			req.Header["Authorization"] = out
		}
		for _, name := range c.Headers {
			vals := req.Header.Values(name)
			if len(vals) == 0 {
				continue
			}
			out := make([]string, len(vals))
			for i, v := range vals {
				n += strings.Count(v, c.Placeholder)
				out[i] = strings.ReplaceAll(v, c.Placeholder, c.Value)
			}
			req.Header[name] = out
		}
		if len(c.Query) > 0 && req.URL.RawQuery != "" {
			var k int
			req.URL.RawQuery, k = swapQuery(req.URL.RawQuery, c)
			n += k
		}
		if n > 0 {
			swaps += n
			used = append(used, scrubPair{c.Value, c.Placeholder})
			for _, esc := range []string{url.QueryEscape(c.Value), url.PathEscape(c.Value)} {
				if esc != c.Value {
					used = append(used, scrubPair{esc, c.Placeholder})
				}
			}
		}
	}
	// Longest first: one form may hold another.
	slices.SortStableFunc(used, func(a, b scrubPair) int { return len(b.secret) - len(a.secret) })
	return swaps, used
}

// swapAuthorization swaps placeholder in an Authorization value, inside
// the base64 of a Basic one too.
func swapAuthorization(v, placeholder, value string) (string, int) {
	if scheme, rest, ok := strings.Cut(v, " "); ok && strings.EqualFold(scheme, "Basic") {
		raw := strings.TrimSpace(rest)
		if dec, err := base64.StdEncoding.DecodeString(raw); err == nil && strings.Contains(string(dec), placeholder) {
			n := strings.Count(string(dec), placeholder)
			return scheme + " " + base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(string(dec), placeholder, value))), n
		}
	}
	return strings.ReplaceAll(v, placeholder, value), strings.Count(v, placeholder)
}

// swapQuery swaps placeholder in the values of c's named query parameters
// and leaves every other byte of the query as it was.
func swapQuery(raw string, c BrokerCredential) (string, int) {
	parts := strings.Split(raw, "&")
	n := 0
	for i, part := range parts {
		k, v, ok := strings.Cut(part, "=")
		if !ok || !strings.Contains(v, c.Placeholder) {
			continue
		}
		name, err := url.QueryUnescape(k)
		if err != nil {
			continue
		}
		for _, q := range c.Query {
			if name == q {
				n += strings.Count(v, c.Placeholder)
				parts[i] = k + "=" + strings.ReplaceAll(v, c.Placeholder, url.QueryEscape(c.Value))
				break
			}
		}
	}
	return strings.Join(parts, "&"), n
}

// scrubResponse puts the placeholder back wherever a response header
// echoes a form of a value the request carried: a redirect's Location
// repeats the query, an error may repeat the Authorization header.
func scrubResponse(h http.Header, used []scrubPair) {
	if len(used) == 0 {
		return
	}
	for name, vals := range h {
		for i, v := range vals {
			for _, p := range used {
				if strings.Contains(v, p.secret) {
					v = strings.ReplaceAll(v, p.secret, p.placeholder)
				}
			}
			vals[i] = v
		}
		h[name] = vals
	}
}
