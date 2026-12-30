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

// adr: 20261225110748 — a check that could pass without the run having done
// its work is warned about, not refused.
func TestValidateReportsOutcomeChecks(t *testing.T) {
	const manifest = `agents:
  - name: triage
    harness: { preset: codex }
    prompt: triage.md
    outcome_checks:
      - name: written
        sql: { database: main, query: "SELECT 1 FROM invoices WHERE run_id = $1", params: ["{{run.id}}"], expect: { rows: 1 } }
      - name: any-row
        sql: { database: main, query: "SELECT 1 FROM invoices", expect: { rows: 1 } }
`
	dir := t.TempDir()
	writeAgentManifestFixture(t, filepath.Join(dir, "triage.md"))
	path := filepath.Join(dir, "gregale.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := validateAgentSource(t.Context(), dir, api.PlanPro)
	if err != nil || len(report.Agents) != 1 || report.Agents[0].OutcomeChecks != 2 || len(report.Agents[0].Warnings) != 1 ||
		!strings.HasPrefix(report.Agents[0].Warnings[0], "outcome_checks.any-row: ") {
		t.Fatalf("report %+v, %v", report, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(manifest, "run_id = $1", "run_id = $2", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := validateAgentSource(t.Context(), dir, api.PlanPro); err == nil || !strings.Contains(err.Error(), "written") {
		t.Fatalf("a value the check does not declare passed: %v", err)
	}
}

func writeAgentManifestFixture(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("Triage"), 0o600); err != nil {
		t.Fatal(err)
	}
}
