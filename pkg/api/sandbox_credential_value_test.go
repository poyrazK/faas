package api

import (
	"strings"
	"testing"
)

// adr: 20261208174206 §1 — a value is printable ASCII, so the proxy can put
// it in a header or a query and its JSON is at most twice its length.
func TestValidSandboxCredentialValue(t *testing.T) {
	for v, want := range map[string]bool{
		"ghp_abc123":                 true,
		"sk-proj with space & <tag>": true,
		"":                           false,
		"42":                         false,
		"a\nb":                       false,
		"a\tb":                       false,
		"tökén":                      false,
		strings.Repeat("x", SandboxCredentialValueMaxBytes):   true,
		strings.Repeat("x", SandboxCredentialValueMaxBytes+1): false,
	} {
		if got := ValidSandboxCredentialValue(v); got != want {
			t.Errorf("ValidSandboxCredentialValue(%.20q) = %v, want %v", v, got, want)
		}
	}
}
