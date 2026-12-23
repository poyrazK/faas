package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// execReady owns only the wait. Disconnecting, timing out or finding a
// listener leaves the command, its input and its output streams untouched.
func (s *sandboxServer) execReady(parent context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	cmd, err := s.commands.find(req.Handle)
	if err != nil {
		return nil, err
	}
	result, err := s.waitCommandReady(parent, cmd, *req.Ready, call)
	if err != nil {
		return nil, err
	}
	return *result, nil
}

func (s *sandboxServer) waitCommandReady(parent context.Context, cmd *backgroundCommand, probe api.SandboxCommandReadyRequest, call *sandboxproto.Call) (*api.SandboxCommandReadyResult, error) {
	if s.readyWaits.Add(1) > api.SandboxReadyMaxConcurrent {
		s.readyWaits.Add(-1)
		return nil, sandboxError(sandboxproto.CodeLimit, "the session is already waiting for %d services", api.SandboxReadyMaxConcurrent)
	}
	defer s.readyWaits.Add(-1)

	check := probe.WithDefaults()
	start := time.Now()
	deadline := start.Add(time.Duration(check.TimeoutMillis) * time.Millisecond)
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	// Interrupt a blocked dial or HTTP read as soon as the command exits
	// or the caller goes away. There is no input stream for this operation.
	go func() {
		select {
		case <-cmd.exited:
			cancel()
		case <-call.Inbound():
			cancel()
		case <-ctx.Done():
		}
	}()

	out := api.SandboxCommandReadyResult{Handle: cmd.handle, Port: check.Port}
	delay := 100 * time.Millisecond
	for {
		// Read cancellation first so an exit that caused it is always visible.
		ctxErr := ctx.Err()
		// Check exit both before the first probe and before accepting success.
		select {
		case <-cmd.exited:
			code := cmd.exit.code
			out.Reason, out.ExitCode, out.Signal = "exited", &code, cmd.exit.signal
		default:
		}
		if out.Reason == "exited" {
			break
		}
		if err := parent.Err(); err != nil {
			return nil, err
		}
		if ctxErr == context.Canceled {
			return nil, context.Canceled
		}
		if !time.Now().Before(deadline) {
			out.Reason = "timeout"
			break
		}
		if out.Attempts > 0 && out.LastError == "" {
			out.Ready, out.Reason = true, "ready"
			break
		}
		out.Attempts++
		status, category := probeSandboxService(ctx, check, portDialTimeout)
		if ctx.Err() == context.Canceled {
			continue
		}
		out.LastStatus, out.LastError = status, category
		if out.LastError != "" {
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
			delay = min(2*delay, time.Second)
		}
	}
	out.ElapsedMillis = time.Since(start).Milliseconds()
	return &out, nil
}

// probeSandboxService returns only a status and a fixed diagnostic category.
// Never send response headers, bodies or transport errors back to the host.
func probeSandboxService(parent context.Context, check api.SandboxCommandReadyRequest, timeout time.Duration) (int, string) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	conn, err := dialLoopback(ctx, check.Port)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 0, "probe_timeout"
		}
		return 0, "connection_failed"
	}
	defer func() { _ = conn.Close() }()
	if check.Path == "" {
		return 0, ""
	}
	// Use only the socket we opened on loopback. A single RoundTrip has
	// no proxy, redirect handling, cookie jar or session credentials.
	transport := &http.Transport{
		DialContext:       func(context.Context, string, string) (net.Conn, error) { return conn, nil },
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
	}
	target := &url.URL{Scheme: "http", Host: conn.RemoteAddr().String(), Path: check.Path}
	request := (&http.Request{Method: http.MethodGet, URL: target, Header: make(http.Header)}).WithContext(ctx)
	resp, err := transport.RoundTrip(request)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 0, "probe_timeout"
		}
		return 0, "http_error"
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 599 {
		return 0, "http_error"
	}
	if resp.StatusCode != check.ExpectedStatus {
		return resp.StatusCode, "unexpected_status"
	}
	return resp.StatusCode, ""
}
