package api_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RFC 6238 appendix B, SHA-1, the last six of its eight digits.
func TestSandboxTOTPCodeRFC6238(t *testing.T) {
	seed := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // "12345678901234567890"
	for _, tc := range []struct {
		unix int64
		want string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}} {
		got, ok := api.SandboxTOTPCode(seed, time.Unix(tc.unix, 0))
		if !ok || got != tc.want {
			t.Fatalf("code at %d = %q, %v; want %q", tc.unix, got, ok, tc.want)
		}
	}
	lower, _ := api.SandboxTOTPCode("gezd gnbv gy3t qojq gezd gnbv gy3t qojq", time.Unix(59, 0))
	if lower != "287082" {
		t.Fatalf("a spaced lowercase seed gives %q", lower)
	}
	for _, bad := range []string{"", "not base32!", "GEZDGNBV"} {
		if _, ok := api.SandboxTOTPCode(bad, time.Unix(59, 0)); ok {
			t.Fatalf("seed %q gave a code", bad)
		}
	}
}

func TestValidateSandboxTypedCredentials(t *testing.T) {
	seed := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	typed := func(mod func(*api.SandboxCredential)) []api.SandboxCredential {
		c := api.SandboxCredential{Use: "type", Name: "acme", Hosts: []string{"login.acme.com"}, Value: "pw"}
		mod(&c)
		return []api.SandboxCredential{c}
	}
	ok := [][]api.SandboxCredential{
		typed(func(*api.SandboxCredential) {}),
		typed(func(c *api.SandboxCredential) { c.TOTP, c.Value = true, seed }),
		typed(func(c *api.SandboxCredential) {
			c.Value, c.Secret = "", &api.SandboxCredentialSecret{Group: "g", Key: "K"}
		}),
		append(typed(func(*api.SandboxCredential) {}), api.SandboxCredential{Env: "TOKEN", Hosts: []string{"api.acme.com"}, Value: "12345678"}),
	}
	for i, creds := range ok {
		if p := api.ValidateSandboxCredentials(creds); p != nil {
			t.Fatalf("case %d refused: %s", i, p.Detail)
		}
	}
	for _, tc := range []struct {
		creds []api.SandboxCredential
		want  string
	}{
		{typed(func(c *api.SandboxCredential) { c.Use = "paste" }), "use must be broker, type, npm, model, forward or rules"},
		{typed(func(c *api.SandboxCredential) { c.Name = "Acme" }), ".name must be"},
		{typed(func(c *api.SandboxCredential) { c.Env = "X" }), "takes no env"},
		{typed(func(c *api.SandboxCredential) { c.Hosts = nil }), "1 to 10 sites"},
		{typed(func(c *api.SandboxCredential) { c.Hosts = []string{"10.0.0.1"} }), "lowercase DNS name"},
		{typed(func(c *api.SandboxCredential) { c.Value = "" }), "exactly one of secret and value"},
		{typed(func(c *api.SandboxCredential) { c.Value = "tab\there" }), "printable ASCII"},
		{typed(func(c *api.SandboxCredential) { c.TOTP = true }), "TOTP seed"},
		{append(typed(func(*api.SandboxCredential) {}), typed(func(*api.SandboxCredential) {})...), "repeats another"},
		{[]api.SandboxCredential{{Env: "TOKEN", Name: "x", Hosts: []string{"api.acme.com"}, Value: "12345678"}}, "go with use type"},
	} {
		p := api.ValidateSandboxCredentials(tc.creds)
		if p == nil || !strings.Contains(p.Detail, tc.want) {
			t.Fatalf("got %v, want a refusal with %q", p, tc.want)
		}
	}
}
