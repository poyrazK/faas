package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func readyFixture(t *testing.T) (*sandboxFixture, sandboxproto.Request) {
	t.Helper()
	f := newSandboxFixture(t)
	cmd := execReq("cat")
	cmd.TimeoutMillis = 60_000
	handle := startBackground(t, f, cmd)
	t.Cleanup(func() {
		_, _ = f.srv.commands.kill(sandboxproto.Request{Handle: handle})
	})
	return f, sandboxproto.Request{Op: sandboxproto.OpExecReady, Handle: handle, Ready: &api.SandboxCommandReadyRequest{Port: 3000, TimeoutMillis: 5000}}
}

func TestSandboxCommandReadyTCP(t *testing.T) {
	f, req := readyFixture(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	req.Ready.Port = ln.Addr().(*net.TCPAddr).Port
	var out api.SandboxCommandReadyResult
	f.call(t, req, nil, nil).decode(t, &out)
	if !out.Ready || out.Reason != "ready" || out.Attempts != 1 || out.LastStatus != 0 || out.Handle != req.Handle {
		t.Fatalf("TCP check %+v", out)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	req.Ready.TimeoutMillis = 300
	var timeout api.SandboxCommandReadyResult
	f.call(t, req, nil, nil).decode(t, &timeout)
	if timeout.Ready || timeout.Reason != "timeout" || timeout.Attempts < 1 || timeout.LastError != "connection_failed" || timeout.ElapsedMillis < 300 {
		t.Fatalf("closed port %+v", timeout)
	}
	f.srv.readyWaits.Store(api.SandboxReadyMaxConcurrent)
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeLimit || f.srv.readyWaits.Load() != api.SandboxReadyMaxConcurrent {
		t.Fatalf("concurrent limit: %v", r.err)
	}
	f.srv.readyWaits.Store(0)
	req.Handle = "c0000000000000000"
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("unknown handle: %v", r.err)
	}
}

func TestSandboxCommandReadyHTTP(t *testing.T) {
	f, req := readyFixture(t)
	var hits, redirects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected request %s %+v", r.Method, r.Header)
		}
		switch r.URL.RequestURI() {
		case "/health":
			if hits.Add(1) == 1 {
				w.WriteHeader(503)
			}
		case "/other":
			redirects.Add(1)
		case "/redirect":
			w.Header().Set("Location", "/other")
			w.WriteHeader(302)
		case "/custom":
			w.WriteHeader(204)
			return
		default:
			t.Errorf("unexpected path %q", r.URL.RequestURI())
		}
		_, _ = w.Write([]byte("private-content"))
	}))
	defer srv.Close()
	req.Ready.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	req.Ready.Path = "/health"
	r := f.call(t, req, nil, nil)
	var out api.SandboxCommandReadyResult
	r.decode(t, &out)
	if !out.Ready || out.Attempts != 2 || out.LastStatus != 200 || out.LastError != "" || hits.Load() != 2 || strings.Contains(string(r.raw), "private-content") {
		t.Fatalf("retry: %s", r.raw)
	}
	req.Ready.Path, req.Ready.ExpectedStatus = "/custom", 204
	f.call(t, req, nil, nil).decode(t, &out)
	if !out.Ready || out.Attempts != 1 || out.LastStatus != 204 {
		t.Fatalf("custom status %+v", out)
	}
	req.Ready.Path, req.Ready.ExpectedStatus, req.Ready.TimeoutMillis = "/redirect", 200, 450
	r = f.call(t, req, nil, nil)
	var timeout api.SandboxCommandReadyResult
	r.decode(t, &timeout)
	if timeout.Ready || timeout.Reason != "timeout" || timeout.LastStatus != 302 || timeout.LastError != "unexpected_status" ||
		redirects.Load() != 0 || strings.Contains(string(r.raw), "private-content") {
		t.Fatalf("redirect: %s, followed %d", r.raw, redirects.Load())
	}
	// Timeout leaves both the process and its output available.
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: req.Handle, Input: []byte("still alive"), CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	if result := pollUntilExit(t, f, req.Handle); string(result.Stdout) != "still alive" || !exitedZero(result.Command) {
		t.Fatalf("after timeout %+v", result)
	}
	var exited api.SandboxCommandReadyResult
	f.call(t, req, nil, nil).decode(t, &exited)
	if exited.Ready || exited.Reason != "exited" || exited.Attempts != 0 || exited.ExitCode == nil || *exited.ExitCode != 0 {
		t.Fatalf("already exited %+v", exited)
	}
}

func TestSandboxCommandReadyDisconnect(t *testing.T) {
	f, req := readyFixture(t)
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	req.Ready.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	req.Ready.Path = "/hang"
	host, guest := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.serve(t.Context(), guest)
	}()
	defer host.Close()
	client, err := sandboxproto.Start(t.Context(), host, req)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe never started")
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("guest kept waiting after host disconnected")
	}
	if f.srv.readyWaits.Load() != 0 {
		t.Fatal("disconnect leaked a wait slot")
	}
	var cmd sandboxproto.Command
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: req.Handle, CloseInput: true}, nil, nil).decode(t, &cmd)
	if out := pollUntilExit(t, f, req.Handle); !exitedZero(out.Command) {
		t.Fatalf("disconnect stopped the command %+v", out)
	}
}

func TestSandboxCommandReadyInterrupt(t *testing.T) {
	for _, reason := range []string{"exit", "cancel", "timeout"} {
		t.Run(reason, func(t *testing.T) {
			f, req := readyFixture(t)
			started := make(chan struct{}, 1)
			stopped := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started <- struct{}{}
				<-r.Context().Done()
				stopped <- struct{}{}
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req.Ready.Port = srv.Listener.Addr().(*net.TCPAddr).Port
			req.Ready.Path = "/hang"
			if reason == "timeout" {
				req.Ready.TimeoutMillis = 500
			}
			done := make(chan struct{})
			var result any
			var err error
			go func() {
				defer close(done)
				result, err = f.srv.handle(ctx, req, &sandboxproto.Call{})
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("probe never arrived")
			}
			switch reason {
			case "exit":
				f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: req.Handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
			case "cancel":
				cancel()
			}
			select {
			case <-done:
			case <-time.After(1500 * time.Millisecond):
				t.Fatal("blocked probe was not interrupted")
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("HTTP connection left open")
			}
			if f.srv.readyWaits.Load() != 0 {
				t.Fatal("wait slot leaked")
			}
			if reason == "cancel" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation: %v", err)
				}
				return
			}
			out, ok := result.(api.SandboxCommandReadyResult)
			if err != nil || !ok || out.Ready || out.Attempts != 1 {
				t.Fatalf("interruption %+v: %v", result, err)
			}
			if reason == "exit" && (out.Reason != "exited" || out.ExitCode == nil || *out.ExitCode != 0) {
				t.Fatalf("process exit %+v", out)
			}
			if reason == "timeout" && (out.Reason != "timeout" || out.LastError != "probe_timeout") {
				t.Fatalf("deadline %+v", out)
			}
		})
	}
}
