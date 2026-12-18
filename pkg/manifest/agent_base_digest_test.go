package manifest

import (
	"strings"
	"testing"
)

// ADR-20261027090010 §2: a release manifest may pin the agent base it was
// built with. The key is optional, so releases that carry none still parse.
func TestValidate_AgentBaseDigest(t *testing.T) {
	const builder = "  builder_base_digest: 2222222222222222222222222222222222222222222222222222222222222222\n"
	digest := strings.Repeat("a", 64)
	cases := []struct {
		name, add, wantErr string
	}{
		{"absent", "", ""},
		{"digest", "  agent_base_digest: " + digest + "\n", ""},
		{"not a digest", "  agent_base_digest: latest\n", `release.agent_base_digest: "latest" must be a 64-char sha256 digest`},
		{"prefixed", "  agent_base_digest: sha256:" + digest + "\n", "release.agent_base_digest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(validManifest, builder) {
				t.Fatal("validManifest has no release.builder_base_digest line to anchor on")
			}
			text := strings.Replace(validManifest, builder, builder+tc.add, 1)
			m, err := Parse([]byte(text))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			errs := m.Validate()
			if tc.wantErr == "" {
				if errs != nil {
					t.Fatalf("Validate = %v, want nil", errs)
				}
				if tc.add != "" && m.Release.AgentBaseDigest != digest {
					t.Fatalf("AgentBaseDigest = %q, want %q", m.Release.AgentBaseDigest, digest)
				}
				return
			}
			if errs == nil || !strings.Contains(errs.Error(), tc.wantErr) {
				t.Fatalf("Validate = %v, want error containing %q", errs, tc.wantErr)
			}
		})
	}
}

// The sandbox preset image digests are optional like agent_base_digest and
// validated the same way.
func TestValidate_SandboxPresetDigests(t *testing.T) {
	const builder = "  builder_base_digest: 2222222222222222222222222222222222222222222222222222222222222222\n"
	digest := strings.Repeat("b", 64)
	for _, key := range []string{"sandbox_code_interpreter_digest", "sandbox_ubuntu_digest", "sandbox_desktop_digest"} {
		t.Run(key, func(t *testing.T) {
			ok, err := Parse([]byte(strings.Replace(validManifest, builder, builder+"  "+key+": "+digest+"\n", 1)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if errs := ok.Validate(); errs != nil {
				t.Fatalf("Validate = %v, want nil", errs)
			}
			got := map[string]string{
				"sandbox_code_interpreter_digest": ok.Release.SandboxCodeInterpreterDigest,
				"sandbox_ubuntu_digest":           ok.Release.SandboxUbuntuDigest,
				"sandbox_desktop_digest":          ok.Release.SandboxDesktopDigest,
			}[key]
			if got != digest {
				t.Fatalf("%s = %q, want %q", key, got, digest)
			}
			bad, err := Parse([]byte(strings.Replace(validManifest, builder, builder+"  "+key+": latest\n", 1)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if errs := bad.Validate(); errs == nil || !strings.Contains(errs.Error(), "release."+key+`: "latest" must be a 64-char sha256 digest`) {
				t.Fatalf("Validate = %v, want a release.%s digest error", errs, key)
			}
		})
	}
}
