package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261218222848 §3 — a monorepo plan lists its app directories and the
// CLI picks one (interactive) or prints the exact re-plan command.
func TestFirstGitPlanWorkloadCandidates(t *testing.T) {
	const repo = "https://github.com/acme/mono"
	for _, test := range []struct {
		name, stdin string
		args        []string
		want        int
		roots       string
		stdout      []string
		stderr      []string
	}{
		{name: "interactive pick", stdin: "2\n\n", args: []string{"start", repo}, want: 0, roots: `"" "web"`,
			stdout: []string{"Select one to preview", "api · FastAPI · uvicorn main:app", "web · Express · npm run start", "Express · root \"web\""}},
		{name: "non-interactive list", args: []string{"--non-interactive", "start", "--check-path", "/ready", repo}, want: 1, roots: `""`,
			stderr: []string{"Choose one with --source-root", "gregale start --check-path '/ready' --source-root 'web' '" + repo + "'", "api · FastAPI"}},
		{name: "preview first list", args: []string{"preview", "first", "run", repo}, want: 1, roots: `""`,
			stderr: []string{"gregale preview first run --source-root 'api' '" + repo + "'"}},
		{name: "printed preview command parses", args: []string{"preview", "first", "run", "--source-root", "api", repo}, want: 0, roots: `"api"`,
			stdout: []string{`root "api"`}},
		{name: "json keeps the problem", args: []string{"--json", "start", repo}, want: 1, roots: `""`,
			stderr: []string{`"workload_candidates"`, `"source_root":"web"`}},
		{name: "explicit root is not re-asked", args: []string{"--non-interactive", "start", "--source-root", "api", repo}, want: 1, roots: `"api"`,
			stderr: []string{"several"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := main.StartTestEnvironment(t)
			t.Setenv("FAAS_TOKEN", "test-token")
			main.PipeStdin(t, test.stdin)
			var roots []string
			main.StartTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/first-git-previews/plan" {
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				var plan api.FirstGitPreviewPlanRequest
				if json.NewDecoder(r.Body).Decode(&plan) != nil || plan.RepositoryURL != repo {
					t.Error("unexpected plan request")
				}
				roots = append(roots, `"`+plan.SourceRoot+`"`)
				if plan.SourceRoot == "" || test.name == "explicit root is not re-asked" {
					main.WriteJSONTestStatus(w, http.StatusUnprocessableEntity, api.Problem{
						Type: "about:blank", Title: "Validation failed", Status: http.StatusUnprocessableEntity, Code: "validation_failed",
						Detail: "the repository has several HTTP server workloads; re-plan with source_root set to one of workload_candidates",
						WorkloadCandidates: []api.FirstGitWorkloadCandidate{
							{SourceRoot: "api", Framework: "fastapi", StartCommand: "uvicorn main:app"},
							{SourceRoot: "web", Framework: "express", StartCommand: "npm run start"},
						},
					})
					return
				}
				main.WriteJSONTest(w, api.FirstGitPreview{
					OperationID: "review", RepositoryURL: repo, CommitSHA: strings.Repeat("a", 40), SourceRoot: plan.SourceRoot,
					Framework: "express", StartCommand: "npm run start", CheckPath: "/ready", PreviewApp: "private-web",
					Visibility: api.AppVisibilityInternal, Status: "review_required",
				})
			})
			code := main.Run(test.args)
			if code != test.want || strings.Join(roots, " ") != test.roots {
				t.Fatalf("code=%d roots=%v stdout=%s stderr=%s", code, roots, stdout, stderr())
			}
			for _, want := range test.stdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
			for _, want := range test.stderr {
				if !strings.Contains(stderr(), want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr())
				}
			}
		})
	}
}

// adr: 20261218222848 amendment 1 — with no trusted start command the CLI
// asks to confirm the guess (interactive) or prints the exact
// --start-command re-plan, and the plan pins the confirmed command.
func TestFirstGitPlanConfirmsStartCommand(t *testing.T) {
	const repo = "https://github.com/acme/flask"
	for _, test := range []struct {
		name, stdin string
		args        []string
		want        int
		starts      string
		stdout      []string
		stderr      []string
	}{
		{name: "accept the guess", stdin: "\n\n", args: []string{"start", repo}, want: 0, starts: `"" "gunicorn app:app"`,
			stdout: []string{"no start command it can trust", "Start command [gunicorn app:app]", `Start "gunicorn app:app" (confirmed by you`}},
		{name: "type another", stdin: "uvicorn web:api\n\n", args: []string{"start", repo}, want: 0, starts: `"" "uvicorn web:api"`},
		{name: "non-interactive prints the command", args: []string{"--non-interactive", "start", "--check-path", "/ready", repo}, want: 1, starts: `""`,
			stderr: []string{"Confirm one with --start-command", "gregale start --check-path '/ready' --start-command 'gunicorn app:app' '" + repo + "'"}},
		{name: "preview first prints the command", args: []string{"preview", "first", "run", repo}, want: 1, starts: `""`,
			stderr: []string{"gregale preview first run --start-command 'gunicorn app:app' '" + repo + "'"}},
		{name: "printed command plans", args: []string{"preview", "first", "run", "--start-command", "gunicorn app:app", repo}, want: 0, starts: `"gunicorn app:app"`,
			stdout: []string{`start "gunicorn app:app" (confirmed by you`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := main.StartTestEnvironment(t)
			t.Setenv("FAAS_TOKEN", "test-token")
			main.PipeStdin(t, test.stdin)
			var starts []string
			main.StartTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				var plan api.FirstGitPreviewPlanRequest
				if r.URL.Path != "/v1/first-git-previews/plan" || json.NewDecoder(r.Body).Decode(&plan) != nil {
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				starts = append(starts, `"`+plan.StartCommand+`"`)
				if plan.StartCommand == "" {
					main.WriteJSONTestStatus(w, http.StatusUnprocessableEntity, api.Problem{
						Type: "about:blank", Title: "Validation failed", Status: http.StatusUnprocessableEntity, Code: "validation_failed",
						Detail: "the source root has no start command Gregale can trust", StartCommandRequired: true, SuggestedStartCommand: "gunicorn app:app",
					})
					return
				}
				main.WriteJSONTest(w, api.FirstGitPreview{
					OperationID: "review", RepositoryURL: repo, CommitSHA: strings.Repeat("a", 40), SourceRoot: ".", Framework: "flask",
					StartCommand: plan.StartCommand, StartCommandPinned: true, CheckPath: "/ready", PreviewApp: "private-flask",
					Visibility: api.AppVisibilityInternal, Status: "review_required",
				})
			})
			code := main.Run(test.args)
			if code != test.want || strings.Join(starts, " ") != test.starts {
				t.Fatalf("code=%d starts=%v stdout=%s stderr=%s", code, starts, stdout, stderr())
			}
			for _, want := range test.stdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
			for _, want := range test.stderr {
				if !strings.Contains(stderr(), want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr())
				}
			}
		})
	}
}
