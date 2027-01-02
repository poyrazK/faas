package workloadidentity

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"
)

// adr: 20270101160500 — apid takes only the assertion vmmd signs for a
// session's relay connection, and only while it lasts.
func TestVerifySandboxRelay(t *testing.T) {
	signer := func() *Signer {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewSigner(key, DefaultIssuer, "kid-1", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	const account, sandbox = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	now := time.Unix(1_800_000_000, 0)
	ours := signer()
	v, err := NewVerifier(ours.JWKS(), DefaultIssuer)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := ours.MintSandboxRelay(now, account, sandbox, "vm")
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.VerifySandboxRelay(relay.jwt, now)
	if err != nil || c.AccountID != account || c.SandboxID != sandbox || c.InstanceID != "vm" {
		t.Fatalf("claims = %+v, %v", c, err)
	}
	if _, err := v.VerifySandboxRelay(relay.jwt, now.Add(DefaultTokenTTL+time.Minute)); err == nil {
		t.Error("an expired assertion was accepted")
	}
	forged, err := signer().MintSandboxRelay(now, account, sandbox, "vm")
	if err != nil {
		t.Fatal(err)
	}
	// The token a process in the session can ask for.
	own, err := ours.MintSandbox(now, account, sandbox, "ci-runner", "sts.amazonaws.com")
	if err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"another key": forged.jwt, "the session's own token": own.AccessToken, "nothing": "", "not a token": "a.b.c"} {
		if _, err := v.VerifySandboxRelay(token, now); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
