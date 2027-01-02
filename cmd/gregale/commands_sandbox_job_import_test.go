// adr: 20261223224611
package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobImport(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the import sent %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	dir := t.TempDir()
	workflow, out := filepath.Join(dir, "ci.yml"), filepath.Join(dir, "job.json")
	if err := os.WriteFile(workflow, []byte(`
on:
  pull_request: {branches: [main], paths: ['web/**']}
  schedule: [{cron: '0 3 * * *'}]
jobs:
  test:
    runs-on: ubuntu-latest
    strategy: {matrix: {node: [20, 22]}}
    steps:
      - uses: actions/checkout@v4
      - uses: acme/scan@v1
      - run: npm test -- ${{ matrix.node }} && echo "<ok>"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "job", "definition", "import", "ci", "--file", workflow}, args...))
	}
	if code := run("--repo", "acme/api", "--out", out); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"from the job test. Steps: 1\n",
		"- Step 2 (acme/scan@v1) is left out",
		"gregale sandbox job definition set ci --file " + out,
		"gregale sandbox job trigger set ci --repo acme/api --base main --merge-result --paths 'web/**' --matrix 'MATRIX_NODE=20,22' --schedule '0 3 * * *' --schedule-branch main\n",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("no %q in:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout.String(), "definition run") {
		t.Errorf("suggests a run without the matrix variables:\n%s", stdout)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version int
		api.CreateSandboxJobRequest
	}
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != 1 || file.ValidateDefinition() != nil || !strings.Contains(string(raw), `<ok>`) {
		t.Errorf("job file %v:\n%s", err, raw)
	}

	// A second import keeps the person's file.
	if code := run("--out", out); code == 0 || !strings.Contains(stderr.String()+stdout.String(), "--out") {
		t.Errorf("exit %d: %s%s", code, stdout, stderr)
	}
	for _, args := range [][]string{{"--job", "other"}, {"--repo", "acme"}} {
		if code := run(append(args, "--out", filepath.Join(dir, "no.json"))...); code == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "no.json")); err == nil {
		t.Error("a refused import wrote a file")
	}
}

func TestSandboxJobImportWithSecrets(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the import sent %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	dir := t.TempDir()
	workflow, out := filepath.Join(dir, "deploy.yml"), filepath.Join(dir, "job.json")
	if err := os.WriteFile(workflow, []byte(`
on: {push: {branches: [main]}}
jobs:
  deploy:
    steps:
      - run: ./deploy.sh
        env: {TOKEN: "${{ secrets.DEPLOY_TOKEN }}"}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(secrets, out string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run([]string{"sandbox", "job", "definition", "import", "deploy", "--file", workflow, "--repo", "acme/api", "--secrets", secrets, "--out", out})
	}
	if code := run("shop/ci", out); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	set := strings.Index(stdout.String(), "  gregale sandbox job secret set shop/ci/DEPLOY_TOKEN --from-stdin\n")
	save := strings.Index(stdout.String(), "  gregale sandbox job definition set deploy ")
	if set < 0 || save < set || strings.Count(stdout.String(), "secret set") != 1 ||
		!strings.Contains(stdout.String(), "trigger set deploy --repo acme/api --push main --no-pull-requests --allow-secrets\n") {
		t.Errorf("printed:\n%s", stdout)
	}
	if raw, err := os.ReadFile(out); err != nil || !strings.Contains(string(raw), `"reference": "shop/ci/DEPLOY_TOKEN"`) {
		t.Errorf("job file %v:\n%s", err, raw)
	}
	for _, place := range []string{"shop", "shop/production", "shop/ci/KEY"} {
		if code := run(place, filepath.Join(dir, "no.json")); code == 0 {
			t.Errorf("--secrets %s succeeded", place)
		}
	}
}

func TestSandboxJobImportAll(t *testing.T) {
	var sent []string
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "0b8f5d3e-4c5a-4c57-9a65-0f3f4c6f2f11", Slug: "billing"})
	})
	dir := t.TempDir()
	workflow, out := filepath.Join(dir, "ci.yml"), filepath.Join(dir, "jobs")
	if err := os.WriteFile(workflow, []byte(`
on: {push: {branches: [main]}}
jobs:
  test: {steps: [{run: make test}]}
  deploy: {needs: test, steps: [{run: "./deploy ${{ secrets.TOKEN }}"}]}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		sent = nil
		return main.Run(append([]string{"sandbox", "job", "definition", "import", "ci", "--file", workflow, "--secrets", "acme/ci", "--out", out}, args...))
	}
	for _, args := range [][]string{{"--all"}, {"--all", "--repo", "acme/api"}, {"--all", "--job", "test"}, {"--job", "test", "--app", "billing"}} {
		if code := run(args...); code == 0 || len(sent) != 0 {
			t.Errorf("%v: exit %d, sent %v", args, code, sent)
		}
	}
	if code := run("--all", "--repo", "acme/api", "--app", "billing"); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	if len(sent) != 1 || sent[0] != "GET /v1/apps/billing" {
		t.Errorf("sent %v", sent)
	}
	want := "  gregale sandbox job secret set acme/ci/TOKEN --from-stdin\n" +
		"  gregale sandbox job definition set ci-test --file " + filepath.Join(out, "ci-test.json") + "\n" +
		"  gregale sandbox job definition set ci-deploy --file " + filepath.Join(out, "ci-deploy.json") + "\n" +
		"  gregale workflow stored apply --app billing --file " + filepath.Join(out, "ci.pipeline.json") + " --expected-version 0\n" +
		"  gregale workflow stored publish --app billing --name ci --expected-version VERSION\n" +
		"  gregale sandbox job trigger set ci-test --repo acme/api --workflow ci --push main --no-pull-requests --allow-secrets\n"
	if !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("commands:\n%s\nwant:\n%s", stdout, want)
	}
	raw, err := os.ReadFile(filepath.Join(out, "ci.pipeline.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pipeline api.WorkflowSpec
	if err := json.Unmarshal(raw, &pipeline); err != nil {
		t.Fatal(err)
	}
	if err := api.ValidateSandboxPipeline(pipeline); err != nil || len(pipeline.Steps) != 2 || pipeline.Steps[1].Sandbox.Definition != "ci-deploy" {
		t.Errorf("pipeline %v:\n%s", err, raw)
	}
	if code := run("--all", "--repo", "acme/api", "--app", "billing"); code == 0 || !strings.Contains(stderr.String()+stdout.String(), "exists already") {
		t.Errorf("a second import: exit %d: %s%s", code, stdout, stderr)
	}
}

// Without an event that starts them, the commands end with a start by hand.
func TestSandboxJobImportAllByHand(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "0b8f5d3e-4c5a-4c57-9a65-0f3f4c6f2f11", Slug: "billing"})
	})
	dir := t.TempDir()
	workflow := filepath.Join(dir, "ci.yml")
	if err := os.WriteFile(workflow, []byte(`
on: workflow_dispatch
jobs:
  test: {steps: [{run: make test}]}
  pack: {needs: test, steps: [{run: make pack}]}
  docs: {steps: [{run: make docs}]}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := main.Run([]string{"sandbox", "job", "definition", "import", "ci", "--file", workflow, "--all", "--repo", "acme/api", "--app", "billing", "--out", filepath.Join(dir, "jobs")}); code != 0 {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	want := "  gregale sandbox job definition run ci-docs --repo acme/api\n  gregale workflow run ci --app billing\n"
	if !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("commands:\n%s\nwant:\n%s", stdout, want)
	}
}
