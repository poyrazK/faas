package main_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// TestRunDoctorChecks_LoopbackBindError pins the loopback-bind
// check's failure path. Fixture writes a server.js containing the
// canonical bad bind; the check must return status=error +
// code=app_loopback_bound + the whycopy hint containing
// "127.0.0.1" so the customer sees the root cause.
func TestRunDoctorChecks_LoopbackBindError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.js"), []byte("app.listen(8080, '127.0.0.1');\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	rep := main.RunDoctorChecks(dir)
	if len(rep.Checks) != 8 {
		t.Fatalf("expected 8 checks, got %d", len(rep.Checks))
	}
	var loopback *main.DoctorCheck
	for i := range rep.Checks {
		if rep.Checks[i].Name == "loopback-bind" {
			loopback = &rep.Checks[i]
		}
	}
	if loopback == nil {
		t.Fatalf("loopback-bind check missing")
	}
	if loopback.Status != "error" {
		t.Fatalf("expected error, got %q", loopback.Status)
	}
	if loopback.Code != api.CodeAppLoopbackBound {
		t.Fatalf("expected code %q, got %q", api.CodeAppLoopbackBound, loopback.Code)
	}
	if !strings.Contains(loopback.Hint, "127.0.0.1") {
		t.Fatalf("hint must mention 127.0.0.1, got %q", loopback.Hint)
	}
	if len(loopback.Sources) == 0 {
		t.Fatalf("expected sources to list server.js")
	}
	if !strings.Contains(loopback.Sources[0], "server.js") {
		t.Fatalf("expected sources[0] to mention server.js, got %q", loopback.Sources[0])
	}
}

// TestRunDoctorChecks_CleanRepo pins the clean local path: source
// checks are ok, while checks that require deployed telemetry are
// explicitly skipped. The shape matters: JSON output must be
// deterministic without claiming an unperformed check passed.
func TestRunDoctorChecks_CleanRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.js"), []byte("app.listen(process.env.PORT);\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	rep := main.RunDoctorChecks(dir)
	skipped := map[string]bool{
		"port-bind": true, "runtime-oom": true, "dep-install": true, "startup-timeout": true,
	}
	for _, c := range rep.Checks {
		want := "ok"
		if skipped[c.Name] {
			want = "skipped"
			if c.Reason == "" {
				t.Errorf("check %s is skipped without a reason", c.Name)
			}
		}
		if c.Status != want {
			t.Errorf("check %s expected %s, got %q (code=%s, hint=%s)",
				c.Name, want, c.Status, c.Code, c.Hint)
		}
	}
}

func TestRunDoctorChecks_HardCodedPortIsAdvisory(t *testing.T) {
	tests := []struct {
		name   string
		file   string
		source string
		port   string
	}{
		{name: "node", file: "server.js", source: "app.listen(3000, '0.0.0.0');\n", port: "3000"},
		{name: "python", file: "app.py", source: "app.run(host='0.0.0.0', port=5000)\n", port: "5000"},
		{name: "go", file: "main.go", source: `http.ListenAndServe(":8080", mux)` + "\n", port: "8080"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.source), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			rep := main.RunDoctorChecks(dir)
			var portCheck *main.DoctorCheck
			for i := range rep.Checks {
				if rep.Checks[i].Name == "port-bind" {
					portCheck = &rep.Checks[i]
				}
			}
			if portCheck == nil {
				t.Fatal("port-bind check missing")
			}
			if portCheck.Status != "warn" || portCheck.Code != "hard_coded_port" {
				t.Fatalf("port-bind = %+v, want advisory hard_coded_port warning", portCheck)
			}
			if !strings.Contains(portCheck.Hint, "fixed port "+tc.port) || !strings.Contains(portCheck.Fix, "PORT") || !strings.Contains(portCheck.Fix, "hosting.port: "+tc.port) {
				t.Fatalf("port-bind hint/fix = %+v, want explanation and PORT remediation", portCheck)
			}
			if len(portCheck.Sources) != 1 || !strings.HasSuffix(portCheck.Sources[0], tc.file+":1") {
				t.Fatalf("port-bind sources = %v, want %s:1", portCheck.Sources, tc.file)
			}
			if rep.HasErrors() || !rep.HasWarnings() {
				t.Fatalf("report errors=%t warnings=%t, want warn-only", rep.HasErrors(), rep.HasWarnings())
			}
			var rendered strings.Builder
			main.RenderDoctorHuman(&rendered, rep)
			for _, want := range []string{"port-bind — warn", "PORT", "sources:", tc.file + ":1"} {
				if !strings.Contains(rendered.String(), want) {
					t.Errorf("human doctor output missing %q:\n%s", want, rendered.String())
				}
			}
		})
	}
}

func TestRunDoctorChecks_PortFallbackAndNonRuntimeFilesDoNotWarn(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"server.js":      "app.listen(Number(process.env.PORT) || 3000);\n// app.listen(8080);\n",
		"server.test.js": "app.listen(8080);\n",
		"README.md":      "The old example used app.listen(3000).\n",
	}
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	rep := main.RunDoctorChecks(dir)
	for _, check := range rep.Checks {
		if check.Name == "port-bind" {
			if check.Status != "skipped" || check.Code != "" {
				t.Fatalf("port-bind = %+v, want skipped because runtime listener is not locally observable", check)
			}
			return
		}
	}
	t.Fatal("port-bind check missing")
}

// TestRunDoctorChecks_PythonTestFilesDoNotRequireEnv: test_*.py and
// conftest.py are tests, like *_test.go and *.test.js, so a variable only
// they read is not a production requirement (mcp-python-tasks reads
// MCP_TASKS_TEST_GREGALE in test_task_receipt.py).
func TestRunDoctorChecks_PythonTestFilesDoNotRequireEnv(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"server.py":          "import os\nprint('ok')\n",
		"test_server.py":     "import os\nbinary = os.environ[\"ONLY_IN_TESTS\"]\n",
		"conftest.py":        "import os\nurl = os.environ[\"ONLY_IN_CONFTEST\"]\n",
		"latest_settings.py": "import os\nkey = os.environ[\"REAL_REQUIREMENT\"]\n",
	}
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	rep := main.RunDoctorChecks(dir)
	for _, check := range rep.Checks {
		if check.Name != "env-required" {
			continue
		}
		if !slices.Equal(check.Sources, []string{"REAL_REQUIREMENT"}) {
			t.Fatalf("env-required sources = %v, want only REAL_REQUIREMENT (test files excluded): %+v", check.Sources, check)
		}
		return
	}
	t.Fatal("env-required check missing")
}

// TestRunDoctorChecks_EnvVarMissing pins the env-required check.
// Fixture writes source that references $DATABASE_URL but no
// .gregale/env.json declares it. Without the app's env and secret names
// the check cannot tell whether it is set, so it warns with
// code=env_var_missing (CLI audit 2026-10-31); a checked app makes it an
// error (TestDoctorEnvRequiredKnowsPlatformAndAppVariables).
func TestRunDoctorChecks_EnvVarMissing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte(`import os\nprint(os.environ["DATABASE_URL"])\n`), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	rep := main.RunDoctorChecks(dir)
	var envCheck *main.DoctorCheck
	for i := range rep.Checks {
		if rep.Checks[i].Name == "env-required" {
			envCheck = &rep.Checks[i]
		}
	}
	if envCheck == nil {
		t.Fatalf("env-required check missing")
	}
	if envCheck.Status != "warn" {
		t.Fatalf("expected warn, got %q", envCheck.Status)
	}
	if envCheck.Code != api.CodeEnvVarMissing {
		t.Fatalf("expected code %q, got %q", api.CodeEnvVarMissing, envCheck.Code)
	}
	if len(envCheck.Sources) == 0 || envCheck.Sources[0] != "DATABASE_URL" {
		t.Fatalf("expected Sources[0]=DATABASE_URL, got %v", envCheck.Sources)
	}
}

func TestRunDoctorChecks_EnvVarReferenceForms(t *testing.T) {
	tests := []struct {
		name        string
		source      string
		optional    string
		wantStatus  string
		wantSources []string
	}{
		{name: "node dot property", source: "const token = process.env.API_TOKEN;\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "node bracket property", source: "const token = process.env[\"API_TOKEN\"];\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "python get", source: "token = os.environ.get(\"API_TOKEN\")\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "python bracket", source: "token = os.environ[\"API_TOKEN\"]\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "go getenv", source: "token := os.Getenv(\"API_TOKEN\")\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "node object property", source: "const config = {token: process.env.API_TOKEN};\n", wantStatus: "warn", wantSources: []string{"API_TOKEN"}},
		{name: "multiple references", source: "a := os.Getenv(\"FIRST_KEY\"); b := os.Getenv(\"SECOND_KEY\")\n", wantStatus: "warn", wantSources: []string{"FIRST_KEY", "SECOND_KEY"}},
		{name: "node fallback", source: "model := process.env.MODEL || \"default\"\n", wantStatus: "ok"},
		{name: "python fallback", source: "model = os.environ.get(\"MODEL\", \"default\")\n", wantStatus: "ok"},
		{name: "platform port", source: "port := os.Getenv(\"PORT\")\n", wantStatus: "ok"},
		{name: "comment only", source: "// process.env.API_TOKEN\n# os.environ[\"OTHER_KEY\"]\n", wantStatus: "ok"},
		{name: "declared optional", source: "value := process.env.OPTIONAL_KEY;\n", optional: `{"optional":["OPTIONAL_KEY"]}`, wantStatus: "ok"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "source.txt"), []byte(tt.source), 0o644); err != nil {
				t.Fatalf("write source: %v", err)
			}
			if tt.optional != "" {
				if err := os.Mkdir(filepath.Join(dir, ".gregale"), 0o755); err != nil {
					t.Fatalf("mkdir metadata: %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".gregale", "env.json"), []byte(tt.optional), 0o644); err != nil {
					t.Fatalf("write metadata: %v", err)
				}
			}

			rep := main.RunDoctorChecks(dir)
			var envCheck *main.DoctorCheck
			for i := range rep.Checks {
				if rep.Checks[i].Name == "env-required" {
					envCheck = &rep.Checks[i]
					break
				}
			}
			if envCheck == nil {
				t.Fatalf("env-required check missing")
			}
			if envCheck.Status != tt.wantStatus {
				t.Fatalf("status = %q, want %q (sources=%v)", envCheck.Status, tt.wantStatus, envCheck.Sources)
			}
			if !reflect.DeepEqual(envCheck.Sources, tt.wantSources) {
				t.Fatalf("sources = %v, want %v", envCheck.Sources, tt.wantSources)
			}
			if tt.name == "node dot property" {
				for _, want := range []string{"gregale env push --app <app-slug> -f .env", "gregale env set --app <app-slug> API_TOKEN=<value>"} {
					if !strings.Contains(envCheck.Fix, want) {
						t.Errorf("fix missing %q: %s", want, envCheck.Fix)
					}
				}
				// The tree made `env set` the name again (ADR-20261026145832);
				// the earlier `secrets set` must not come back.
				if strings.Contains(envCheck.Fix, "gregale secrets set") {
					t.Errorf("fix names the earlier command: %s", envCheck.Fix)
				}
			}
		})
	}
}

func TestRunDoctorChecks_EnvVarSkipsDocumentationExamples(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("Use process.env.API_TOKEN in your handler.\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	rep := main.RunDoctorChecks(dir)
	for _, check := range rep.Checks {
		if check.Name == "env-required" {
			if check.Status != "ok" {
				t.Fatalf("env-required status = %q, want ok (sources=%v)", check.Status, check.Sources)
			}
			return
		}
	}
	t.Fatal("env-required check missing")
}

func TestRunDoctorChecks_IgnoresNonRuntimeFixtureEvidence(t *testing.T) {
	dir := t.TempDir()
	valid := "require('http').createServer((req, res) => res.end('ok')).listen(process.env.PORT || 8080, '0.0.0.0')\n"
	if err := os.WriteFile(filepath.Join(dir, "server.js"), []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture := "// app.listen(8080, '127.0.0.1')\nconst expectedArchitecture = 'linux/aarch64'\nconst token = process.env.TEST_DATABASE_URL\n"
	if err := os.WriteFile(filepath.Join(dir, "server.test.js"), []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := main.RunDoctorChecks(dir)
	for _, check := range rep.Checks {
		if (check.Name == "loopback-bind" || check.Name == "arch" || check.Name == "env-required") && check.Status != "ok" {
			t.Fatalf("%s = %+v, valid workload must not inherit fixture findings", check.Name, check)
		}
	}
}

func TestExecutableHeaderMismatchUsesBinaryFormat(t *testing.T) {
	elfAMD64 := make([]byte, 64)
	copy(elfAMD64, "\x7fELF")
	elfAMD64[5] = 1
	binary.LittleEndian.PutUint16(elfAMD64[18:20], 62)
	elfARM64 := append([]byte(nil), elfAMD64...)
	binary.LittleEndian.PutUint16(elfARM64[18:20], 183)
	if main.ExecutableHeaderMismatch([]byte("linux/aarch64 is only documentation")) {
		t.Fatal("plain-text architecture mention classified as executable")
	}
	if main.ExecutableHeaderMismatch(elfAMD64) {
		t.Fatal("linux/amd64 ELF classified as incompatible")
	}
	if !main.ExecutableHeaderMismatch(elfARM64) || !main.ExecutableHeaderMismatch([]byte{0xfe, 0xed, 0xfa, 0xcf}) {
		t.Fatal("incompatible executable header was accepted")
	}
}

// TestRunDoctorChecks_StatelessOnlyDir pins the stateless-only
// check's persistence-signal detection. Fixture has a database file
// under a top-level data/ directory → check fires with
// code=stateless_only_violation.
func TestRunDoctorChecks_StatelessOnlyDir(t *testing.T) {
	dir := t.TempDir()
	writeStatelessFixture(t, dir, "data/app.sqlite", "SQLite format 3\x00")
	statCheck := doctorStatelessCheck(t, dir)
	if statCheck.Status != "error" {
		t.Fatalf("expected error, got %q", statCheck.Status)
	}
	if statCheck.Code != api.CodeStatelessOnlyViolation {
		t.Fatalf("expected code %q, got %q", api.CodeStatelessOnlyViolation, statCheck.Code)
	}
}

// TestRunDoctorChecks_StatelessAllowsMigrations pins ADR-20261026152731:
// source in data/ or db/ (migrations, schemas, seed files) and an empty
// state directory are ordinary stateless code.
func TestRunDoctorChecks_StatelessAllowsMigrations(t *testing.T) {
	dir := t.TempDir()
	writeStatelessFixture(t, dir, "db/migrations/20260101_init.sql", "create table t (id int);\n")
	writeStatelessFixture(t, dir, "db/schema.ts", "export const t = 1;\n")
	writeStatelessFixture(t, dir, "data/seed.json", "{}\n")
	if err := os.Mkdir(filepath.Join(dir, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if statCheck := doctorStatelessCheck(t, dir); statCheck.Status != "ok" {
		t.Fatalf("stateless-only = %q (%v), want ok", statCheck.Status, statCheck.Sources)
	}
}

func writeStatelessFixture(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func doctorStatelessCheck(t *testing.T, dir string) main.DoctorCheck {
	t.Helper()
	rep := main.RunDoctorChecks(dir)
	for _, check := range rep.Checks {
		if check.Name == "stateless-only" {
			return check
		}
	}
	t.Fatalf("stateless-only check missing")
	return main.DoctorCheck{}
}

// TestScanSource_SkipsVendoredDirs pins the noise-reduction
// contract. Files under vendor/, node_modules/, .git/ must not
// be scanned — preflight scans the customer's tree, and
// vendored deps are large (3-30 MB) and full of false positives.
func TestScanSource_SkipsVendoredDirs(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	if err := os.Mkdir(vendor, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Write a vendor file that would trip the regex; the test
	// asserts scanSource skips it.
	if err := os.WriteFile(filepath.Join(vendor, "lib.js"),
		[]byte("app.listen(80, '127.0.0.1');\n"), 0o644); err != nil {
		t.Fatalf("write vendor: %v", err)
	}
	out := main.ScanSource(dir, (*main.LoopbackBindRegex), 5)
	if len(out) != 0 {
		t.Fatalf("expected 0 sources (vendor must be skipped), got %v", out)
	}
}

// Hunt #9: the check matched only the `app` receiver and 127.0.0.1, so
// Node's own `server.listen(port, '127.0.0.1')` and every 'localhost' bind
// reported loopback-bind ok and then failed the wake.
func TestLoopbackBindRegexListenerShapes(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"app.listen(8080, '127.0.0.1');", true},
		{"app.listen('127.0.0.1', 8080);", true},
		{"server.listen(3000, '127.0.0.1', () => {});", true},
		{"server.listen(process.env.PORT || 3000, 'localhost');", true},
		{"fastify.listen({ port: 3000, host: '127.0.0.1' })", true},
		{"server.listen(8080, '::1')", true},
		{"s.bind(('127.0.0.1', 8080))", true},
		{"app.run(host='127.0.0.1', port=8080)", true},
		{"uvicorn.run(app, host=\"localhost\", port=8000)", true},
		{"http.ListenAndServe(\"localhost:8080\", nil)", true},
		{"ln, err := net.Listen(\"tcp\", \"127.0.0.1:\"+port)", true},
		{"server.listen(process.env.PORT || 8080, '0.0.0.0')", false},
		{"app.listen(PORT, () => console.log('listening on localhost'))", false},
		{"http.ListenAndServe(\":\"+port, nil)", false},
		{"app.run(host='0.0.0.0', port=8080)", false},
		{"const db = new Client({ host: 'localhost' })", false},
		{"mongoose.connect('mongodb://localhost:27017/app')", false},
	} {
		if got := (*main.LoopbackBindRegex).MatchString(tc.line); got != tc.want {
			t.Errorf("loopbackBindRegex.MatchString(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// TestRenderDoctorHuman_HasAllChecks pins the human-renderer
// shape. The customer-facing line count must be stable so
// script consumers grep on a fixed line index per check.
func TestRenderDoctorHuman_HasAllChecks(t *testing.T) {
	dir := t.TempDir()
	rep := main.RunDoctorChecks(dir)
	var sb strings.Builder
	main.RenderDoctorHuman(&sb, rep)
	out := sb.String()
	for _, name := range []string{"port-bind", "loopback-bind", "arch", "env-required", "stateless-only", "runtime-oom", "dep-install", "startup-timeout"} {
		if !strings.Contains(out, name) {
			t.Errorf("render missing check %q in:\n%s", name, out)
		}
	}
	if !strings.Contains(out, "No local findings") || !strings.Contains(out, "were skipped") {
		t.Errorf("render missing skipped-check summary in:\n%s", out)
	}
	// One summary: a clean report must not also open with "Local checks:".
	if strings.Contains(out, "Local checks:") || strings.Count(out, "findings") != 1 {
		t.Errorf("clean report repeats its summary:\n%s", out)
	}
}

// TestDoctorReport_HasErrorsAndHasWarnings pins the two helpers
// the deploy path relies on. The semantics are subtle: HasErrors
// is a hard-fail signal for --doctor-strict, but HasWarnings must
// only signal "render the report + continue" (not exit 1). A
// fixture with one error + one warn must trip both helpers; an
// all-ok fixture must trip neither.
func TestDoctorReport_HasErrorsAndHasWarnings(t *testing.T) {
	t.Run("all ok trips neither", func(t *testing.T) {
		dir := t.TempDir()
		rep := main.RunDoctorChecks(dir)
		if rep.HasErrors() {
			t.Errorf("clean repo: HasErrors=true, want false")
		}
		if rep.HasWarnings() {
			t.Errorf("clean repo: HasWarnings=true, want false")
		}
	})
	t.Run("stateless fixture trips HasErrors only", func(t *testing.T) {
		dir := t.TempDir()
		writeStatelessFixture(t, dir, "data/payments.db", "")
		rep := main.RunDoctorChecks(dir)
		if !rep.HasErrors() {
			t.Errorf("stateless fixture: HasErrors=false, want true")
		}
		// The current ruleset emits "error" for stateless-only; no
		// rule emits "warn" today. The helpers must remain stable
		// even if a future check promotes a finding to warn, so we
		// only assert HasErrors here (HasWarnings is exercised by
		// the dedicated loopback-bind error fixture below for the
		// "trip BOTH helpers" path; the rule today emits error for
		// loopback-bind too, so we don't get a clean warn-only case
		// without faking — keep the test honest).
	})
	t.Run("manual fixture trips both helpers", func(t *testing.T) {
		// Synthetic report to verify the helper semantics in
		// isolation, independent of the check implementations. This
		// pins the contract for any future check that promotes
		// a finding to warn (e.g. a dep-install soft-warning).
		rep := main.DoctorReport{
			Path: "/tmp",
			Checks: []main.DoctorCheck{
				{Name: "fake-ok", Status: "ok"},
				{Name: "fake-warn", Status: "warn"},
				{Name: "fake-error", Status: "error"},
			},
		}
		if !rep.HasErrors() {
			t.Errorf("HasErrors=false, want true")
		}
		if !rep.HasWarnings() {
			t.Errorf("HasWarnings=false, want true")
		}
	})
	t.Run("warn-only trips HasWarnings, not HasErrors", func(t *testing.T) {
		rep := main.DoctorReport{
			Checks: []main.DoctorCheck{
				{Name: "fake-ok", Status: "ok"},
				{Name: "fake-warn", Status: "warn"},
			},
		}
		if rep.HasErrors() {
			t.Errorf("warn-only: HasErrors=true, want false")
		}
		if !rep.HasWarnings() {
			t.Errorf("warn-only: HasWarnings=false, want true")
		}
	})
}

func TestDeployDoctorFlagsAreMutuallyExclusive(t *testing.T) {
	if code := main.CmdDeployTarball([]string{"--doctor-strict", "--no-doctor"}); code != 1 {
		t.Fatalf("--doctor-strict + --no-doctor exit = %d, want 1", code)
	}
}
