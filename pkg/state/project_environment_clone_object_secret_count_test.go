package state

import "testing"

// A keyless binding carries five prefixed variables, or eight with the AWS SDK
// defaults; a keyed binding carries six. Clone preparation proofs must accept
// each shape (ADR-20261210085843 amendment 3).
func TestCloneObjectBindingSecretCount(t *testing.T) {
	keyed := ObjectS3Credential{}
	keyless := ObjectS3Credential{Keyless: true}
	for _, tc := range []struct {
		name string
		c    ObjectS3Credential
		n    int
		want bool
	}{
		{"keyed six", keyed, 6, true},
		{"keyed five", keyed, 5, false},
		{"keyless five", keyless, 5, true},
		{"keyless eight", keyless, 8, true},
		{"keyless six", keyless, 6, false},
	} {
		if got := cloneObjectBindingSecretCount(tc.c, tc.n); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
