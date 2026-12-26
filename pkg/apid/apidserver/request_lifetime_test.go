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
	mux.HandleFunc("/idle", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/late", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(restartRequestGrace / 2):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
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
	drain := wire.NewHTTPDrain(server.Config)
	server.Listener = drain.Listener(server.Listener)
	server.Start()
	defer server.Close()

	// An idle keep-alive connection that sends its next request late in the
	// stop, and a proxy's silent preconnect that makes the drain wait its
	// whole second before Shutdown.
	keepAlive := &http.Client{Transport: &http.Transport{}}
	defer keepAlive.CloseIdleConnections()
	get := func(client *http.Client, path string) int {
		resp, err := client.Get(server.URL + path)
		if err != nil {
			return 0
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if got := get(keepAlive, "/idle"); got != http.StatusOK {
		t.Fatalf("keep-alive request answered %d, want 200", got)
	}
	preconnect, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = preconnect.Close() }()

	statuses := map[string]chan int{}
	for _, path := range []string{"/readyz", "/slow", "/stream"} {
		status := make(chan int, 1)
		statuses[path] = status
		go func() { status <- get(server.Client(), path) }()
	}
	for range statuses {
		<-started
	}

	stoppedAt := time.Now()
	stop()
	late := make(chan int, 1)
	time.AfterFunc(restartRequestGrace*3/4, func() { late <- get(keepAlive, "/late") })
	lifetime.graceFromShutdown(server.Config)
	shutdownCtx, cancel := wire.RestartDrain(stopping, 10*time.Second, lifetime.endStreams)
	defer cancel()
	if err := drain.Shutdown(shutdownCtx, server.Config); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if took := time.Since(stoppedAt); took > 4*restartRequestGrace {
		t.Fatalf("shutdown took %v; a slow request may hold it for %v past the drain's first second", took, restartRequestGrace)
	}
	if after := (<-streamEnded).Sub(stoppedAt); after >= restartRequestGrace {
		t.Errorf("the stream ended %v after the stop, want at once", after)
	}
	if got := <-statuses["/readyz"]; got != http.StatusOK {
		t.Errorf("request in flight at the restart answered %d, want 200", got)
	}
	if got := <-late; got != http.StatusOK {
		t.Errorf("request that arrived late in the stop answered %d, want 200", got)
	}
	if got := <-statuses["/slow"]; got != http.StatusServiceUnavailable {
		t.Errorf("request past the grace answered %d, want it ended (503)", got)
	}
}
