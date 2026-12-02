package main_test

import (
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// TestSecretsUnsetTakesALeadingAppSlug: `secrets rm h14-py H14_SWEEP`
// answered only "no linked Gregale project context" on production-us rc.297,
// while `secrets set h14-py KEY=VALUE` takes the slug (Hunt 14 H14-86).
// A lone key is never taken for the app.
func TestSecretsUnsetTakesALeadingAppSlug(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:9")
	t.Setenv("FAAS_TOKEN", "test-token")
	main.ResetJSONOut(t)
	for _, verb := range []string{"rm", "unset"} {
		stdout, stderr, restore := main.SwapIO(t)
		code := main.Run([]string{"secrets", verb, "h14-py", "H14_SWEEP", "--dry-run"})
		restore()
		if code != 0 || !strings.Contains(stdout.String()+stderr(), "app=h14-py") {
			t.Fatalf("secrets %s: exit=%d out=%q err=%q", verb, code, stdout.String(), stderr())
		}
	}
	// With --app, every word is a key unless it repeats the --app slug, so
	// lower-case keys (ADR-20261128195037) can be removed by name.
	stdout, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"env", "unset", "--app", "other", "foo", "bar", "--dry-run"})
	restore()
	if out := stdout.String() + stderr(); code != 0 || !strings.Contains(out, "app=other") || !strings.Contains(out, "foo") {
		t.Fatalf("--app with lower-case keys: exit=%d out=%q", code, out)
	}
	stdout, stderr, restore = main.SwapIO(t)
	code = main.Run([]string{"secrets", "rm", "other", "H14_SWEEP", "--app", "other", "--dry-run"})
	restore()
	if out := stdout.String() + stderr(); code != 0 || !strings.Contains(out, "app=other") || strings.Contains(out, "other,") {
		t.Fatalf("a leading word repeating --app: exit=%d out=%q", code, out)
	}
	_, stderr, restore = main.SwapIO(t)
	code = main.Run([]string{"secrets", "rm", "H14_SWEEP", "--dry-run"})
	restore()
	if code != 1 || !strings.Contains(stderr(), "no linked Gregale project context") {
		t.Fatalf("a lone key must not become the app: exit=%d stderr=%q", code, stderr())
	}
}
