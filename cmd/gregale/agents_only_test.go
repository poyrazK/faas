package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentsOnlyYAML = `agents_only: true
agents:
  - name: triage
    harness: { preset: codex }
    prompt: agents/triage.md
`

// adr: 20261223120000 §9 — a repository of agents has no build marker, so
// only its manifest says that it can be deployed. A sample handler in it does
// not make it a function.
func TestAgentsOnlySourceIsDeployable(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "gregale.yaml", agentsOnlyYAML)
	writeFile(t, dir, "agents/triage.md", "Triage the pull request.\n")
	writeFile(t, dir, "handler.js", "// sample")
	if sh, runtime, handler, err := resolveDeployShape(dir, false, false, true); err != nil || sh != shapeApp || runtime != "" || handler != "" {
		t.Fatalf("directory = (%v, %q, %q, %v), want an app with no runtime", sh, runtime, handler, err)
	}
	archive := writeGitArchiveFixture(t, map[string]string{
		"bots/gregale.yaml":     agentsOnlyYAML,
		"bots/agents/triage.md": "Triage the pull request.\n",
	})
	if sh, _, _, err := detectGitArchiveShape(archive, "bots"); err != nil || sh != shapeApp {
		t.Fatalf("git archive = %v, %v; want an app", sh, err)
	}
}

func TestAgentsOnlyAppShowsNoURL(t *testing.T) {
	app := api.AppResponse{ID: "1", Slug: "bots", Type: appTypeAgents}
	if got := canonicalAppURL(app); got != "" {
		t.Errorf("canonical URL = %q, want none", got)
	}
	if got := appGetURL(app); got != "none (this app only releases agents)" {
		t.Errorf("app get url = %q", got)
	}
}

// Telling the developer to set an agent's secret in the app's env would put it
// where the agent never reads it.
func TestAgentsOnlySourceNeedsNoAppEnv(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"gregale.yaml": agentsOnlyYAML, "agent.ts": "const key = process.env.PRICE_KEY;\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := doctorCheckEnvRequiredForApp(dir, nil); got.Status != "skipped" {
		t.Errorf("env check = %+v, want skipped", got)
	}
}
