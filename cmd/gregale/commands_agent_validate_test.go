package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261223120000 §1 — `gregale agent validate` checks the section and
// its prompt files without deploying, and follows no link.
func TestValidateAgentSource(t *testing.T) {
	const manifest = "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n    triggers: [{ schedule: \"0 6 * * 1\" }]\n"
	for _, tc := range []struct {
		name, manifest string
		prompt         func(t *testing.T, path string)
		want           string // empty: valid
	}{
		{"valid", manifest, func(t *testing.T, path string) { writeAgentManifestFixture(t, path) }, ""},
		{"no prompt file", manifest, func(*testing.T, string) {}, "not a file"},
		{"linked prompt", manifest, func(t *testing.T, path string) {
			outside := filepath.Join(t.TempDir(), "secret")
			writeAgentManifestFixture(t, outside)
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}, "regular"},
		{"no agents", "labels: { team: web }\n", func(*testing.T, string) {}, "declares no agents"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(tc.manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "agents"), 0o700); err != nil {
				t.Fatal(err)
			}
			tc.prompt(t, filepath.Join(dir, "agents", "triage.md"))
			report, err := validateAgentSource(t.Context(), dir, api.PlanPro)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil || len(report.Agents) != 1 || !reflect.DeepEqual(report.Agents[0], validatedAgent{Name: "triage", Preset: "codex", Prompt: "agents/triage.md", PromptBytes: 6,
				Workflows: []string{"gregale.agent.triage.schedule"}}) {
				t.Fatalf("report %+v, %v", report, err)
			}
		})
	}
}

func writeAgentManifestFixture(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("Triage"), 0o600); err != nil {
		t.Fatal(err)
	}
}
