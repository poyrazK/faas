package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// limitGuest is an app that answers "ok", or on /hang never answers.
func limitGuest(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			select {
			case <-r.Context().Done():
			case <-done:
			}
			return
		}
		_, _ = io.WriteString(w, "ok")
	})}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { close(done); _ = srv.Close() })
	return guestAddr(t, ln)
}

// Production, 2026-12-26..31: vmmd gave a VM's bridge a deadline 24 h after
// its start, and the bridge serves the VM for as long as it runs. Every app
// kept awake for longer answered 502 to each request until its VM was
// replaced. The limit counts from the request's start.
func TestBridgeServesRequestsPastItsSessionLimit(t *testing.T) {
	const limit = 300 * time.Millisecond
	for _, protocol := range []string{"h1", "h2c"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("FAAS_BRIDGE_PROTOCOL", protocol)
			bridge := newHandler("127.0.0.1", limitGuest(t), limit)
			for _, age := range []time.Duration{0, 2 * limit} {
				time.Sleep(age)
				rec := httptest.NewRecorder()
				bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
				if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
					t.Fatalf("a bridge %v older than its limit %v answered %d %q, want 200 ok", age, limit, rec.Code, rec.Body)
				}
			}
		})
	}
}

// One request still ends at the limit.
func TestBridgeEndsOneRequestAtItsSessionLimit(t *testing.T) {
	const limit = 300 * time.Millisecond
	for _, protocol := range []string{"h1", "h2c"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("FAAS_BRIDGE_PROTOCOL", protocol)
			t.Setenv("FAAS_BRIDGE_URL", "/hang") // where h1 reads the path
			bridge := newHandler("127.0.0.1", limitGuest(t), limit)
			rec := httptest.NewRecorder()
			answered := make(chan struct{})
			start := time.Now()
			go func() {
				defer close(answered)
				bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hang", nil))
			}()
			select {
			case <-answered:
			case <-time.After(10 * time.Second):
				t.Fatal("a request ran 10 s past a 300 ms limit")
			}
			if took := time.Since(start); took < limit || rec.Code < 500 {
				t.Fatalf("answered %d after %v, want a 5xx no sooner than %v", rec.Code, took, limit)
			}
		})
	}
}
