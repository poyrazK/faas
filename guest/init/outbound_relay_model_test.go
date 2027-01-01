package main

// adr: 20261224211500 — a run with checkpoints has its model calls held.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// modelRelay serves a relay in front of handler and returns its URL and a
// log of what happened, in order.
func modelRelay(t *testing.T, log func(string), handler http.HandlerFunc) string {
	t.Helper()
	host := httptest.NewServer(handler)
	t.Cleanup(host.Close)
	dial := func() (relayHostConn, error) {
		conn, err := net.Dial("tcp", host.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return conn.(*net.TCPConn), nil
	}
	relayModelCalls.Store(newModelCallRelay(dial, func(*http.Request) { log("before") }, slog.New(slog.DiscardHandler)))
	t.Cleanup(func() { relayModelCalls.Store(nil) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go serveOutboundRelay(ln, dial, slog.New(slog.DiscardHandler))
	return "http://" + ln.Addr().String()
}

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(e string) { l.mu.Lock(); l.events = append(l.events, e); l.mu.Unlock() }
func (l *eventLog) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.events, " ")
}

func TestModelCallsAreHeldAndTheRestIsNot(t *testing.T) {
	var log eventLog
	url := modelRelay(t, log.add, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		log.add("host")
		w.Header().Set("X-Seen", r.Method+" "+r.URL.RequestURI()+" "+r.Host+" "+r.Header.Get("X-Api-Key")+r.Header.Get("X-Forwarded-For"))
		_, _ = w.Write(body)
	})
	for _, tc := range []struct {
		method, path, want string
	}{
		{"POST", "/i/ab/v1/messages?beta=true;x", "before host"},
		{"POST", "/i/ab/v1/responses", "before host"},
		{"POST", "/i/ab/v1/chat/completions", "before host"},
		{"POST", "/i/ab/v1/messages/count_tokens", "host"},
		{"GET", "/i/ab/v1/responses", "host"},
		{"POST", "/mcp/messages", "host"},
	} {
		log.mu.Lock()
		log.events = nil
		log.mu.Unlock()
		req, _ := http.NewRequest(tc.method, url+tc.path, strings.NewReader("prompt"))
		req.Header.Set("X-Api-Key", "k")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if log.all() != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.method, tc.path, log.all(), tc.want)
		}
		seen := tc.method + " " + tc.path + " " + strings.TrimPrefix(url, "http://") + " k"
		if string(body) != "prompt" || res.Header.Get("X-Seen") != seen {
			t.Errorf("host saw %q, want %q; answer %q", res.Header.Get("X-Seen"), seen, body)
		}
	}
}

func TestHeldModelCallStreamsItsAnswer(t *testing.T) {
	next := make(chan struct{})
	defer close(next) // a failed test must not leave the host waiting
	url := modelRelay(t, func(string) {}, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 3 {
			_, _ = fmt.Fprintf(w, "data: %d\n", i)
			w.(http.Flusher).Flush()
			<-next
		}
	})
	res, err := http.Post(url+"/i/ab/v1/messages", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	for i := range 3 { // each line arrives before the host may write the next
		if !lines.Scan() || lines.Text() != fmt.Sprintf("data: %d", i) {
			t.Fatalf("line %d: %q %v", i, lines.Text(), lines.Err())
		}
		next <- struct{}{}
	}
}

// The answer may begin before the host has read the prompt.
func TestHeldModelCallIsAnsweredBeforeItsPromptEnds(t *testing.T) {
	url := modelRelay(t, func(string) {}, func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		_, _ = fmt.Fprintln(w, "early")
		w.(http.Flusher).Flush()
		prompt, err := io.ReadAll(r.Body)
		_, _ = fmt.Fprintln(w, string(prompt), err)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	body, prompt := io.Pipe()
	defer func() { _ = prompt.Close() }()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url+"/i/ab/v1/messages", body)
	req.ContentLength = int64(len("first second"))
	go func() { _, _ = io.WriteString(prompt, "first ") }()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	if !lines.Scan() || lines.Text() != "early" {
		t.Fatalf("first line %q %v", lines.Text(), lines.Err())
	}
	if _, err := io.WriteString(prompt, "second"); err != nil {
		t.Fatal(err)
	}
	if !lines.Scan() || lines.Text() != "first second <nil>" {
		t.Fatalf("the host read %q %v", lines.Text(), lines.Err())
	}
}
