package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// A quiet gate holds a request until vmmd reopens it, then serves it; past
// the resume wait it answers a retryable 503 (P1d slice 2).
func TestCountRequestsHoldsAtAQuietGate(t *testing.T) {
	served := make(chan struct{}, 1)
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served <- struct{}{}
		_, _ = io.WriteString(w, "ok")
	})

	counters := &instancebridge.Counters{ResumeWait: 20 * time.Millisecond}
	counters.Quiesce(0)
	rec := httptest.NewRecorder()
	countRequests(next, counters).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" || !strings.Contains(rec.Body.String(), "resuming") {
		t.Fatalf("held past the resume wait: %d %q %q, want 503 with Retry-After", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	select {
	case <-served:
		t.Fatal("a refused request reached the guest")
	default:
	}

	counters = &instancebridge.Counters{ResumeWait: time.Minute}
	counters.Quiesce(0)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		countRequests(next, counters).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		done <- rec
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-served:
		t.Fatal("a quiet gate let a request reach the guest")
	default:
	}
	counters.Open()
	if rec := <-done; rec.Code != http.StatusOK {
		t.Fatalf("after reopen: %d, want 200", rec.Code)
	}
}
