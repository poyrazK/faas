package previewrepro

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReadBrowserFixRetriesTransientReadWithPinnedCheck(t *testing.T) {
	const slug = "pr-42-shop-api"
	initial := api.PreviewBrowserFixRequest{FailedCheckID: strings.Repeat("1", 32), FixCommitSHA: strings.Repeat("a", 40)}
	pinned := initial
	pinned.FixCheckID = strings.Repeat("2", 32)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		want := pinned.FixCheckID
		if call == 1 {
			want = ""
		}
		if got := r.URL.Query().Get("fix_browser_check_id"); got != want {
			t.Errorf("request %d used check %q, want %q", call, got, want)
		}
		response := api.PreviewBrowserFixComparison{Preview: slug, Outcome: api.PreviewBrowserFixVerified, Recheck: pinned}
		switch call {
		case 1:
			response.Outcome = api.PreviewBrowserFixPending
		case 2:
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "temporarily_unavailable", "Temporary outage", "Retry this read."))
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got, err := ReadBrowserFix(ctx, api.NewClient(server.URL, ""), slug, initial, true)
	if err != nil || got.Outcome != api.PreviewBrowserFixVerified || got.Recheck != pinned || calls.Load() != 3 {
		t.Fatalf("browser fix wait = %+v (%v) after %d requests", got, err, calls.Load())
	}
}
