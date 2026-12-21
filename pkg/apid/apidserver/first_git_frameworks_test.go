package apidserver

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// firstPreviewArchiveFrom commits files to a fresh repository and returns its
// head and a GitHub-shaped archive of it.
func firstPreviewArchiveFrom(t *testing.T, files map[string]string) (string, []byte) {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	firstPreviewGit(t, root, "init", "--quiet", "--initial-branch=main", "--object-format=sha1")
	firstPreviewGit(t, root, "add", ".")
	firstPreviewGit(t, root, "commit", "--quiet", "--no-gpg-sign", "-m", "Workload fixture")
	head := strings.TrimSpace(string(firstPreviewGit(t, root, "rev-parse", "HEAD")))
	return head, firstPreviewGit(t, root, "archive", "--format=tar.gz", "--prefix=fixture/", head)
}

const (
	firstGitExpressPackage = `{"name":"web","scripts":{"start":"node server.js"},"dependencies":{"express":"^4"}}`
	firstGitExpressServer  = "const express = require('express')\nconst app = express()\napp.get('/ready', (_, res) => res.send('ok'))\napp.listen(process.env.PORT)\n"
	firstGitGoMain         = "package main\n\nimport (\n\t\"net/http\"\n\t\"os\"\n)\n\nfunc main() { _ = http.ListenAndServe(\":\"+os.Getenv(\"PORT\"), nil) }\n"
	firstGitDjangoWSGI     = "from django.core.wsgi import get_wsgi_application\n\napplication = get_wsgi_application()\n"
)

// ADR-20261218222848: behind first_git_frameworks, the plan accepts every
// inferred HTTP framework, refuses guessed entrypoints with the fix, and
// lists monorepo candidates. Off, it stays FastAPI-only.
func TestFirstGitPlanFrameworks(t *testing.T) {
	repo := "https://github.com/" + firstPreviewTestRepo
	plan := func(t *testing.T, files map[string]string, flag bool, sourceRoot string, pin ...string) (api.FirstGitPreview, *api.Problem) {
		t.Helper()
		start := strings.Join(pin, "")
		head, archive := firstPreviewArchiveFrom(t, files)
		g := &firstPreviewGitHubFixture{archive: archive}
		g.head.Store(&head)
		s, _, _, token := firstPreviewTestAPI(t, g, api.PlanPro)
		if flag {
			s.EnablePlatformFlagForAll(platformflags.FirstGitFrameworks)
		}
		backend := httptest.NewServer(s.handler())
		t.Cleanup(backend.Close)
		out, err := api.NewClient(backend.URL, token).PlanFirstGitPreview(t.Context(), api.FirstGitPreviewPlanRequest{RepositoryURL: repo, SourceRoot: sourceRoot, StartCommand: start})
		var response *api.APIError
		if errors.As(err, &response) {
			return out, &response.Problem
		}
		if err != nil {
			t.Fatal(err)
		}
		return out, nil
	}
	express := map[string]string{"web/package.json": firstGitExpressPackage, "web/server.js": firstGitExpressServer, "README.md": "fixture\n"}

	t.Run("express", func(t *testing.T) {
		out, problem := plan(t, express, true, "")
		if problem != nil || out.Framework != "express" || out.SourceRoot != "web" || out.StartCommand != "npm run start" || out.CheckPath != "/ready" {
			t.Fatalf("express plan = %+v %+v", out, problem)
		}
	})
	t.Run("flag_off_stays_fastapi_only", func(t *testing.T) {
		_, problem := plan(t, express, false, "")
		if problem == nil || problem.Code != api.CodeValidation || !strings.Contains(problem.Detail, "FastAPI") {
			t.Fatalf("flag off planned Express: %+v", problem)
		}
		_, problem = plan(t, express, false, "web")
		if problem == nil || !strings.Contains(problem.Detail, "FastAPI") {
			t.Fatalf("flag off planned an explicit Express root: %+v", problem)
		}
	})
	t.Run("go", func(t *testing.T) {
		out, problem := plan(t, map[string]string{"go.mod": "module example.com/svc\n\ngo 1.22\n", "main.go": firstGitGoMain}, true, "")
		if problem != nil || out.Framework != "go-net-http" || out.SourceRoot != "." {
			t.Fatalf("go plan = %+v %+v", out, problem)
		}
	})
	t.Run("django", func(t *testing.T) {
		out, problem := plan(t, map[string]string{"requirements.txt": "django\ngunicorn\n", "site/wsgi.py": firstGitDjangoWSGI, "manage.py": "import django\n"}, true, "")
		if problem != nil || out.Framework != "django" || !strings.Contains(out.StartCommand, "gunicorn") {
			t.Fatalf("django plan = %+v %+v", out, problem)
		}
	})
	guessed := map[string]string{"requirements.txt": "flask\ngunicorn\n", "README.md": "no app object\n"}
	t.Run("guessed_entrypoint_suggests_a_command", func(t *testing.T) {
		_, problem := plan(t, guessed, true, "")
		if problem == nil || !problem.StartCommandRequired || problem.SuggestedStartCommand == "" || !strings.Contains(problem.Detail, "start_command") ||
			!strings.Contains(problem.Detail, "hosting.start") {
			t.Fatalf("guessed Flask entrypoint: %+v", problem)
		}
	})
	t.Run("pinned_start_command_is_reviewed", func(t *testing.T) {
		out, problem := plan(t, guessed, true, "", "  gunicorn web:app  ")
		if problem != nil || out.StartCommand != "gunicorn web:app" || !out.StartCommandPinned || out.SourceRoot != "." {
			t.Fatalf("pinned plan = %+v %+v", out, problem)
		}
	})
	t.Run("pin_never_overrides_a_declared_command", func(t *testing.T) {
		_, problem := plan(t, express, true, "", "node other.js")
		if problem == nil || !strings.Contains(problem.Detail, "omit start_command") {
			t.Fatalf("pin replaced the repository's command: %+v", problem)
		}
	})
	t.Run("pin_is_one_line", func(t *testing.T) {
		_, problem := plan(t, guessed, true, "", "gunicorn web:app\nrm -rf /")
		if problem == nil || !strings.Contains(problem.Detail, "start_command") {
			t.Fatalf("multi-line pin accepted: %+v", problem)
		}
	})
	t.Run("monorepo_lists_candidates", func(t *testing.T) {
		files := map[string]string{
			"web/package.json": firstGitExpressPackage, "web/server.js": firstGitExpressServer,
			"api/requirements.txt": "fastapi\nuvicorn\n", "api/main.py": firstPreviewFixture,
		}
		_, problem := plan(t, files, true, "")
		if problem == nil || len(problem.WorkloadCandidates) != 2 ||
			problem.WorkloadCandidates[0].SourceRoot != "api" || problem.WorkloadCandidates[0].Framework != "fastapi" ||
			problem.WorkloadCandidates[1].SourceRoot != "web" || problem.WorkloadCandidates[1].Framework != "express" ||
			problem.WorkloadCandidates[1].StartCommand != "npm run start" {
			t.Fatalf("monorepo candidates = %+v", problem)
		}
		out, problem := plan(t, files, true, "web")
		if problem != nil || out.Framework != "express" || out.SourceRoot != "web" {
			t.Fatalf("re-plan with a candidate root = %+v %+v", out, problem)
		}
	})
}

// ADR-20261218222848 amendment 1: the pinned command becomes the parent app's
// start command at apply, the preview inherits it, and a later plan for the
// same app reuses it without asking again.
func TestFirstGitPinnedStartCommandReachesTheApps(t *testing.T) {
	head, archive := firstPreviewArchiveFrom(t, map[string]string{"requirements.txt": "flask\ngunicorn\n", "README.md": "no app object\n"})
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	s, store, acct, token := firstPreviewTestAPI(t, g, api.PlanPro)
	s.EnablePlatformFlagForAll(platformflags.FirstGitFrameworks)
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrong atomic.Bool
	s.WithGatewaydControlURL(firstPreviewTestGateway(t, &target, &probes, &wrong).URL)
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	client := api.NewClient(backend.URL, token)
	request := api.FirstGitPreviewPlanRequest{RepositoryURL: "https://github.com/" + firstPreviewTestRepo, CheckPath: "/ready", StartCommand: "gunicorn web:app"}
	review, err := client.PlanFirstGitPreview(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ApplyFirstGitPreview(t.Context(), review.OperationID); err != nil {
		t.Fatal(err)
	}
	apps, err := store.ListApps(t.Context(), acct.ID)
	if err != nil || len(apps) != 2 {
		t.Fatalf("apps = %d, %v", len(apps), err)
	}
	for _, app := range apps {
		if app.StartCommand != "gunicorn web:app" {
			t.Fatalf("%s start command = %q", app.Slug, app.StartCommand)
		}
	}
	request.StartCommand = ""
	again, err := client.PlanFirstGitPreview(t.Context(), request)
	if err != nil || again.StartCommand != "gunicorn web:app" || !again.StartCommandPinned {
		t.Fatalf("re-plan without a pin = %+v, %v", again, err)
	}
	request.StartCommand = "gunicorn other:app"
	_, err = client.PlanFirstGitPreview(t.Context(), request)
	var response *api.APIError
	if !errors.As(err, &response) || !strings.Contains(response.Problem.Detail, "different start command") {
		t.Fatalf("a different pin changed an existing app: %v", err)
	}
}
