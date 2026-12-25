package workloadidentity

import (
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// adr: 20261223213000 — a sandbox token names its account and identity, lasts
// at most five minutes, and is no use against Gregale's own services.
func TestMintSandbox(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewSigner(key, DefaultIssuer, "kid-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const account, sandbox = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	now := time.Unix(1_800_000_000, 0)
	tok, err := signer.MintSandbox(now, account, sandbox, "ci-runner", "sts.amazonaws.com")
	if err != nil || tok.ExpiresIn != 300 {
		t.Fatalf("mint = %+v, %v", tok, err)
	}
	parsed, err := jwt.ParseSigned(tok.AccessToken, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	var c SandboxClaims
	if err := parsed.Claims(&key.PublicKey, &c); err != nil {
		t.Fatal(err)
	}
	if c.Subject != "account:"+account+":sandbox:ci-runner" || c.Issuer != DefaultIssuer || !c.Audience.Contains("sts.amazonaws.com") ||
		c.AccountID != account || c.SandboxID != sandbox || c.Identity != "ci-runner" || c.ID == "" || !c.Expiry.Time().Equal(now.Add(5*time.Minute)) {
		t.Fatalf("claims = %+v", c)
	}
	verifier, err := NewVerifier(signer.JWKS(), DefaultIssuer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.Verify(tok.AccessToken, "sts.amazonaws.com", now); err == nil {
		t.Fatal("a sandbox token verified as an app identity")
	}
	for name, tc := range map[string]struct{ account, sandbox, identity, audience string }{
		"reserved audience":           {account, sandbox, "ci-runner", QueuesAudience},
		"reserved audience, any case": {account, sandbox, "ci-runner", "Gregale:queues"},
		"no audience":                 {account, sandbox, "ci-runner", ""},
		"audience with a space":       {account, sandbox, "ci-runner", "a b"},
		"no account":                  {"", sandbox, "ci-runner", "aud"},
		"no sandbox":                  {account, "", "ci-runner", "aud"},
		"identity with a colon":       {account, sandbox, "ci:admin", "aud"},
		"no identity":                 {account, sandbox, "", "aud"},
	} {
		if tok, err := signer.MintSandbox(now, tc.account, tc.sandbox, tc.identity, tc.audience); err == nil || tok.AccessToken != "" {
			t.Errorf("%s was minted", name)
		}
	}
	var unset *Signer
	if _, err := unset.MintSandbox(now, account, sandbox, "ci-runner", "aud"); err == nil {
		t.Error("a missing signer minted")
	}
}

func TestValidSandboxIdentity(t *testing.T) {
	for name, want := range map[string]bool{"ci-runner": true, "abc": true, "a1-2b": true, strings.Repeat("a", 40): true,
		"": false, "ab": false, strings.Repeat("a", 41): false, "-ab": false, "ab-": false, "CI": false, "a:b": false, "a.b": false, "abc\n": false} {
		if got := ValidSandboxIdentity(name); got != want {
			t.Errorf("%q = %v", name, got)
		}
	}
}
