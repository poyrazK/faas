package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestFunctionBatching deploys a Python function whose handler is wrapped by
// the SDK's batched (ADR-20261225210000): requests that arrive together reach
// it as one call, and one failed item fails only its own request.
func TestFunctionBatching(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	project := tg.slug("fnbatch")
	slug := project + "-embed"
	tg.ownApp(t, slug)
	src := fixtureSource(t, "function-batch")
	// A package of its own, because the wrapper imports its neighbour.
	pkg := filepath.Join(src, "embed", "sdk_source")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"__init__.py": nil}
	for _, name := range []string{"_function_batch.py", "release_context.py"} {
		body, err := os.ReadFile(filepath.Join("..", "..", "sdk", "python", "gregale", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = body
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(pkg, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newStory(t)

	base := tg.appURL(slug)
	if !s.step("deploy", func(t *testing.T) {
		// A project, because only its functions read their config from code.
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		res := tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--path", src, "--name", project,
			"--wait", "--timeout", deployLimit.String(), "--yes", "--no-require-authn", "--reason", "e2e-journeys run "+tg.runID)
		if res.exit != 0 {
			t.Fatalf("deploy %s failed (exit %d): %s\n%s", project, res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout)+string(res.stderr), 2000)))
		}
		eventually(t, "GET / answers", 2*time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusOK && str(jsonBody(t, r), "probe") == "gregale-e2e-batch", r.String()
		})
	}) {
		return
	}
	together := func(paths ...string) []httpResult {
		out := make([]httpResult, len(paths))
		var wg sync.WaitGroup
		for i, p := range paths {
			wg.Go(func() { out[i] = get(base + p) })
		}
		wg.Wait()
		return out
	}
	s.check("concurrent_requests_share_a_call", func(t *testing.T) {
		// Requests can land on two instances or miss the wait, so any group
		// above one in a few rounds is the proof.
		largest := 0.0
		for range 5 {
			for _, r := range together("/", "/", "/", "/") {
				if r.status != http.StatusOK {
					t.Fatalf("batched request: %s", r)
				}
				largest = max(largest, num(jsonBody(t, r), "size"))
			}
			if largest > 1 {
				t.Logf("largest batch %v", largest)
				return
			}
		}
		t.Error("20 requests in groups of 4 never shared a handler call")
	})
	s.check("failed_item_fails_alone", func(t *testing.T) {
		got := together("/", "/bad", "/")
		if got[0].status != http.StatusOK || got[2].status != http.StatusOK || got[1].status != http.StatusInternalServerError {
			t.Errorf("statuses %d %d %d, want 200 500 200", got[0].status, got[1].status, got[2].status)
		}
	})
}
