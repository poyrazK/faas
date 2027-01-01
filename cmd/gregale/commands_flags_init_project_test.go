// adr: 20261114150000 — amendment 1: the first flag of an app without a project.
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// flagInitAPI is an account with the app exports, and its flags.
type flagInitAPI struct {
	flags      fakeFlagsAPI
	inProject  bool // exports is already in project exports.
	hasProject bool // project exports exists.
	refuseMove bool
	calls      []string
}

func (f *flagInitAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, "/environments/") {
		if !f.inProject {
			http.NotFound(w, r)
			return
		}
		f.flags.ServeHTTP(w, r)
		return
	}
	project := map[string]any{"id": "p1", "slug": "exports"}
	app := map[string]any{"id": "a1", "slug": "exports", "type": "app"}
	call := r.Method + " " + r.URL.Path
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, call)
	}
	switch {
	case call == "GET /v1/apps/exports":
		if f.inProject {
			app["project_id"] = "p1"
		}
		main.WriteJSONTest(w, app)
	case call == "GET /v1/projects":
		main.WriteJSONTest(w, []any{map[string]any{"id": "p0", "slug": "other"}, project})
	case call == "GET /v1/projects/exports" && f.hasProject:
		main.WriteJSONTest(w, project)
	case call == "POST /v1/projects/create":
		f.hasProject = true
		main.WriteJSONTest(w, project)
	case call == "POST /v1/projects/exports/apps" && f.refuseMove:
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"title":"App has deployments outside production","status":409,"code":"project_app_has_scoped_deployments","detail":"app exports has deployments in staging"}`))
	case call == "POST /v1/projects/exports/apps" && f.hasProject:
		var body api.AddProjectAppRequest
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.App != "exports" || body.StopScopes {
			http.Error(w, "body", http.StatusBadRequest)
			return
		}
		f.inProject = true
		main.WriteJSONTest(w, app)
	default:
		http.NotFound(w, r)
	}
}

func TestFlagInitWithoutProject(t *testing.T) {
	const create, move = "POST /v1/projects/create", "POST /v1/projects/exports/apps"
	const appLink = `{"version":2,"app":"exports"}`
	for _, tc := range []struct {
		name     string
		api      flagInitAPI
		link     string
		manifest string
		args     []string
		fails    bool
		calls    []string
		out      []string
		stderr   string
		wantLink string // The link afterwards; "" when there must be none.
	}{
		{name: "creates the project and moves the app", link: appLink, args: []string{"--yes"}, calls: []string{create, move},
			out:      []string{"Created project exports", "Moved app exports into project exports", "Created new-feature", "gregale flag rollout set new-feature 10\n"},
			wantLink: `"project": "exports"`},
		{name: "existing project of that name", api: flagInitAPI{hasProject: true}, link: appLink, args: []string{"--yes"}, calls: []string{move},
			out: []string{"Moved app exports", "Created new-feature"}, wantLink: `"project": "exports"`},
		{name: "app already in a project", api: flagInitAPI{hasProject: true, inProject: true}, link: appLink,
			out: []string{"Created new-feature (off for everyone: default false, version 1) in exports/production"}, wantLink: `"project": "exports"`},
		{name: "app named in gregale.yaml", manifest: "project:\n  app: exports\n", args: []string{"--yes"}, calls: []string{create, move},
			out: []string{"Created new-feature"}, wantLink: `"project": "exports"`},
		{name: "another app by name leaves the directory unlinked", args: []string{"--app", "exports", "--yes"}, calls: []string{create, move},
			out: []string{"gregale flag rollout set new-feature 10 --project exports"}},
		{name: "another app by name keeps the link", link: `{"version":2,"app":"web"}`, args: []string{"--app", "exports", "--yes"}, calls: []string{create, move},
			out: []string{"gregale flag rollout set new-feature 10 --project exports"}, wantLink: `"app":"web"`},
		{name: "asks before moving", link: appLink, fails: true, stderr: "moving the app into a project", wantLink: appLink},
		{name: "refused move says what was created", api: flagInitAPI{refuseMove: true}, link: appLink, args: []string{"--yes"}, fails: true,
			calls: []string{create, move}, stderr: "Project exports was created and is empty", wantLink: appLink},
		{name: "new project has no staging", link: appLink, args: []string{"--yes", "--environment", "staging"}, fails: true, stderr: "only the production environment", wantLink: appLink},
		{name: "unknown app", args: []string{"--app", "gone", "--yes"}, fails: true, stderr: "404"},
		{name: "no app", fails: true},
		{name: "project and app", args: []string{"--app", "exports", "--project", "exports"}, fails: true},
		{name: "invalid key changes nothing", link: appLink, args: []string{"--yes", "Bad Key"}, fails: true, wantLink: appLink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			dir := t.TempDir()
			t.Chdir(dir)
			linkPath := filepath.Join(dir, ".gregale", "project.json")
			write := func(path, body string) {
				if body == "" {
					return
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(linkPath, tc.link)
			write(filepath.Join(dir, "gregale.yaml"), tc.manifest)
			server := httptest.NewServer(&tc.api)
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_x")
			var stdout, stderr bytes.Buffer
			prevOut, prevErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &stdout, &stderr
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = prevOut, prevErr })

			code := main.CmdFlags(append([]string{"init"}, tc.args...))
			if (code != 0) != tc.fails {
				t.Fatalf("exit %d, want failure %v\nstdout %s\nstderr %s", code, tc.fails, &stdout, &stderr)
			}
			if !slices.Equal(tc.api.calls, tc.calls) {
				t.Errorf("writes = %v, want %v", tc.api.calls, tc.calls)
			}
			if created := tc.api.flags.puts == 1; created == tc.fails {
				t.Errorf("flag created = %v", created)
			}
			for _, want := range tc.out {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, &stdout)
				}
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("stderr lacks %q:\n%s", tc.stderr, &stderr)
			}
			link, err := os.ReadFile(linkPath)
			if tc.wantLink == "" && err == nil || !strings.Contains(string(link), tc.wantLink) {
				t.Errorf("link = %s, want %q", link, tc.wantLink)
			}
		})
	}
}
