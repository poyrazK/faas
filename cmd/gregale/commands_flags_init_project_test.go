// adr: 20261114150000 — amendment 1: the first flag of an app without a project.
package main_test

import (
	"bytes"
	"cmp"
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
	flags      *fakeFlagsAPI
	project    string // The project the test expects; exports when empty.
	appType    string
	previewOf  string
	inProject  bool // exports is already in that project.
	hasProject bool // That project exists.
	refuseMove int  // The status of a refused move.
	noFlags    bool // The account cannot use flags.
	failCaps   bool
	failFlags  bool
	calls      []string
}

func (f *flagInitAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	slug := f.project
	if slug == "" {
		slug = "exports"
	}
	if strings.Contains(r.URL.Path, "/environments/") {
		if !f.inProject || !strings.HasPrefix(r.URL.Path, "/v1/projects/"+slug+"/") {
			http.NotFound(w, r)
			return
		}
		if f.failFlags {
			flagInitRefusal(w, http.StatusForbidden, "forbidden", "flags are off.")
			return
		}
		r.URL.Path = "/v1/projects/exports/environments/production/flags"
		f.flags.ServeHTTP(w, r)
		return
	}
	project := map[string]any{"id": "p1", "slug": slug}
	app := map[string]any{"id": "a1", "slug": "exports", "type": cmp.Or(f.appType, "app"), "preview_of_slug": f.previewOf}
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
	case call == "GET /v1/capabilities" && !f.failCaps:
		main.WriteJSONTest(w, map[string]any{"capabilities": []any{map[string]any{"key": "feature-flags", "enabled": !f.noFlags}}})
	case call == "GET /v1/projects/"+slug && f.hasProject:
		main.WriteJSONTest(w, project)
	case call == "POST /v1/projects/create":
		f.hasProject = true
		main.WriteJSONTest(w, project)
	case call == "POST /v1/projects/"+slug+"/apps" && f.refuseMove != 0:
		flagInitRefusal(w, f.refuseMove, "move_refused", "the app stays where it is")
	case call == "POST /v1/projects/"+slug+"/apps" && f.hasProject:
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

func flagInitRefusal(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Problem{Title: "Refused", Status: status, Code: code, Detail: detail})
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
		{name: "refused move says what was created", api: flagInitAPI{refuseMove: http.StatusConflict}, link: appLink, args: []string{"--yes"}, fails: true,
			calls: []string{create, move}, stderr: "Project exports was created and is empty. Run this command again", wantLink: appLink},
		{name: "a move no retry fixes", api: flagInitAPI{refuseMove: http.StatusUnprocessableEntity}, link: appLink, args: []string{"--yes"}, fails: true,
			calls: []string{create, move}, stderr: "Project exports was created and is empty. Delete it", wantLink: appLink},
		{name: "gregale.yaml names the project", api: flagInitAPI{project: "shop"}, manifest: "project:\n  name: shop\n  app: exports\n", args: []string{"--yes"},
			calls: []string{create, "POST /v1/projects/shop/apps"}, out: []string{"Moved app exports into project shop"}, wantLink: `"project": "shop"`},
		{name: "gregale.yaml names the linked app's project", api: flagInitAPI{project: "shop", hasProject: true}, link: appLink, manifest: "project:\n  name: shop\n", args: []string{"--yes"},
			calls: []string{"POST /v1/projects/shop/apps"}, wantLink: `"project": "shop"`},
		{name: "gregale.yaml of another app", manifest: "project:\n  name: shop\n  app: web\n", args: []string{"--app", "exports", "--yes"}, calls: []string{create, move}},
		{name: "unreadable gregale.yaml", link: appLink, manifest: "project: [", args: []string{"--yes"}, fails: true, stderr: "find the project this directory belongs to", wantLink: appLink},
		{name: "flags unavailable", api: flagInitAPI{noFlags: true}, link: appLink, args: []string{"--yes"}, fails: true, stderr: "the app was not moved", wantLink: appLink},
		{name: "availability unknown", api: flagInitAPI{failCaps: true}, link: appLink, args: []string{"--yes"}, fails: true, wantLink: appLink},
		{name: "function", api: flagInitAPI{appType: "function"}, link: appLink, args: []string{"--yes"}, fails: true, stderr: "only apps move", wantLink: appLink},
		{name: "preview", api: flagInitAPI{previewOf: "web"}, link: appLink, args: []string{"--yes"}, fails: true, stderr: "only apps move", wantLink: appLink},
		{name: "flag refused after the move", api: flagInitAPI{failFlags: true}, link: appLink, args: []string{"--yes"}, fails: true, calls: []string{create, move},
			out: []string{"Created project exports", "Moved app exports into project exports"}, wantLink: `"project": "exports"`},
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
			tc.api.flags = &fakeFlagsAPI{}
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

// One service's link must not claim the services beside it.
func TestFlagInitLinksBesideTheServiceManifest(t *testing.T) {
	main.ResetJSONOut(t)
	root := t.TempDir()
	for path, body := range map[string]string{
		".git/HEAD":                 "ref: refs/heads/main\n",
		"services/api/gregale.yaml": "project:\n  app: exports\n",
		"services/web/gregale.yaml": "project:\n  app: web\n",
	} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(root, "services", "api"))
	server := httptest.NewServer(&flagInitAPI{flags: &fakeFlagsAPI{}})
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	if code := main.CmdFlags([]string{"init", "--yes"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(root, "services", "api", ".gregale", "project.json")); err != nil {
		t.Errorf("service is not linked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".gregale")); !os.IsNotExist(err) {
		t.Errorf("repository root was linked: %v", err)
	}
}

// --json prints one document, so its error carries the finished move.
func TestFlagInitJSONErrorNamesTheMove(t *testing.T) {
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	server := httptest.NewServer(&flagInitAPI{flags: &fakeFlagsAPI{}, failFlags: true})
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	prevErr, prevJSON := os.Stderr, *main.JsonOutput
	os.Stderr, *main.JsonOutput = file, true
	code := main.CmdFlags([]string{"init", "--app", "exports", "--yes"})
	os.Stderr, *main.JsonOutput = prevErr, prevJSON
	raw, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	var problem api.Problem
	if err := json.Unmarshal(raw, &problem); err != nil || code == 0 {
		t.Fatalf("exit %d, stderr %s: %v", code, raw, err)
	}
	if want := "flags are off; app exports was moved into project exports"; !strings.Contains(problem.Detail, want) {
		t.Errorf("detail = %q, want %q", problem.Detail, want)
	}
}
