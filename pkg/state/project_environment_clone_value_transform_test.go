// adr: 590
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// A full clone's intended value changes are proven by a digest of the
// difference, so publication accepts exactly that change (ADR-590 amendment
// 2026-12-18).
func TestCloneValueTransformDigest(t *testing.T) {
	vars := map[string]string{"AUTH_SITE_URL": "https://shop.example", "PLAIN": "1"}
	stageVars := map[string]string{"AUTH_SITE_URL": "https://stage.example", "PLAIN": "1"}
	secrets := map[string]string{"AUTH_JWT_KEY_A": `\x01`, "AUTH_EMAIL_API_KEY": `\x02`, "OTHER": `\x03`}
	stageSecrets := map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x03`}

	same, err := state.CloneValueTransformDigestForTest(vars, vars, secrets, secrets)
	if err != nil || same != "" {
		t.Fatalf("unchanged values digest = %q, %v", same, err)
	}
	digest, err := state.CloneValueTransformDigestForTest(vars, stageVars, secrets, stageSecrets)
	if err != nil || len(digest) != 64 {
		t.Fatalf("digest = %q, %v", digest, err)
	}
	again, _ := state.CloneValueTransformDigestForTest(vars, stageVars, secrets, stageSecrets)
	if again != digest {
		t.Fatal("digest is not deterministic")
	}
	// A managed credential never enters the digest.
	withManaged := map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x03`, "managed:DATABASE_URL": `\x09`}
	if got, _ := state.CloneValueTransformDigestForTest(vars, stageVars, secrets, withManaged); got != digest {
		t.Fatal("managed credential changed the digest")
	}

	tests := []struct {
		name          string
		targetVars    map[string]string
		targetSecrets map[string]string
		digest        string
		want          bool
	}{
		{"the recorded change", stageVars, stageSecrets, digest, true},
		{"no recorded change", stageVars, stageSecrets, "", false},
		{"another variable value", map[string]string{"AUTH_SITE_URL": "https://evil.example", "PLAIN": "1"}, stageSecrets, digest, false},
		{"an extra secret", stageVars, map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x03`, "EXTRA": `\x05`}, digest, false},
		{"a kept secret changed", stageVars, map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x06`}, digest, false},
		{"a dropped secret kept", stageVars, map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x03`, "AUTH_EMAIL_API_KEY": `\x02`}, digest, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := state.CloneTransformedTargetMatchesForTest(vars, tc.targetVars, secrets, tc.targetSecrets, tc.digest); got != tc.want {
				t.Fatalf("matches = %v, want %v", got, tc.want)
			}
		})
	}
	// The managed credential of the expected values must still be the
	// target's: a stage holding another one does not match.
	if state.CloneTransformedTargetMatchesForTest(vars, stageVars, map[string]string{"AUTH_JWT_KEY_A": `\x01`, "AUTH_EMAIL_API_KEY": `\x02`, "OTHER": `\x03`, "managed:DATABASE_URL": `\x09`},
		map[string]string{"AUTH_JWT_KEY_B": `\x04`, "OTHER": `\x03`, "managed:DATABASE_URL": `\x0a`}, digest) {
		t.Fatal("a different managed credential matched")
	}
}
