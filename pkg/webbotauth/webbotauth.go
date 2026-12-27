// Package webbotauth signs HTTP requests as Gregale's browsers, so a site can
// tell them from anyone who copies their User-Agent (ADR-20261226130000). It
// is Web Bot Auth: RFC 9421 signatures over the request's authority, and a
// directory of the public key that verifiers fetch.
package webbotauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// Lifetime is how long a signature is good for. It covers the authority
	// and not the path, so whoever sees one can reuse it on that site until then.
	Lifetime = 2 * time.Minute
	// DirectoryPath is where verifiers look for the key.
	DirectoryPath = "/.well-known/http-message-signatures-directory"
	// DirectoryType is the directory's media type.
	DirectoryType = "application/http-message-signatures-directory+json"

	// DefaultAgent serves the production directory.
	DefaultAgent = "https://api.gregale.dev"

	requestTag        = "web-bot-auth"
	directoryTag      = "http-message-signatures-directory"
	directoryLifetime = 5 * time.Minute
	maxAuthorityBytes = 260 // A 253-byte name and a port.
)

// Headers are the headers of a signed request.
type Headers struct {
	Agent     string `json:"signature_agent"`
	Input     string `json:"signature_input"`
	Signature string `json:"signature"`
}

// Signer holds the platform's signing key.
type Signer struct {
	key    ed25519.PrivateKey
	keyID  string
	agent  string
	random io.Reader
}

// Load reads an Ed25519 key (PKCS#8 PEM) from path. agent is the https origin
// that serves the key's directory.
func Load(path, agent string) (*Signer, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the operator's key path
	if err != nil {
		return nil, fmt.Errorf("web bot auth: read key: %w", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("web bot auth: the key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("web bot auth: parse key: %w", err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("web bot auth: the key must be Ed25519")
	}
	return New(key, agent)
}

// New is a Signer for key whose directory is at agent.
func New(key ed25519.PrivateKey, agent string) (*Signer, error) {
	u, err := url.Parse(agent)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("web bot auth: the agent must be an https origin, such as https://api.example.com")
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("web bot auth: the key must be Ed25519")
	}
	host, err := Authority(u.Host)
	if err != nil {
		return nil, err
	}
	return &Signer{key: key, keyID: thumbprint(publicX(key)), agent: "https://" + host, random: rand.Reader}, nil
}

func publicX(key ed25519.PrivateKey) string {
	pub, _ := key.Public().(ed25519.PublicKey)
	return base64.RawURLEncoding.EncodeToString(pub)
}

// thumbprint is the key's RFC 8037 JWK thumbprint.
func thumbprint(x string) string {
	sum := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + x + `"}`))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Authority is an https URL host as a signature covers it: lower case, without
// the default port. It refuses anything that is not a public name.
func Authority(host string) (string, error) {
	host = strings.ToLower(host)
	name := host
	if h, port, err := net.SplitHostPort(host); err == nil {
		if name = h; port == "443" {
			host = h
		} else if strings.Trim(port, "0123456789") != "" || port == "" {
			return "", errors.New("web bot auth: the authority's port is not a number")
		}
	}
	if len(host) > maxAuthorityBytes || !strings.Contains(name, ".") || net.ParseIP(name) != nil ||
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-.") != "" || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return "", errors.New("web bot auth: the authority must be a public host name")
	}
	return host, nil
}

// Sign signs requests to authority, as Authority returns it.
func (s *Signer) Sign(now time.Time, authority string) (Headers, error) {
	authority, err := Authority(authority)
	if err != nil {
		return Headers{}, err
	}
	agent := `"` + s.agent + `"`
	params, sig, err := s.sign(now, Lifetime, requestTag, []component{{`"@authority"`, authority}, {`"signature-agent"`, agent}})
	if err != nil {
		return Headers{}, err
	}
	return Headers{Agent: agent, Input: params, Signature: sig}, nil
}

type component struct{ id, value string }

// sign is RFC 9421 §2.5 and §3.1 over components, labelled sig1.
func (s *Signer) sign(now time.Time, lifetime time.Duration, tag string, components []component) (input, signature string, err error) {
	nonce := make([]byte, 32)
	if _, err := io.ReadFull(s.random, nonce); err != nil {
		return "", "", fmt.Errorf("web bot auth: nonce: %w", err)
	}
	ids := make([]string, 0, len(components))
	for _, c := range components {
		ids = append(ids, c.id)
	}
	params := fmt.Sprintf(`(%s);created=%d;keyid="%s";alg="ed25519";expires=%d;nonce="%s";tag="%s"`, strings.Join(ids, " "), now.Unix(), s.keyID,
		now.Add(lifetime).Unix(), base64.StdEncoding.EncodeToString(nonce), tag)
	return "sig1=" + params, "sig1=:" + base64.StdEncoding.EncodeToString(ed25519.Sign(s.key, signatureBase(components, params))) + ":", nil
}

func signatureBase(components []component, params string) []byte {
	var b strings.Builder
	for _, c := range components {
		b.WriteString(c.id + ": " + c.value + "\n")
	}
	b.WriteString(`"@signature-params": ` + params)
	return []byte(b.String())
}

// Directory is the key directory's body, with the signature that proves the
// agent's own host holds the key. It signs for no other host, whatever the
// request asked for.
func (s *Signer) Directory(now time.Time) (body []byte, input, signature string, err error) {
	x := publicX(s.key)
	body, err = json.Marshal(map[string]any{"keys": []map[string]string{{"kty": "OKP", "crv": "Ed25519", "x": x, "kid": s.keyID, "use": "sig"}}})
	if err != nil {
		return nil, "", "", fmt.Errorf("web bot auth: directory: %w", err)
	}
	input, signature, err = s.sign(now, directoryLifetime, directoryTag, []component{{`"@authority";req`, strings.TrimPrefix(s.agent, "https://")}})
	return body, input, signature, err
}

// Handler serves the directory at DirectoryPath.
func (s *Signer) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body, input, signature, err := s.Directory(time.Now())
		if err != nil {
			http.Error(w, "the key directory is unavailable", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		h.Set("Content-Type", DirectoryType)
		// Shorter than the signature's life, so a cache never serves a stale one.
		h.Set("Cache-Control", "public, max-age=120")
		h.Set("Signature-Input", input)
		h.Set("Signature", signature)
		_, _ = w.Write(body)
	})
}

// FromEnv is the Signer for the key FAAS_BROWSER_SIGNING_KEY_PATH names, whose
// directory FAAS_BROWSER_SIGNING_AGENT serves; nil without a key.
func FromEnv(getenv func(string) string) (*Signer, error) {
	path := strings.TrimSpace(getenv("FAAS_BROWSER_SIGNING_KEY_PATH"))
	if path == "" {
		return nil, nil
	}
	agent := strings.TrimSpace(getenv("FAAS_BROWSER_SIGNING_AGENT"))
	if agent == "" {
		agent = DefaultAgent
	}
	return Load(path, agent)
}
