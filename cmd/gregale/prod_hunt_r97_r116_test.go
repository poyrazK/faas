package main_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r101: `env unset A B C` stopped at the first key that was not
// set and left every later key set.
func TestEnvUnsetBatchSkipsKeysThatAreNotSet(t *testing.T) {
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	var deleted, other []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, "/v1/apps/r101/secrets/") {
			mu.Lock()
			other = append(other, r.Method+" "+r.URL.Path)
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/v1/apps/r101/secrets/")
		mu.Lock()
		deleted = append(deleted, key)
		mu.Unlock()
		if strings.HasPrefix(key, "MISSING") {
			api.WriteProblem(w, api.ErrSecretNotFound(key))
			return
		}
		main.WriteJSONTest(w, api.AppSecretRevocationResponse{ID: "rev-" + key, Status: "pending"})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	stdout, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"env", "unset", "--app", "r101", "FIRST", "MISSING", "LAST"})
	restore()
	out := stdout.String() + stderr()
	if code != 0 {
		t.Fatalf("exit=%d out=%q", code, out)
	}
	if strings.Join(deleted, ",") != "FIRST,MISSING,LAST" {
		t.Fatalf("deleted %v, want every key attempted", deleted)
	}
	if !strings.Contains(out, "MISSING was not set") {
		t.Fatalf("the missing key is not reported: %q", out)
	}

	deleted, other = nil, nil
	stdout, stderr, restore = main.SwapIO(t)
	code = main.Run([]string{"env", "unset", "--app", "r101", "MISSING_A", "MISSING_B", "--restart"})
	restore()
	if out := stdout.String() + stderr(); code == 0 || !strings.Contains(out, "No secrets removed") {
		t.Fatalf("nothing removed must fail: exit=%d out=%q", code, out)
	}
	if len(other) != 0 {
		t.Fatalf("nothing removed must not restart the app: %v", other)
	}
	stdout, stderr, restore = main.SwapIO(t)
	code = main.Run([]string{"--json", "env", "unset", "--app", "r101", "MISSING_A", "MISSING_B"})
	restore()
	if out := stdout.String(); code == 0 || !strings.Contains(out, `"not_set"`) {
		t.Fatalf("--json with nothing removed: exit=%d out=%q err=%q", code, out, stderr())
	}
}

// Prod hunt r100: in a linked checkout, `env unset other-app KEY` took
// other-app for a key of the linked app. A word no key can spell (a slug
// with a hyphen) names the app.
func TestEnvUnsetLeadingAppInLinkedCheckout(t *testing.T) {
	main.ResetJSONOut(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".gregale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gregale", "project.json"), []byte(`{"version":2,"app":"linked-app"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:9")
	t.Setenv("FAAS_TOKEN", "test-token")
	stdout, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"env", "unset", "r100-app", "R100_KEY", "--dry-run"})
	restore()
	if out := stdout.String() + stderr(); code != 0 || !strings.Contains(out, "app=r100-app") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
}

// Prod hunt r97: an explicit `--timeout-seconds 0` silently became the
// 600-second default.
func TestCronCreateRefusesExplicitZeroLimits(t *testing.T) {
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:9")
	t.Setenv("FAAS_TOKEN", "test-token")
	for flag, want := range map[string]string{
		"--timeout-seconds":  "--timeout-seconds must be at least 1",
		"--max-output-bytes": "--max-output-bytes must be at least 1",
	} {
		_, stderr, restore := main.SwapIO(t)
		code := main.Run([]string{"cron", "create", "--app", "r97", "--schedule", "*/5 * * * *", "--command", "true", flag, "0"})
		restore()
		if code == 0 || !strings.Contains(stderr(), want) {
			t.Fatalf("%s 0: exit=%d stderr=%q", flag, code, stderr())
		}
	}
}

// Prod hunt r114: `flag rollout NAME 50` answered `unknown subcommand
// "rollout"`, though rollout is a group whose verb is set.
func TestTreeGroupWithoutItsVerbNamesTheVerb(t *testing.T) {
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:9")
	t.Setenv("FAAS_TOKEN", "test-token")
	_, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"flag", "rollout", "new-export", "50", "--project", "exports"})
	restore()
	if code == 0 || !strings.Contains(stderr(), "gregale flag rollout set new-export 50") || strings.Contains(stderr(), `unknown subcommand "rollout"`) {
		t.Fatalf("exit=%d stderr=%q", code, stderr())
	}
}

// Prod hunt r102: a flag error's help hint named the app linked in a parent
// directory instead of the app on the command line.
func TestFlagErrorHintNeverNamesTheLinkedApp(t *testing.T) {
	main.ResetJSONOut(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".gregale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gregale", "project.json"), []byte(`{"version":2,"app":"linked-app"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:9")
	t.Setenv("FAAS_TOKEN", "test-token")
	_, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"app", "r102-app", "scale", "--bogus", "1"})
	restore()
	if code == 0 || strings.Contains(stderr(), "linked-app") || !strings.Contains(stderr(), "gregale app scale --help") {
		t.Fatalf("exit=%d stderr=%q", code, stderr())
	}
}

// The r114 guard must not refuse a group word today's command still runs:
// `cron run ID` fires the cron through today's `crons run`.
func TestTreeGroupGuardKeepsTodaysVerbs(t *testing.T) {
	if run := main.CronRunCommand("run", "cron-1"); strings.Contains(run, "crons ") || !strings.HasSuffix(run, " cron-1") {
		t.Fatalf("run command = %q", run)
	}
}
