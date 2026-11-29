package main_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// TestCmdRedisCreateWaitsForTheCache pins `gregale redis create`: it returns
// only once the cache's deployment is live (prod hunt 2026-11-28: commands
// answered "ERR cache unavailable" for 30 s after create returned), and an
// explicit --memory 0 is refused before any request.
func TestCmdRedisCreateWaitsForTheCache(t *testing.T) {
	old := *main.RedisCreatePoll
	*main.RedisCreatePoll = time.Millisecond
	t.Cleanup(func() { *main.RedisCreatePoll = old })
	var polls, creates atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/redis":
			creates.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"name":"sessions","memory_mb":64,"eviction_policy":"allkeys-lru","host":"sessions.svc.gregale","port":6379}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/sessions/deployments":
			status := "imaging"
			if polls.Add(1) >= 3 {
				status = "live"
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"d1","status":"` + status + `"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	main.WithCwd(t, t.TempDir())

	var out bytes.Buffer
	code := main.CaptureStdoutSwap(t, &out, func() int { return main.CmdRedis([]string{"create", "sessions", "--memory", "64"}) })
	if code != 0 || polls.Load() < 3 || !strings.Contains(out.String(), "Created Redis cache sessions") {
		t.Fatalf("create: exit %d, %d polls, stdout %q; want success after the deployment went live", code, polls.Load(), out.String())
	}

	before := creates.Load()
	if code := main.CaptureStdoutSwap(t, &out, func() int { return main.CmdRedis([]string{"create", "other", "--memory", "0"}) }); code == 0 || creates.Load() != before {
		t.Fatalf("create --memory 0: exit %d, %d creates; want a refusal before any request", code, creates.Load()-before)
	}
}
