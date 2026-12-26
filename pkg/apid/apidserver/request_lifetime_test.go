package apidserver

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/wire"
)

// adr: docs/adr/1736-zero-downtime-daemon-restarts.md. A plain restart of apid
// lets the requests in flight finish and ends SSE streams at once. In rc.423's
// rollout (2026-12-26) a /readyz in flight lost its database ping to the
// restart and answered 503.
func TestRestartFinishesRequestsInFlightAndEndsStreams(t *testing.T) {
	stopping, stop := context.WithCancel(t.Context())
	defer stop()
	lifetime := newRequestLifetime(stopping)
	defer lifetime.endRequests()

	started := make(chan string, 3)
	streamEnded := make(chan time.Time, 1)
	work := func(name string, takes time.Duration) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			started <- name
			select {
			case <-time.After(takes):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/readyz", work("ordinary", restartRequestGrace/4))
	mux.Handle("/slow", work("slow", time.Minute))
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		_, ctx, cancel := startSSEStream(w, r)
		defer cancel()
		started <- "stream"
		<-ctx.Done()
		streamEnded <- time.Now()
	})
	budget, err := reqbudget.NewMiddlewareConfig(reqbudget.MiddlewareConfig{Default: time.Minute, Max: time.Minute, Route: "test"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(budget.Middleware(mux))
	server.Config.BaseContext = func(net.Listener) context.Context { return lifetime.base }
	server.Start()
	defer server.Close()

	statuses := map[string]chan int{}
	for _, path := range []string{"/readyz", "/slow", "/stream"} {
		status := make(chan int, 1)
		statuses[path] = status
		go func() {
			resp, err := server.Client().Get(server.URL + path)
			if err != nil {
				status <- 0
				return
			}
			defer func() { _ = resp.Body.Close() }()
			_, _ = io.Copy(io.Discard, resp.Body)
			status <- resp.StatusCode
		}()
	}
	for range statuses {
		<-started
	}

	stoppedAt := time.Now()
	stop()
	shutdownCtx, cancel := wire.RestartDrain(stopping, 10*time.Second, lifetime.end)
	defer cancel()
	if err := server.Config.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if took := time.Since(stoppedAt); took > 3*restartRequestGrace {
		t.Fatalf("shutdown took %v; a slow request may hold it for %v at most", took, restartRequestGrace)
	}
	if after := (<-streamEnded).Sub(stoppedAt); after >= restartRequestGrace {
		t.Errorf("the stream ended %v after the stop, want at once", after)
	}
	if got := <-statuses["/readyz"]; got != http.StatusOK {
		t.Errorf("request in flight at the restart answered %d, want 200", got)
	}
	if got := <-statuses["/slow"]; got != http.StatusServiceUnavailable {
		t.Errorf("request past the grace answered %d, want it ended (503)", got)
	}
}
