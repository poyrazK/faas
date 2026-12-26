package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
	slug := tg.app(t, "fn-batch")
	src := fixtureSource(t, "function-batch")
	wrapper, err := os.ReadFile(filepath.Join("..", "..", "sdk", "python", "gregale", "_function_batch.py"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "_function_batch.py"), wrapper, 0o644); err != nil {
		t.Fatal(err)
	}
	s := newStory(t)

	var base string
	if !s.step("deploy", func(t *testing.T) {
		receipt := tg.deploy(t, slug, "--path", src)
		if base = strings.TrimRight(str(receipt, "app_url"), "/"); base == "" {
			base = tg.appURL(slug)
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
