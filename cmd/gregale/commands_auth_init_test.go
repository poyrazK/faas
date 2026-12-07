package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func writeAuthProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetectAuthProject(t *testing.T) {
	for _, tc := range []struct {
		name      string
		files     map[string]string
		framework string
		want      main.AuthProject
	}{
		{"next with src/app", map[string]string{"package.json": `{"dependencies":{"next":"^15.1.0","react":"19.0.0"}}`, "tsconfig.json": "{}", "src/app/page.tsx": ""},
			"", main.AuthProject{Framework: "next", TypeScript: true, Base: "src", NextMajor: 15, DevURL: "http://localhost:3000"}},
		{"next 16 with app", map[string]string{"package.json": `{"dependencies":{"next":"16.0.1"}}`, "app/page.jsx": ""},
			"", main.AuthProject{Framework: "next", NextMajor: 16, DevURL: "http://localhost:3000"}},
		{"vite react", map[string]string{"package.json": `{"type":"module","dependencies":{"react":"^18"},"devDependencies":{"vite":"^5"}}`, "index.html": ""},
			"", main.AuthProject{Framework: "react", ESM: true, DevURL: "http://localhost:5173"}},
		{"node backend", map[string]string{"package.json": `{"type":"module","dependencies":{"express":"^4"}}`, "src/index.js": ""},
			"", main.AuthProject{Framework: "node", ESM: true, Base: "src", DevURL: "http://localhost:3000"}},
		{"python fastapi", map[string]string{"requirements.txt": "fastapi==0.110\nuvicorn\n"},
			"", main.AuthProject{Framework: "python", FastAPI: true, DevURL: "http://localhost:8000"}},
		{"plain html in public", map[string]string{"public/index.html": "<html></html>"},
			"", main.AuthProject{Framework: "html", Base: "public", DevURL: "http://localhost:8080"}},
		{"python with a frontend package.json", map[string]string{"package.json": `{"devDependencies":{"tailwindcss":"^3"}}`, "pyproject.toml": "[project]\ndependencies = [\"fastapi\"]\n"},
			"", main.AuthProject{Framework: "python", FastAPI: true, DevURL: "http://localhost:8000"}},
		{"framework flag wins", map[string]string{"package.json": `{"dependencies":{"next":"15"}}`},
			"node", main.AuthProject{Framework: "node", DevURL: "http://localhost:3000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := main.DetectAuthProject(writeAuthProject(t, tc.files), tc.framework)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if _, err := main.DetectAuthProject(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "--framework") {
		t.Fatalf("an empty directory: %v, want a hint to pass --framework", err)
	}
	if _, err := main.DetectAuthProject(writeAuthProject(t, map[string]string{"package.json": `{"dependencies":{"react":"^18","react-scripts":"5"}}`}), ""); err == nil || !strings.Contains(err.Error(), "Vite") {
		t.Fatalf("React without Vite: %v, want a refusal naming Vite", err)
	}
	if _, err := main.DetectAuthProject(writeAuthProject(t, map[string]string{"package.json": "{"}), ""); err == nil {
		t.Fatal("a malformed package.json was accepted")
	}
}

func TestAuthProjectFilesRenderForTheLanguage(t *testing.T) {
	const url = "https://shop-auth.gregale.app"
	for _, project := range []main.AuthProject{
		{Framework: "next", TypeScript: true}, {Framework: "next", NextMajor: 16, Base: "src"}, {Framework: "react", TypeScript: true}, {Framework: "react"},
		{Framework: "html"}, {Framework: "node"}, {Framework: "node", TypeScript: true}, {Framework: "node", ESM: true}, {Framework: "python", FastAPI: true}, {Framework: "python"},
	} {
		files := main.AuthProjectFiles(project, url)
		if len(files) == 0 {
			t.Fatalf("%+v: no files", project)
		}
		for _, file := range files {
			if strings.ContainsAny(file.Content, "«»") || strings.Contains(file.Content, "{{AUTH_URL}}") {
				t.Errorf("%+v %s: unrendered markers", project, file.Path)
			}
			typed := strings.Contains(file.Content, "type NextRequest") || strings.Contains(file.Content, ": Request") || strings.Contains(file.Content, "ReactNode")
			if typed && !project.TypeScript {
				t.Errorf("%+v %s: TypeScript in a JavaScript file", project, file.Path)
			}
			if (strings.HasSuffix(file.Path, ".ts") || strings.HasSuffix(file.Path, ".tsx")) && !project.TypeScript {
				t.Errorf("%+v: wrote %s to a JavaScript project", project, file.Path)
			}
		}
	}
	next16 := main.AuthProjectFiles(main.AuthProject{Framework: "next", NextMajor: 16, Base: "src"}, url)
	if next16[3].Path != "src/proxy.js" || !strings.Contains(next16[3].Content, "export async function proxy(request)") {
		t.Errorf("Next.js 16 gets proxy.js, got %s", next16[3].Path)
	}
	next15 := main.AuthProjectFiles(main.AuthProject{Framework: "next", TypeScript: true}, url)
	if next15[3].Path != "middleware.ts" || !strings.Contains(next15[3].Content, "export async function middleware(request: NextRequest)") {
		t.Errorf("Next.js 15 gets middleware.ts, got %s", next15[3].Path)
	}
	html := main.AuthProjectFiles(main.AuthProject{Framework: "html"}, url)
	if !strings.Contains(html[0].Content, "createAuthClient({ url: '"+url+"' })") {
		t.Error("the plain HTML script carries the Auth URL")
	}
	python := main.AuthProjectFiles(main.AuthProject{Framework: "python"}, url)
	if strings.Contains(python[0].Content, "fastapi") {
		t.Error("FastAPI code in a project without FastAPI")
	}
	// Found by the 2026-11-29 local trial: the Python SDK's claim is
	// subject, a backend run without .env needs a clear error, and a session
	// just returned by the hosted pages skips /sign-in's loop guard.
	if !strings.Contains(python[0].Content, "claims.subject is the user ID") || !strings.Contains(python[0].Content, "GREGALE_AUTH_URL is not set") {
		t.Error("the Python helper names claims.subject and explains a missing GREGALE_AUTH_URL")
	}
	if node := main.AuthProjectFiles(main.AuthProject{Framework: "node"}, url); !strings.Contains(node[0].Content, "GREGALE_AUTH_URL is not set") {
		t.Error("the Node helper explains a missing GREGALE_AUTH_URL")
	}
	if !strings.Contains(next15[4].Content, "const fresh = await auth.sessionFromUrl()") || !strings.Contains(next15[4].Content, "(!fresh || wasFresh === '1')") {
		t.Errorf("%s: a fresh hosted sign-in must skip the bounce guard once", next15[4].Path)
	}
}

func TestAddPackageDependency(t *testing.T) {
	for name, raw := range map[string]string{
		"two spaces":   "{\n  \"name\": \"shop\",\n  \"dependencies\": {\n    \"react\": \"^18\"\n  }\n}\n",
		"tabs":         "{\n\t\"dependencies\": {\n\t\t\"react\": \"^18\"\n\t}\n}\n",
		"empty object": "{\n  \"dependencies\": {}\n}\n",
		"no key":       "{\n  \"name\": \"shop\"\n}\n",
		"empty file":   "{}",
		"dev only":     "{\"devDependencies\": {\"vite\": \"^5\"}}",
	} {
		out, ok := main.AddPackageDependency([]byte(raw), "@gregale/auth", "^0.1.0")
		if !ok {
			t.Errorf("%s: refused", name)
			continue
		}
		var pkg struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if err := json.Unmarshal(out, &pkg); err != nil || pkg.Dependencies["@gregale/auth"] != "^0.1.0" {
			t.Errorf("%s: %s (%v)", name, out, err)
		}
		if name == "two spaces" && !strings.Contains(string(out), "\n    \"@gregale/auth\": \"^0.1.0\",\n    \"react\"") {
			t.Errorf("%s: indentation not kept:\n%s", name, out)
		}
	}
	if _, ok := main.AddPackageDependency([]byte(`not json`), "@gregale/auth", "^0.1.0"); ok {
		t.Error("an unparseable package.json was changed")
	}
}

func TestAuthDatabaseCost(t *testing.T) {
	if _, err := main.AuthDatabaseCost(api.PlanFree, nil); err == nil || !strings.Contains(err.Error(), "no managed PostgreSQL") {
		t.Errorf("Free: %v", err)
	}
	one := []api.ManagedPostgresDatabase{{Name: "shop-db", State: "ready"}, {Name: "old", State: "deleted"}}
	if _, err := main.AuthDatabaseCost(api.PlanHobby, one); err == nil || !strings.Contains(err.Error(), "--database") {
		t.Errorf("Hobby at its database limit: %v", err)
	}
	cost, err := main.AuthDatabaseCost(api.PlanPro, one)
	if err != nil || !strings.Contains(cost, "3 database(s) (1 in use)") || !strings.Contains(cost, "75 compute-unit hours") {
		t.Errorf("Pro: %q, %v", cost, err)
	}
}

// The Auth app is a deployed app: a full plan is refused before init makes
// and waits for a database it could not use.
func TestAuthAppRoom(t *testing.T) {
	full := api.AccountResponse{Plan: "hobby", AppCount: 5, Limits: api.AccountLimits{DeployedApps: 5}}
	if err := main.AuthAppRoom(full); err == nil || !strings.Contains(err.Error(), "allows 5 deployed apps and 5 are in use") {
		t.Errorf("full plan: %v", err)
	}
	if err := main.AuthAppRoom(api.AccountResponse{Plan: "hobby", AppCount: 4, Limits: api.AccountLimits{DeployedApps: 5}}); err != nil {
		t.Errorf("one place left: %v", err)
	}
	if err := main.AuthAppRoom(api.AccountResponse{Plan: "scale", AppCount: 900}); err != nil {
		t.Errorf("no limit reported: %v", err)
	}
}

// A new Auth app without an email provider cannot confirm sign-ups, so init
// says so first; one with a provider, or with autoconfirm, needs no step.
func TestAuthInitEmailStep(t *testing.T) {
	var settings main.AuthPublicSettings
	settings.Signup.Enabled = true
	if !main.AuthNeedsEmailProvider(settings) {
		t.Error("open sign-up with no provider must ask for one")
	}
	settings.Signup.Autoconfirm = true
	if main.AuthNeedsEmailProvider(settings) {
		t.Error("autoconfirm sends no confirmation")
	}
	settings.Signup.Autoconfirm, settings.Email.Configured = false, true
	if main.AuthNeedsEmailProvider(settings) {
		t.Error("a configured provider sends it")
	}
	if step := main.AuthEmailStep("shop-auth"); !strings.Contains(step, "gregale auth config shop-auth --email-provider resend") || !strings.Contains(step, "email_provider_unconfigured") {
		t.Errorf("step = %q", step)
	}
}

// A custom domain added after the Auth app was made moves the app's URL but
// not the issuer its tokens carry (AUTH_EXTERNAL_URL is fixed at creation).
func TestAuthIssuerMoved(t *testing.T) {
	var settings main.AuthPublicSettings
	if got := main.AuthIssuerMoved(settings, "https://auth.shop.example/auth/v1"); got != "" {
		t.Errorf("an app without the issuer field must not warn: %q", got)
	}
	settings.Issuer = "https://shop-auth.gregale.app/auth/v1"
	if got := main.AuthIssuerMoved(settings, settings.Issuer); got != "" {
		t.Errorf("same issuer warned: %q", got)
	}
	got := main.AuthIssuerMoved(settings, "https://auth.shop.example/auth/v1")
	if !strings.Contains(got, "issued by https://shop-auth.gregale.app/auth/v1") || !strings.Contains(got, "custom domains are not supported") {
		t.Errorf("warning = %q", got)
	}
}

func TestWireAuthProjectNeverOverwrites(t *testing.T) {
	dir := writeAuthProject(t, map[string]string{
		"package.json":           "{\n  \"dependencies\": {\n    \"next\": \"^15.0.0\"\n  }\n}\n",
		"tsconfig.json":          "{}",
		"app/page.tsx":           "",
		"app/dashboard/page.tsx": "// mine\n",
		".env.local":             "OTHER=1",
	})
	project, err := main.DetectAuthProject(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	const url = "https://shop-auth.gregale.app"
	result := main.AuthInitResult{URL: url}
	if err := main.WireAuthProject(dir, project, &result, true); err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, file := range result.Files {
		actions[file.Path] = file.Action
	}
	if actions["app/dashboard/page.tsx"] != "exists" || actions["app/sign-in/page.tsx"] != "written" || actions["middleware.ts"] != "written" {
		t.Fatalf("actions %v", actions)
	}
	if mine, _ := os.ReadFile(filepath.Join(dir, "app/dashboard/page.tsx")); string(mine) != "// mine\n" {
		t.Fatal("an existing file was overwritten")
	}
	if env, _ := os.ReadFile(filepath.Join(dir, ".env.local")); string(env) != "OTHER=1\nNEXT_PUBLIC_GREGALE_AUTH_URL="+url+"\n" {
		t.Fatalf(".env.local = %q", env)
	}
	if pkg, _ := os.ReadFile(filepath.Join(dir, "package.json")); !strings.Contains(string(pkg), `"@gregale/auth": "^0.1.0"`) || result.Dependency.Action != "add" {
		t.Fatalf("package.json = %s (%+v)", pkg, result.Dependency)
	}

	again := main.AuthInitResult{URL: url}
	if err := main.WireAuthProject(dir, project, &again, true); err != nil {
		t.Fatal(err)
	}
	for _, file := range again.Files {
		if file.Action != "exists" {
			t.Errorf("second run: %s %s", file.Action, file.Path)
		}
	}
	if again.Env.Action != "present" || again.Dependency.Action != "present" {
		t.Errorf("second run: env %s, dependency %s", again.Env.Action, again.Dependency.Action)
	}

	other := main.AuthInitResult{URL: "https://other-auth.gregale.app"}
	if err := main.WireAuthProject(dir, project, &other, true); err != nil {
		t.Fatal(err)
	}
	if other.Env.Action != "differs" {
		t.Errorf("another Auth URL: env %s, want differs", other.Env.Action)
	}
}

func TestWireAuthProjectNoWriteReturnsFiles(t *testing.T) {
	dir := writeAuthProject(t, map[string]string{"requirements.txt": "flask\n"})
	project, err := main.DetectAuthProject(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	result := main.AuthInitResult{URL: "https://api-auth.gregale.app"}
	if err := main.WireAuthProject(dir, project, &result, false); err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || result.Files[0].Action != "create" || !strings.Contains(result.Files[0].Content, "verify_header") {
		t.Fatalf("files %+v", result.Files)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("--no-write wrote files: %v", entries)
	}
	if req, _ := os.ReadFile(filepath.Join(dir, "requirements.txt")); string(req) != "flask\n" {
		t.Fatalf("--no-write changed requirements.txt: %q", req)
	}
	if result.Env.Key != "GREGALE_AUTH_URL" || result.Env.Action != "add" || result.Dependency.Action != "add" {
		t.Fatalf("env %+v dependency %+v", result.Env, result.Dependency)
	}
}

func TestDefaultAuthAppNameAndRedirects(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Shop_App")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := main.DefaultAuthAppName(dir); got != "my-shop-app-auth" {
		t.Errorf("name %q", got)
	}
	for _, tc := range []struct {
		site      string
		redirects []string
		target    string
		want      bool
	}{
		{"http://localhost:3000/", nil, "http://localhost:3000", true},
		{"http://localhost:3000", nil, "http://localhost:3000/sign-in", true},
		{"http://localhost:3000/app", nil, "http://localhost:3000/sign-in", false},
		{"https://shop.example.com", []string{"http://localhost:3000/callback"}, "http://localhost:3000/callback/x", true},
		{"https://shop.example.com", []string{"http://localhost:3000/callback"}, "http://localhost:3000/callback-other", false},
		{"https://shop.example.com", []string{"https://x.example.com"}, "http://localhost:3000", false},
	} {
		if got := main.AuthAllowsRedirectURL(tc.site, tc.redirects, tc.target); got != tc.want {
			t.Errorf("site %s redirects %v target %s: %v, want %v", tc.site, tc.redirects, tc.target, got, tc.want)
		}
	}
}

// The plain JavaScript and Python files parse, where node and python3 exist.
func TestAuthProjectFilesParse(t *testing.T) {
	dir := t.TempDir()
	check := func(tool string, file main.AuthFile, args ...string) {
		if _, err := exec.LookPath(tool); err != nil {
			t.Logf("%s not installed; %s not checked", tool, file.Path)
			return
		}
		// node reads a .js file outside a "type": "module" package as CommonJS.
		target := filepath.Join(dir, strings.ReplaceAll(file.Path, "/", "_"))
		if tool == "node" {
			target = strings.TrimSuffix(strings.TrimSuffix(target, ".js"), ".mjs") + ".mjs"
		}
		if err := os.WriteFile(target, []byte(file.Content), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(tool, append(args, target)...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", file.Path, err, out)
		}
	}
	for _, project := range []main.AuthProject{{Framework: "html"}, {Framework: "node"}, {Framework: "node", ESM: true}} {
		for _, file := range main.AuthProjectFiles(project, "https://shop-auth.gregale.app") {
			check("node", file, "--check")
		}
	}
	for _, project := range []main.AuthProject{{Framework: "python"}, {Framework: "python", FastAPI: true}} {
		check("python3", main.AuthProjectFiles(project, "https://shop-auth.gregale.app")[0], "-m", "py_compile")
	}
}

// A file under another extension, or the other Next.js edge file, takes the
// generated file's place: writing beside it breaks the build.
func TestWireAuthProjectSeesOtherExtensionsAndEdgeFiles(t *testing.T) {
	dir := writeAuthProject(t, map[string]string{
		"package.json":          "{\n  \"dependencies\": {\n    \"next\": \"^16.0.0\"\n  }\n}\n",
		"app/dashboard/page.js": "// mine\n",
		"middleware.js":         "// mine\n",
	})
	project, err := main.DetectAuthProject(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	project = main.OverrideAuthProjectBy(project, true, false, 0, false, false)
	if taken, ok := main.AuthPathTaken(dir, "proxy.ts"); !ok || taken != "middleware.js" {
		t.Fatalf("proxy.ts taken by %q, %v", taken, ok)
	}
	result := main.AuthInitResult{URL: "https://shop-auth.gregale.app"}
	if err := main.WireAuthProject(dir, project, &result, true); err != nil {
		t.Fatal(err)
	}
	for _, file := range result.Files {
		switch file.Path {
		case "app/dashboard/page.tsx":
			if file.Action != "exists" || file.Existing != "app/dashboard/page.js" {
				t.Errorf("dashboard: %+v", file)
			}
		case "proxy.ts":
			if file.Action != "exists" || file.Existing != "middleware.js" {
				t.Errorf("edge file: %+v", file)
			}
		}
	}
	for _, name := range []string{"app/dashboard/page.tsx", "proxy.ts"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was written beside the project's own file", name)
		}
	}
	if !strings.Contains(strings.Join(result.NextSteps, "\n"), "middleware.js already exists, so init did not protect /dashboard") {
		t.Errorf("next steps do not ask to protect /dashboard by hand: %v", result.NextSteps)
	}
}

func TestAuthNextStepsLoadTheEnvFileThisProjectCan(t *testing.T) {
	for _, tc := range []struct {
		name    string
		project main.AuthProject
		want    string
	}{
		{"commonjs", main.AuthProject{Framework: "node"}, "require('dotenv/config')"},
		{"commonjs under src", main.AuthProject{Framework: "node", Base: "src"}, "import('./src/gregale-auth.mjs').then("},
		{"esm", main.AuthProject{Framework: "node", ESM: true}, "node --env-file=.env"},
		{"typescript", main.AuthProject{Framework: "node", TypeScript: true}, "tsx --env-file=.env"},
		{"flask", main.AuthProject{Framework: "python"}, "load_dotenv()"},
		{"fastapi", main.AuthProject{Framework: "python", FastAPI: true}, "uvicorn --env-file .env"},
	} {
		steps := strings.Join(main.AuthNextSteps(tc.project, &main.AuthInitResult{URL: "https://shop-auth.gregale.app"}), "\n")
		if !strings.Contains(steps, tc.want) {
			t.Errorf("%s: next steps lack %q:\n%s", tc.name, tc.want, steps)
		}
	}
	if steps := strings.Join(main.AuthNextSteps(main.AuthProject{Framework: "node"}, &main.AuthInitResult{URL: "https://shop-auth.gregale.app"}), "\n"); strings.Contains(steps, "import 'dotenv/config'") {
		t.Errorf("commonjs project told to import: %s", steps)
	}
}

func TestOverrideAuthProject(t *testing.T) {
	next := main.OverrideAuthProjectBy(main.AuthProject{Framework: "next"}, true, true, 16, true, true)
	if !next.TypeScript || next.Base != "src" || next.NextMajor != 16 || next.FastAPI || next.ESM {
		t.Errorf("next: %+v", next)
	}
	python := main.OverrideAuthProjectBy(main.AuthProject{Framework: "python"}, true, true, 16, true, true)
	if python.TypeScript || python.Base != "" || !python.FastAPI || python.NextMajor != 0 {
		t.Errorf("python: %+v", python)
	}
	node := main.OverrideAuthProjectBy(main.AuthProject{Framework: "node"}, false, false, 0, false, true)
	if !node.ESM {
		t.Errorf("node: %+v", node)
	}
}
