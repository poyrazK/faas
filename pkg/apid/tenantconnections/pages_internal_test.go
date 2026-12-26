package tenantconnections

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestTenantLabel(t *testing.T) {
	long := strings.Repeat("é", api.TenantOAuthClientNameMaxChars)
	for in, want := range map[string]string{
		"Acme & Söhne":             "Acme & Söhne",
		"Acme\u202egnp.exe\u200b":  "Acmegnp.exe",
		"Acme\r\n\t  Inc\u2028Ltd": "Acme Inc Ltd",
		"\u2066\x00 \u200f":        "\ufffd",
		" \u200b ":                 "your account",
		long:                       long,
		long + "é":                 long + "…",
	} {
		if got := tenantLabel(in); got != want {
			t.Errorf("tenantLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
