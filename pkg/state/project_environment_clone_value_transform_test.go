// adr: 590
package state_test

import (
	"errors"
	"reflect"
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

// Only a capture with a Data API or Auth login is transformed: the previous
// release refuses such a capture, and publishes any other exactly as
// captured. Without a transform a fresh copy of one is refused, and an
// override can drop a variable (ADR-590 amendment 2026-12-18).
func TestCloneTransformedValuesFollowTheLogins(t *testing.T) {
	captured := map[string]string{"GOTRUE_EXTERNAL_PHONE_ENABLED": "true", "AUTH_SITE_URL": "https://shop.example.com"}
	transform := func(_ string, _ []state.ProjectEnvironmentCloneAppValues) (map[string]state.ProjectEnvironmentCloneValueOverride, error) {
		return map[string]state.ProjectEnvironmentCloneValueOverride{"app": {
			Variables: map[string]string{"AUTH_SITE_URL": "https://stage.example.com"}, DropVariables: []string{"GOTRUE_EXTERNAL_PHONE_ENABLED"}}}, nil
	}
	got, err := state.CloneTransformedVariablesForTest(false, transform, captured)
	if err != nil || !reflect.DeepEqual(got, captured) {
		t.Fatalf("without new logins = %v, %v; want the capture", got, err)
	}
	got, err = state.CloneTransformedVariablesForTest(true, transform, captured)
	if want := map[string]string{"AUTH_SITE_URL": "https://stage.example.com"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("with new logins = %v, %v; want %v", got, err, want)
	}
	if _, err := state.CloneTransformedVariablesForTest(true, nil, captured); !errors.Is(err, state.ErrProjectEnvironmentCloneValueTransformRequired) {
		t.Fatalf("new logins without a transform = %v", err)
	}
}
