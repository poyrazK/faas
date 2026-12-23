package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidateOrgName(t *testing.T) {
	cases := []struct {
		name, raw, want string
		ok              bool
	}{
		{"plain", "Acme Inc.", "Acme Inc.", true},
		{"trimmed", "  Acme  ", "Acme", true},
		{"initials", "A.B. Corp", "A.B. Corp", true},
		{"host name", "acme.dev", "", false},
		{"bare host link", "Reset at www.evil.example", "", false},
		{"path", "Acme evil.example/reset", "", false},
		{"email", "Mail support@evil.example", "", false},
		{"unicode", "Şirket Ö", "Şirket Ö", true},
		{"at the limit", strings.Repeat("é", api.OrgNameMaxChars), strings.Repeat("é", api.OrgNameMaxChars), true},
		{"empty", "   ", "", false},
		{"too long", strings.Repeat("a", api.OrgNameMaxChars+1), "", false},
		{"link", "Acme https://evil.example", "", false},
		{"markup", "<b>Acme</b>", "", false},
		{"newline", "Acme\nYour account is locked", "", false},
		{"bidi override", "Acme\u202Eevil", "", false},
		{"zero width", "Ac\u200Bme", "", false},
		{"invalid utf8", "Acme\xff", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := api.ValidateOrgName(tc.raw)
			if (reason == "") != tc.ok || got != tc.want {
				t.Fatalf("ValidateOrgName(%q) = %q, %q; want %q, ok=%v", tc.raw, got, reason, tc.want, tc.ok)
			}
		})
	}
}
