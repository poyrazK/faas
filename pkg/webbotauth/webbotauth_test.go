// adr: 20261226130000 — the signature a verifier rebuilds, the key directory
// and the hosts that are never signed.
package webbotauth

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// verify checks a labelled signature over components with key.
func verify(t *testing.T, key ed25519.PublicKey, label, input, signature string, components []component) bool {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(signature, label+"=:"), ":"))
	if err != nil {
		t.Fatalf("signature %q: %v", signature, err)
	}
	return ed25519.Verify(key, signatureBase(components, strings.TrimPrefix(input, label+"=")), raw)
}

// The example of Cloudflare's Web Bot Auth documentation, made by another
// implementation: our signature base and thumbprint must agree with it.
func TestPublishedExample(t *testing.T) {
	const x = "JrQLj5P_89iXES9-vFgrIy29clF9CC_oPPsw3c5D0bs"
	pub, err := base64.RawURLEncoding.DecodeString(x)
	if err != nil {
		t.Fatal(err)
	}
	if got := thumbprint(x); got != "poqkLGiymh_W0uP6PZFw-dvez3QJT5SolqXBCW38r0U" {
		t.Errorf("thumbprint = %s", got)
	}
	input := `sig2=("@authority" "signature-agent");created=1735689600;keyid="poqkLGiymh_W0uP6PZFw-dvez3QJT5SolqXBCW38r0U";alg="ed25519";expires=1735693200;` +
		`nonce="e8N7S2MFd/qrd6T2R3tdfAuuANngKI7LFtKYI/vowzk4lAZYadIX6wW25MwG7DCT9RUKAJ0qVkU0mEeLElW1qg==";tag="web-bot-auth"`
	if !verify(t, pub, "sig2", input, "sig2=:jdq0SqOwHdyHr9+r5jw3iYZH6aNGKijYp/EstF4RQTQdi5N5YYKrD+mCT1HA1nZDsi6nJKuHxUi/5Syp3rLWBA==:",
		[]component{{`"@authority"`, "example.com"}, {`"signature-agent"`, `"https://signature-agent.test"`}}) {
		t.Error("the published example does not verify over our signature base")
	}
}

func testSigner(t *testing.T) (*Signer, ed25519.PublicKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path, "https://API.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	return s, pub
}

func TestSign(t *testing.T) {
	s, pub := testSigner(t)
	now := time.Unix(1_800_000_000, 0)
	h, err := s.Sign(now, "Shop.Example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	covered := func(authority string) []component {
		return []component{{`"@authority"`, authority}, {`"signature-agent"`, h.Agent}}
	}
	if h.Agent != `"https://api.example.com"` || !verify(t, pub, "sig1", h.Input, h.Signature, covered("shop.example.com")) {
		t.Errorf("headers %+v do not verify", h)
	}
	if verify(t, pub, "sig1", h.Input, h.Signature, covered("other.example.com")) {
		t.Error("the signature verifies for another site")
	}
	if !strings.Contains(h.Input, ";created=1800000000;") || !strings.Contains(h.Input, ";expires=1800000120;") || !strings.HasSuffix(h.Input, `;tag="web-bot-auth"`) {
		t.Errorf("input = %s", h.Input)
	}
	again, err := s.Sign(now, "shop.example.com")
	if err != nil || again.Signature == h.Signature {
		t.Errorf("two signatures share a nonce: %v", err)
	}
	for _, host := range []string{"", "localhost", "10.0.0.1", "[::1]:443", "a b.com", "x.com\r\nEvil: 1", "x.com\"", ".com", "a..b", "x.com:", "x.com:9x", strings.Repeat("a", 300) + ".com"} {
		if _, err := s.Sign(now, host); err == nil {
			t.Errorf("signed for %q", host)
		}
	}
}

func TestDirectory(t *testing.T) {
	s, pub := testSigner(t)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://evil.example.net"+DirectoryPath, nil))
	body, input, sig := w.Body.Bytes(), w.Header().Get("Signature-Input"), w.Header().Get("Signature")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != DirectoryType {
		t.Fatalf("directory = %d %v", w.Code, w.Header())
	}
	if !verify(t, pub, "sig1", input, sig, []component{{`"@authority";req`, "api.example.com"}}) || !strings.HasSuffix(input, `;tag="http-message-signatures-directory"`) {
		t.Errorf("directory signature %s %s does not verify", input, sig)
	}
	var set struct{ Keys []map[string]string }
	if err := json.Unmarshal(body, &set); err != nil || len(set.Keys) != 1 || set.Keys[0]["x"] != base64.RawURLEncoding.EncodeToString(pub) || set.Keys[0]["d"] != "" {
		t.Errorf("directory = %s, %v", body, err)
	}
}

func TestNewRefusesOtherAgents(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil)
	for _, agent := range []string{"", "http://api.example.com", "https://api.example.com/keys", "https://localhost", "https://u@api.example.com", "https://api.example.com?x=1"} {
		if _, err := New(key, agent); err == nil {
			t.Errorf("agent %q taken", agent)
		}
	}
}

func TestFromEnv(t *testing.T) {
	if s, err := FromEnv(func(string) string { return "" }); s != nil || err != nil {
		t.Errorf("without a key: %v, %v", s, err)
	}
	if _, err := FromEnv(func(k string) string {
		return map[string]string{"FAAS_BROWSER_SIGNING_KEY_PATH": filepath.Join(t.TempDir(), "none")}[k]
	}); err == nil {
		t.Error("a missing key file was taken")
	}
}
