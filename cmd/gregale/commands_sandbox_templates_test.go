package main_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeTemplateAPI answers the template routes and the build app's deploy,
// keeping what the CLI sent.
type fakeTemplateAPI struct {
	mu       sync.Mutex
	put      api.SandboxTemplateRequest
	putPath  string
	fields   map[string]string
	archive  map[string]string
	polls    int
	finalErr string
	// tags are the template's; tagCalls is every change to them, in order.
	tags     map[string]string
	tagCalls []string
	// liveBuild is a build that finished before this publish.
	liveBuild string
}

const fakeTemplateOldBuild = "00000000-0000-4000-8000-000000000001"

// serveTag answers the version routes; false for any other request.
func (f *fakeTemplateAPI) serveTag(w http.ResponseWriter, r *http.Request) bool {
	const base = "/v1/sandbox-templates/web-dev"
	if r.Method == http.MethodGet && r.URL.Path == base+"/builds" {
		_ = json.NewEncoder(w).Encode(api.SandboxTemplateVersionList{Items: []api.SandboxTemplateVersion{
			{ID: "dep-1", Status: "live", Available: true, Tags: []string{}},
			{ID: fakeTemplateOldBuild, Status: "superseded", Available: true, Tags: []string{"production"}},
			{ID: "dep-0", Status: "superseded", Tags: []string{}},
		}})
		return true
	}
	tag, ok := strings.CutPrefix(r.URL.Path, base+"/tags/")
	if !ok {
		return false
	}
	if r.Method == http.MethodDelete {
		f.tagCalls = append(f.tagCalls, "delete "+tag)
		delete(f.tags, tag)
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	var req api.SandboxTemplateTagRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.tagCalls = append(f.tagCalls, "set "+tag+" "+req.BuildID)
	if f.tags == nil {
		f.tags = map[string]string{}
	}
	f.tags[tag] = req.BuildID
	_ = json.NewEncoder(w).Encode(api.SandboxTemplateTag{Tag: tag, BuildID: req.BuildID})
	return true
}

func (f *fakeTemplateAPI) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tpl := api.SandboxTemplate{Name: "web-dev", App: "sbt-0123456789ab", ReadyTimeoutS: 60}
		for tag, build := range f.tags {
			tpl.Tags = append(tpl.Tags, api.SandboxTemplateTag{Tag: tag, BuildID: build})
		}
		if f.serveTag(w, r) {
			return
		}
		switch {
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/sandbox-templates/"):
			f.putPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&f.put)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(tpl)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/sbt-0123456789ab/deployments":
			f.readUpload(t, r)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep-1", Status: "pending"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-templates/web-dev" && f.fields == nil && f.liveBuild != "":
			tpl.Build, tpl.Ready = &api.SandboxTemplateBuild{ID: f.liveBuild, Status: "live"}, true
			_ = json.NewEncoder(w).Encode(tpl)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-templates/web-dev":
			f.polls++
			tpl.Build = &api.SandboxTemplateBuild{ID: "dep-1", Status: "building"}
			if f.polls >= 2 {
				if f.finalErr != "" {
					tpl.Build.Status, tpl.Build.Error = "failed", f.finalErr
				} else {
					tpl.Build.Status, tpl.Ready = "live", true
				}
			}
			_ = json.NewEncoder(w).Encode(tpl)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeTemplateAPI) readUpload(t *testing.T, r *http.Request) {
	t.Helper()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		t.Errorf("multipart: %v", err)
		return
	}
	f.fields = map[string]string{}
	for k, v := range r.MultipartForm.Value {
		f.fields[k] = v[0]
	}
	src, _, err := r.FormFile("source")
	if err != nil {
		t.Errorf("source: %v", err)
		return
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		t.Errorf("gzip: %v", err)
		return
	}
	f.archive = map[string]string{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Errorf("tar: %v", err)
			return
		}
		data, _ := io.ReadAll(tr)
		f.archive[hdr.Name] = string(data)
	}
}

func templateDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runTemplateCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string) {
	t.Helper()
	main.ResetJSONOut(t)
	old := *main.SandboxTemplatePoll
	*main.SandboxTemplatePoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxTemplatePoll = old })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	return code, out.String()
}

// `gregale sandbox template build` reads e2b.toml, saves the template's
// commands, deploys the directory to its build app with e2b.Dockerfile as
// the Dockerfile, and waits for the build.
func TestSandboxTemplateBuildFromAnE2BDirectory(t *testing.T) {
	dir := templateDir(t, map[string]string{
		"e2b.toml":       "team_id = \"ignored\"\ntemplate_name = \"web-dev\"\ndockerfile = \"e2b.Dockerfile\"\nstart_cmd = \"npm run dev\"\nready_cmd = \"curl -fs localhost:3000\"\ncpu_count = 2\n",
		"e2b.Dockerfile": "FROM node:22\nCOPY app.js /app/\n",
		"Dockerfile":     "FROM scratch\n",
		"app.js":         "console.log(1)\n",
	})
	f := &fakeTemplateAPI{}
	srv := f.serve(t)
	code, out := runTemplateCLI(t, srv, "sandbox", "template", "build", dir, "--ready-timeout", "90")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if f.putPath != "/v1/sandbox-templates/web-dev" || f.put != (api.SandboxTemplateRequest{StartCmd: "npm run dev", ReadyCmd: "curl -fs localhost:3000", ReadyTimeoutS: 90}) {
		t.Fatalf("PUT %s %+v", f.putPath, f.put)
	}
	if f.fields["dockerfile"] != "true" || f.fields["slug"] != "sbt-0123456789ab" {
		t.Fatalf("deploy fields %v", f.fields)
	}
	if f.archive["Dockerfile"] != "FROM node:22\nCOPY app.js /app/\n" || f.archive["app.js"] == "" {
		t.Fatalf("archive %v", f.archive)
	}
	if !strings.Contains(out, "web-dev is ready") {
		t.Fatalf("output:\n%s", out)
	}
}

// A failed build exits 1 with the build's error.
func TestSandboxTemplateBuildFailure(t *testing.T) {
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\n"})
	f := &fakeTemplateAPI{finalErr: "step 2 exited 1"}
	srv := f.serve(t)
	if code, out := runTemplateCLI(t, srv, "sandbox", "template", "build", dir, "--name", "web-dev"); code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if f.archive["Dockerfile"] != "FROM alpine\n" {
		t.Fatalf("archive %v", f.archive)
	}
}

// Folders the packer drops unasked are named, because a Dockerfile may copy
// them: caches and folders an ignore file decides on are not.
func TestSandboxTemplateBuildNamesLeftOutFolders(t *testing.T) {
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\nCOPY . /app\n", ".gregaleignore": "!keep/vendor/\n"})
	for _, name := range []string{"vendor", "web/node_modules", "keep/vendor", "__pycache__"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "f"), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var errOut strings.Builder
	old := *main.OsStderr
	*main.OsStderr = &errOut
	t.Cleanup(func() { *main.OsStderr = old })
	f := &fakeTemplateAPI{}
	if code, out := runTemplateCLI(t, f.serve(t), "sandbox", "template", "build", dir, "--name", "web-dev"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := errOut.String(); !strings.Contains(got, "Left out of the build: vendor, web/node_modules. To send one, add a line such as !vendor/ to .gregaleignore") {
		t.Fatalf("stderr: %s", got)
	}
	if f.archive["vendor/f"] != "" || f.archive["keep/vendor/f"] == "" {
		t.Fatalf("archive %v", f.archive)
	}
}

// Bad names and Dockerfiles outside the directory fail before any request.
func TestSandboxTemplateBuildRejectsBadInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\n"})
	for _, args := range [][]string{
		{"sandbox", "template", "build", dir, "--name", "Web_Dev"},
		{"sandbox", "template", "build", dir, "--name", "web", "--dockerfile", "../Dockerfile"},
		{"sandbox", "template", "build", t.TempDir(), "--name", "web"},
		{"sandbox", "template", "build", dir, "--name", "web", "--tag", "-bad"},
		{"sandbox", "template", "build", dir, "--name", "web", "--tag", "v2", "--no-wait"},
	} {
		if code, out := runTemplateCLI(t, srv, args...); code != 1 {
			t.Errorf("%v: exit %d:\n%s", args, code, out)
		}
	}
}

// `--json` prints the template as the API returned it.
func TestSandboxTemplateGetJSON(t *testing.T) {
	srv := (&fakeTemplateAPI{}).serve(t)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-templates", "get", "web-dev", "--json"})
	restore()
	var got api.SandboxTemplate
	if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || got.Name != "web-dev" || got.Build == nil {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}

// Publishing under a tag keeps what the plain name starts: the current build
// is pinned first. Publishing without one makes the plain name follow the new
// build again (ADR-20270102090000).
func TestSandboxTemplatePublishTags(t *testing.T) {
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\n"})
	for _, tc := range []struct {
		name string
		api  *fakeTemplateAPI
		args []string
		want []string
	}{
		{"tagged, older build live", &fakeTemplateAPI{liveBuild: fakeTemplateOldBuild}, []string{"--tag", "canary", "--tag", "v2"},
			[]string{"set default ", "set canary dep-1", "set v2 dep-1"}},
		{"tagged, plain name already pinned", &fakeTemplateAPI{liveBuild: fakeTemplateOldBuild, tags: map[string]string{"default": fakeTemplateOldBuild}}, []string{"--tag", "canary"},
			[]string{"set canary dep-1"}},
		{"tagged default", &fakeTemplateAPI{liveBuild: fakeTemplateOldBuild}, []string{"--tag", "default"},
			[]string{"set default dep-1"}},
		{"untagged releases the pin", &fakeTemplateAPI{tags: map[string]string{"default": fakeTemplateOldBuild}}, nil,
			[]string{"delete default"}},
		{"untagged, nothing pinned", &fakeTemplateAPI{}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"sandbox", "template", "publish", dir, "--name", "web-dev"}, tc.args...)
			if code, out := runTemplateCLI(t, tc.api.serve(t), args...); code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if !slices.Equal(tc.api.tagCalls, tc.want) {
				t.Fatalf("tag calls %q, want %q", tc.api.tagCalls, tc.want)
			}
		})
	}
}

// Only a build that is waited for moves a pinned plain name, so --no-wait says
// so before it builds; a wait that gives up says what is left to do.
func TestSandboxTemplatePublishUnwaited(t *testing.T) {
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\n"})
	var errOut strings.Builder
	old := *main.OsStderr
	*main.OsStderr = &errOut
	t.Cleanup(func() { *main.OsStderr = old })
	pinned := &fakeTemplateAPI{liveBuild: fakeTemplateOldBuild, tags: map[string]string{"default": fakeTemplateOldBuild}}
	if code, out := runTemplateCLI(t, pinned.serve(t), "sandbox", "template", "publish", dir, "--name", "web-dev", "--no-wait"); code != 1 || pinned.fields != nil || pinned.putPath != "" {
		t.Fatalf("exit %d, deployed %v:\n%s", code, pinned.fields, out)
	}
	if got := errOut.String(); !strings.Contains(got, "gregale sandbox template tag delete web-dev default") {
		t.Fatalf("stderr: %s", got)
	}
	plain := &fakeTemplateAPI{liveBuild: fakeTemplateOldBuild}
	if code, out := runTemplateCLI(t, plain.serve(t), "sandbox", "template", "publish", dir, "--name", "web-dev", "--no-wait"); code != 0 || plain.fields == nil {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	errOut.Reset()
	slow := &fakeTemplateAPI{polls: -1 << 30}
	if code, out := runTemplateCLI(t, slow.serve(t), "sandbox", "template", "publish", dir, "--name", "web-dev", "--tag", "v2", "--wait-timeout", "1s"); code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := errOut.String(); !strings.Contains(got, "gregale sandbox template tag set web-dev:dep-1 v2") {
		t.Fatalf("stderr: %s", got)
	}
}

// A failed build changes no tag but the pin that protects the plain name.
func TestSandboxTemplatePublishFailureTagsNothing(t *testing.T) {
	dir := templateDir(t, map[string]string{"Dockerfile": "FROM alpine\n"})
	f := &fakeTemplateAPI{finalErr: "step 2 exited 1", liveBuild: fakeTemplateOldBuild}
	if code, out := runTemplateCLI(t, f.serve(t), "sandbox", "template", "publish", dir, "--name", "web-dev", "--tag", "canary"); code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if want := []string{"set default "}; !slices.Equal(f.tagCalls, want) {
		t.Fatalf("tag calls %q, want %q", f.tagCalls, want)
	}
}

// The version and tag commands: list builds, point a tag at a tag's build or
// an exact one, and delete a tag.
func TestSandboxTemplateVersionCommands(t *testing.T) {
	f := &fakeTemplateAPI{tags: map[string]string{"production": fakeTemplateOldBuild}}
	srv := f.serve(t)
	code, out := runTemplateCLI(t, srv, "sandbox", "template", "version", "list", "web-dev")
	if code != 0 || !strings.Contains(out, "production") || !strings.Contains(out, "deleted") || strings.Count(out, "ready") != 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, args := range [][]string{
		{"sandbox", "template", "tag", "set", "web-dev:production", "default"},
		{"sandbox", "template", "tag", "set", "web-dev:" + fakeTemplateOldBuild, "stable"},
		{"sandbox", "template", "tag", "delete", "web-dev", "production"},
	} {
		if code, out := runTemplateCLI(t, srv, args...); code != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
	}
	want := []string{"set default " + fakeTemplateOldBuild, "set stable " + fakeTemplateOldBuild, "delete production"}
	if !slices.Equal(f.tagCalls, want) {
		t.Fatalf("tag calls %q, want %q", f.tagCalls, want)
	}
	if code, _ := runTemplateCLI(t, srv, "sandbox", "template", "tag", "set", "web-dev:missing", "x"); code != 1 {
		t.Fatalf("a missing tag exited %d, want 1", code)
	}
}
