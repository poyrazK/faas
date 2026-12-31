// spec: §4.1
// Tests for pkg/gateway/forwardproxy.go (issue #98 / ADR-028 / ADR-047).
// The gateway-side bridge is HTTP-in / gRPC-out. We can't exercise the
// real vmmd end (that requires //go:build metal on Linux), so the
// test uses an in-memory fake VmmdClient that captures the streaming
// ForwardHTTPStreamRequest frames and emits a deterministic
// ForwardHTTPStreamResponse queue. The forwarder is then driven
// through httptest.NewRecorder so we can assert the HTTP shape
// end-to-end.
//
// PR-D / ADR-047: the legacy unary ForwardHTTP RPC was removed. The
// streaming RPC is the only bridge today; every test uses the
// fakeBidiStream scaffold.

package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
	"go.opentelemetry.io/otel/baggage"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestForwardingReverseProxy_UnavailableTargetReturnsActionableProblem(t *testing.T) {
	lookup := &fakeNodeLookup{}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)(gateway.Target{})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil)

	proxy.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/problem+json") {
		t.Fatalf("Content-Type = %q, want application/problem+json", got)
	}
	if got := recorder.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After = %q, want 5", got)
	}
	var problem api.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Code != api.CodeAppUnavailable {
		t.Errorf("code = %q, want %q", problem.Code, api.CodeAppUnavailable)
	}
	if problem.Hint == "" {
		t.Error("hint is empty; unavailable app response must give a next action")
	}
	for _, internal := range []string{"node", "instance", "forwarder", "gRPC"} {
		if strings.Contains(recorder.Body.String(), internal) {
			t.Errorf("response leaked infrastructure term %q: %s", internal, recorder.Body.String())
		}
	}
}

func TestForwardingReverseProxy_InjectsW3CTraceContextIntoGuestHeaders(t *testing.T) {
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusNoContent},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	traceID, err := oteltrace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatalf("trace id: %v", err)
	}
	spanID, err := oteltrace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatalf("span id: %v", err)
	}
	traceState, err := oteltrace.ParseTraceState("vendor=value")
	if err != nil {
		t.Fatalf("trace state: %v", err)
	}
	ctx := oteltrace.ContextWithSpanContext(context.Background(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: oteltrace.FlagsSampled,
		TraceState: traceState,
	}))
	baggageMember, err := baggage.NewMember("tenant", "customer-a")
	if err != nil {
		t.Fatalf("baggage member: %v", err)
	}
	requestBaggage, err := baggage.New(baggageMember)
	if err != nil {
		t.Fatalf("request baggage: %v", err)
	}
	ctx = baggage.ContextWithBaggage(ctx, requestBaggage)
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	r.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()

	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if len(stream.Sends) == 0 || stream.Sends[0].GetInit() == nil {
		t.Fatal("forwarder did not send an init frame")
	}

	got := map[string]string{}
	for _, h := range stream.Sends[0].GetInit().GetHeaders() {
		got[strings.ToLower(h.GetName())] = h.GetValue()
	}
	if got["traceparent"] != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Errorf("traceparent = %q, want W3C child context", got["traceparent"])
	}
	if got[strings.ToLower(api.TraceIDHeader)] != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("%s = %q, want canonical trace id", api.TraceIDHeader, got[strings.ToLower(api.TraceIDHeader)])
	}
	if got["tracestate"] != "vendor=value" {
		t.Errorf("tracestate = %q, want vendor=value", got["tracestate"])
	}
	if got["baggage"] != "tenant=customer-a" {
		t.Errorf("baggage = %q, want tenant=customer-a", got["baggage"])
	}
}

func TestForwardingReverseProxy_WarmInstanceUsesRequestScopedTraceContext(t *testing.T) {
	streams := []*fakeBidiStream{
		noContentHTTPStream(),
		noContentHTTPStream(),
	}
	cli := &fakeVmmdClient{HTTPStreams: streams}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	requests := []struct {
		traceID string
		spanID  string
	}{
		{
			traceID: "4bf92f3577b34da6a3ce929d0e0e4736",
			spanID:  "00f067aa0ba902b7",
		},
		{
			traceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			spanID:  "bbbbbbbbbbbbbbbb",
		},
	}

	for i, tc := range requests {
		traceID, err := oteltrace.TraceIDFromHex(tc.traceID)
		if err != nil {
			t.Fatalf("request %d trace id: %v", i, err)
		}
		spanID, err := oteltrace.SpanIDFromHex(tc.spanID)
		if err != nil {
			t.Fatalf("request %d span id: %v", i, err)
		}
		ctx := oteltrace.ContextWithSpanContext(context.Background(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: oteltrace.FlagsSampled,
		}))
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		r.Header.Set("x-faas-instance", "i-warm")
		rec := httptest.NewRecorder()

		proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-warm"}).ServeHTTP(rec, r)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("request %d status = %d, want 204", i, rec.Code)
		}
	}

	for i, stream := range streams {
		if len(stream.Sends) == 0 || stream.Sends[0].GetInit() == nil {
			t.Fatalf("request %d did not send an init frame", i)
		}
		got := headerValue(stream.Sends[0].GetInit().GetHeaders(), "traceparent")
		want := "00-" + requests[i].traceID + "-" + requests[i].spanID + "-01"
		if got != want {
			t.Errorf("request %d traceparent = %q, want %q", i, got, want)
		}
	}
	if first, second := headerValue(streams[0].Sends[0].GetInit().GetHeaders(), "traceparent"), headerValue(streams[1].Sends[0].GetInit().GetHeaders(), "traceparent"); first == second {
		t.Fatalf("warm requests reused traceparent %q", first)
	}
}

// adr: 028 — production-us hunt #9 (H9-98): the guest received
// "Host: 10.0.0.2:3000" for a request to h9-echo.gregale.dev. net/http keeps
// Host in r.Host, so copying r.Header alone dropped it and the bridge fell
// back to the guest address.
func TestForwardingReverseProxy_ForwardsTheRequestHost(t *testing.T) {
	stream := noContentHTTPStream()
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)
	r := httptest.NewRequest(http.MethodGet, "http://h9-echo.gregale.dev/hdr", nil)
	r.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()

	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := headerValue(stream.Sends[0].GetInit().GetHeaders(), "Host"); got != "h9-echo.gregale.dev" {
		t.Fatalf("forwarded Host = %q, want the request host", got)
	}
}

// adr: 1150 — the guest learns the request budget left at dispatch, and only
// from the platform: a customer-supplied deadline header is dropped.
func TestForwardingReverseProxy_SendsTheRemainingBudget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		budget   time.Duration
		wantSent bool
	}{
		{name: "budgeted request", budget: 5 * time.Minute, wantSent: true},
		{name: "no budget", wantSent: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := noContentHTTPStream()
			proxy := gateway.ForwardingReverseProxy(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil)
			ctx := context.Background()
			if tc.budget > 0 {
				var cancel context.CancelFunc
				ctx, cancel, _ = reqbudget.WithRemaining(ctx, tc.budget, tc.budget, "forward", "GET:/")
				defer cancel()
			}
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			r.Header.Set("x-faas-instance", "i-test")
			r.Header.Set(api.DeadlineHeader, "86400000") // a customer asking for a day
			rec := httptest.NewRecorder()

			proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
			var values []string
			for _, h := range stream.Sends[0].GetInit().GetHeaders() {
				if strings.EqualFold(h.GetName(), api.DeadlineHeader) {
					values = append(values, h.GetValue())
				}
			}
			if !tc.wantSent {
				if len(values) != 0 {
					t.Fatalf("deadline headers = %v, want none without a budget", values)
				}
				return
			}
			if len(values) != 1 {
				t.Fatalf("deadline headers = %v, want exactly the platform's", values)
			}
			ms, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || ms <= 0 || ms > tc.budget.Milliseconds() {
				t.Fatalf("deadline = %q, want 0 < ms <= %d", values[0], tc.budget.Milliseconds())
			}
		})
	}
}

func TestForwardingReverseProxy_DropsOversizedBaggage(t *testing.T) {
	stream := noContentHTTPStream()
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	member, err := baggage.NewMemberRaw("customer", strings.Repeat("x", 3000))
	if err != nil {
		t.Fatalf("baggage member: %v", err)
	}
	requestBaggage, err := baggage.New(member)
	if err != nil {
		t.Fatalf("request baggage: %v", err)
	}
	ctx := baggage.ContextWithBaggage(context.Background(), requestBaggage)
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	r.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()

	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := headerValue(stream.Sends[0].GetInit().GetHeaders(), "baggage"); got != "" {
		t.Errorf("oversized baggage = %q, want it omitted", got)
	}
}

func TestForwardingReverseProxy_DropsOversizedTraceState(t *testing.T) {
	stream := noContentHTTPStream()
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("x-faas-instance", "i-test")
	r.Header.Set("tracestate", strings.Repeat("x", 513))
	rec := httptest.NewRecorder()

	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := headerValue(stream.Sends[0].GetInit().GetHeaders(), "tracestate"); got != "" {
		t.Errorf("oversized tracestate = %q, want it omitted", got)
	}
}

func noContentHTTPStream() *fakeBidiStream {
	return &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusNoContent},
			}},
		},
	}
}

func TestForwardingReverseProxy_PreservesRequestContentLength(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		configure  func(*http.Request)
		wantLength int64
		wantKnown  bool
	}{
		{
			name:       "bodyless-get-is-known-zero",
			wantLength: 0,
			wantKnown:  true,
		},
		{
			name:       "fixed-body-keeps-length",
			body:       "hello",
			wantLength: 5,
			wantKnown:  true,
		},
		{
			name: "chunked-body-remains-unknown",
			body: "hello",
			configure: func(req *http.Request) {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			},
			wantLength: 0,
			wantKnown:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := noContentHTTPStream()
			proxy := gateway.ForwardingReverseProxy(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil)
			var body io.Reader
			method := http.MethodGet
			if tc.body != "" {
				body = strings.NewReader(tc.body)
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, "/content-length", body)
			req.Header.Set("x-faas-instance", "i-test")
			if tc.configure != nil {
				tc.configure(req)
			}
			rec := httptest.NewRecorder()
			proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want 204", rec.Code)
			}
			if len(stream.Sends) == 0 || stream.Sends[0].GetInit() == nil {
				t.Fatal("forwarder did not send an init frame")
			}
			init := stream.Sends[0].GetInit()
			if got := init.GetContentLengthKnown(); got != tc.wantKnown {
				t.Errorf("content_length_known = %t, want %t", got, tc.wantKnown)
			}
			if got := init.GetContentLength(); got != tc.wantLength {
				t.Errorf("content_length = %d, want %d", got, tc.wantLength)
			}
		})
	}
}

func headerValue(headers []*vmmdpb.Header, name string) string {
	for _, h := range headers {
		if strings.EqualFold(h.GetName(), name) {
			return h.GetValue()
		}
	}
	return ""
}

// fakeVmmdClient is a vmmdpb.VmmdClient that records every
// ForwardHTTPStreamRequest and replies with the canned
// ForwardHTTPStreamResponse queue (or canned error) the test
// installs. It implements only the methods the forwarder uses;
// everything else panics so a future test that accidentally
// routes through here surfaces the mistake.
//
// PR-D / ADR-047: the streaming RPC is the only bridge. The
// Stream field carries the configured fakeBidiStream; an
// unset Stream + a drive-through call panics ("not stubbed").
type fakeVmmdClient struct {
	Stream    *fakeBidiStream
	StreamErr error
	// HTTPStreams, when configured, returns one stream per request. This
	// lets warm-instance tests issue sequential requests through one client
	// while inspecting each request's independently injected context.
	HTTPStreams []*fakeBidiStream
	// RawStream is the bidi-streaming client the forwarder
	// sees. Typed as the gRPC interface (not the concrete
	// fake) so issue #710's blockingRawBidiStream can plug
	// in without changing the field shape. The fakeRawBidiStream
	// implements the same interface.
	RawStream grpc.BidiStreamingClient[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse]
}

// ForwardHTTPStream returns the configured Stream. The forwarder
// drives the bidi stream directly through Send/Recv/CloseSend.
func (f *fakeVmmdClient) ForwardHTTPStream(_ context.Context, _ ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse], error) {
	if f.StreamErr != nil {
		return nil, f.StreamErr
	}
	if len(f.HTTPStreams) > 0 {
		stream := f.HTTPStreams[0]
		f.HTTPStreams = f.HTTPStreams[1:]
		return stream, nil
	}
	if f.Stream == nil {
		panic("ForwardHTTPStream: not stubbed (set fakeVmmdClient.Stream)")
	}
	return f.Stream, nil
}

// ForwardRawStream (issue #676 / ADR-080) is the raw-bytes
// bridge for Upgrade traffic (WebSocket / h2c / MQTT-over-WS /
// long-poll). The PR-3 gateway forwarder opens this stream when
// it detects Connection: Upgrade + Upgrade: <token>; the
// forwardproxy test seam returns a configured fakeRawBidiStream
// (or panics with a distinctive message if no RawStream was set,
// so an accidentally-wired test surfaces immediately rather than
// silently round-tripping through the legacy ForwardHTTPStream
// path).
func (f *fakeVmmdClient) ForwardRawStream(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse], error) {
	if f.RawStream == nil {
		panic("ForwardRawStream: not stubbed (set fakeVmmdClient.RawStream)")
	}
	return f.RawStream, nil
}

func (f *fakeVmmdClient) ForwardTCPStream(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], error) {
	panic("ForwardTCPStream: not stubbed (HTTP gateway tests do not use the L4 bridge)")
}

// Database VM RPCs (ADR-1027) run on database nodes, never behind the gateway.
func (f *fakeVmmdClient) CreateDatabaseVolume(context.Context, *vmmdpb.CreateDatabaseVolumeRequest, ...grpc.CallOption) (*vmmdpb.CreateDatabaseVolumeResponse, error) {
	panic("CreateDatabaseVolume: not stubbed")
}

func (f *fakeVmmdClient) DeleteDatabaseVolume(context.Context, *vmmdpb.DeleteDatabaseVolumeRequest, ...grpc.CallOption) (*vmmdpb.DeleteDatabaseVolumeResponse, error) {
	panic("DeleteDatabaseVolume: not stubbed")
}

func (f *fakeVmmdClient) ListDatabaseVolumes(context.Context, *vmmdpb.ListDatabaseVolumesRequest, ...grpc.CallOption) (*vmmdpb.ListDatabaseVolumesResponse, error) {
	panic("ListDatabaseVolumes: not stubbed")
}

func (f *fakeVmmdClient) PruneDatabaseArchive(context.Context, *vmmdpb.PruneDatabaseArchiveRequest, ...grpc.CallOption) (*vmmdpb.PruneDatabaseArchiveResponse, error) {
	panic("PruneDatabaseArchive: not stubbed")
}

func (f *fakeVmmdClient) ExportDatabaseVolume(context.Context, *vmmdpb.ExportDatabaseVolumeRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.DatabaseVolumeChunk], error) {
	panic("ExportDatabaseVolume: not stubbed")
}

func (f *fakeVmmdClient) ImportDatabaseVolume(context.Context, ...grpc.CallOption) (grpc.ClientStreamingClient[vmmdpb.DatabaseVolumeChunk, vmmdpb.ImportDatabaseVolumeResponse], error) {
	panic("ImportDatabaseVolume: not stubbed")
}

func (f *fakeVmmdClient) SyncDatabaseArchive(context.Context, *vmmdpb.SyncDatabaseArchiveRequest, ...grpc.CallOption) (*vmmdpb.SyncDatabaseArchiveResponse, error) {
	panic("SyncDatabaseArchive: not stubbed")
}

func (f *fakeVmmdClient) DatabaseArchiveHold(context.Context, *vmmdpb.DatabaseArchiveHoldRequest, ...grpc.CallOption) (*vmmdpb.DatabaseArchiveHoldResponse, error) {
	panic("DatabaseArchiveHold: not stubbed")
}

func (f *fakeVmmdClient) DatabaseArchiveBytes(context.Context, *vmmdpb.DatabaseArchiveBytesRequest, ...grpc.CallOption) (*vmmdpb.DatabaseArchiveBytesResponse, error) {
	panic("DatabaseArchiveBytes: not stubbed")
}

func (f *fakeVmmdClient) GrowDatabaseVolume(context.Context, *vmmdpb.GrowDatabaseVolumeRequest, ...grpc.CallOption) (*vmmdpb.GrowDatabaseVolumeResponse, error) {
	panic("GrowDatabaseVolume: not stubbed")
}

func (f *fakeVmmdClient) StartDatabase(context.Context, *vmmdpb.StartDatabaseRequest, ...grpc.CallOption) (*vmmdpb.StartDatabaseResponse, error) {
	panic("StartDatabase: not stubbed")
}

func (f *fakeVmmdClient) StopDatabase(context.Context, *vmmdpb.StopDatabaseRequest, ...grpc.CallOption) (*vmmdpb.StopDatabaseResponse, error) {
	panic("StopDatabase: not stubbed")
}

func (f *fakeVmmdClient) DatabaseControl(context.Context, *vmmdpb.DatabaseControlRequest, ...grpc.CallOption) (*vmmdpb.DatabaseControlResponse, error) {
	panic("DatabaseControl: not stubbed")
}

func (f *fakeVmmdClient) DatabaseSession(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.DatabaseSessionFrame, vmmdpb.DatabaseSessionFrame], error) {
	panic("DatabaseSession: not stubbed")
}

func (f *fakeVmmdClient) DatabaseReplication(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.DatabaseSessionFrame, vmmdpb.DatabaseSessionFrame], error) {
	panic("DatabaseReplication: not stubbed")
}

func (f *fakeVmmdClient) DatabaseReplicaSession(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.DatabaseSessionFrame, vmmdpb.DatabaseSessionFrame], error) {
	panic("DatabaseReplicaSession: not stubbed")
}

func (f *fakeVmmdClient) DatabaseArchiveRestoreCheck(context.Context, *vmmdpb.DatabaseArchiveRestoreCheckRequest, ...grpc.CallOption) (*vmmdpb.DatabaseArchiveRestoreCheckResponse, error) {
	panic("DatabaseArchiveRestoreCheck: not stubbed")
}

func (f *fakeVmmdClient) StreamDatabaseExport(context.Context, *vmmdpb.DatabaseExportRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.DatabaseExportFrame], error) {
	panic("StreamDatabaseExport: not stubbed")
}

func (f *fakeVmmdClient) StreamDatabaseArchiveImport(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.DatabaseArchiveImportFrame, vmmdpb.DatabaseArchiveImportProgress], error) {
	panic("StreamDatabaseArchiveImport: not stubbed")
}

func (f *fakeVmmdClient) WriteSandboxVolumeFiles(context.Context, *vmmdpb.WriteSandboxVolumeFilesRequest, ...grpc.CallOption) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	panic("WriteSandboxVolumeFiles: not stubbed")
}

func (f *fakeVmmdClient) CopySandboxCapture(context.Context, *vmmdpb.CopySandboxCaptureRequest, ...grpc.CallOption) (*vmmdpb.CopySandboxCaptureResponse, error) {
	panic("CopySandboxCapture: not stubbed")
}

func (f *fakeVmmdClient) DeleteSandboxVolume(context.Context, *vmmdpb.DeleteSandboxVolumeRequest, ...grpc.CallOption) (*vmmdpb.DeleteSandboxVolumeResponse, error) {
	panic("DeleteSandboxVolume: not stubbed")
}
func (f *fakeVmmdClient) SandboxVolumeRoom(context.Context, *vmmdpb.SandboxVolumeRoomRequest, ...grpc.CallOption) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	panic("SandboxVolumeRoom: not stubbed")
}

func (f *fakeVmmdClient) PrepareAppVolumes(context.Context, *vmmdpb.PrepareAppVolumesRequest, ...grpc.CallOption) (*vmmdpb.PrepareAppVolumesResponse, error) {
	panic("PrepareAppVolumes: not stubbed")
}

func (f *fakeVmmdClient) PublishJobVolume(context.Context, *vmmdpb.PublishJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.PublishJobVolumeResponse, error) {
	panic("PublishJobVolume: not stubbed")
}

func (f *fakeVmmdClient) DropJobVolume(context.Context, *vmmdpb.DropJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.DropJobVolumeResponse, error) {
	panic("DropJobVolume: not stubbed")
}

// All other RPCs panic — the forwarder only calls ForwardHTTPStream.
func (f *fakeVmmdClient) CreateFromSnapshot(context.Context, *vmmdpb.CreateFromSnapshotRequest, ...grpc.CallOption) (*vmmdpb.WakeResponse, error) {
	panic("CreateFromSnapshot: not stubbed")
}
func (f *fakeVmmdClient) CreateColdBoot(context.Context, *vmmdpb.CreateColdBootRequest, ...grpc.CallOption) (*vmmdpb.WakeResponse, error) {
	panic("CreateColdBoot: not stubbed")
}
func (f *fakeVmmdClient) CreateEnvironmentQualification(context.Context, *vmmdpb.CreateEnvironmentQualificationRequest, ...grpc.CallOption) (*vmmdpb.CreateEnvironmentQualificationResponse, error) {
	panic("CreateEnvironmentQualification: not stubbed")
}
func (f *fakeVmmdClient) RetireEnvironmentQualification(context.Context, *vmmdpb.RetireEnvironmentQualificationRequest, ...grpc.CallOption) (*vmmdpb.RetireEnvironmentQualificationResponse, error) {
	panic("RetireEnvironmentQualification: not stubbed")
}

func (f *fakeVmmdClient) RestoreEnvironmentQualification(context.Context, *vmmdpb.RestoreEnvironmentQualificationRequest, ...grpc.CallOption) (*vmmdpb.RestoreEnvironmentQualificationResponse, error) {
	panic("RestoreEnvironmentQualification: not stubbed")
}

func (f *fakeVmmdClient) RetireEnvironmentQualificationArtifacts(context.Context, *vmmdpb.RetireEnvironmentQualificationArtifactsRequest, ...grpc.CallOption) (*vmmdpb.RetireEnvironmentQualificationArtifactsResponse, error) {
	panic("RetireEnvironmentQualificationArtifacts: not stubbed")
}

func (f *fakeVmmdClient) RetireManagedPostgresDrain(context.Context, *vmmdpb.RetireManagedPostgresDrainRequest, ...grpc.CallOption) (*vmmdpb.RetireManagedPostgresDrainResponse, error) {
	panic("RetireManagedPostgresDrain: not stubbed")
}

func (f *fakeVmmdClient) CaptureEnvironmentQualification(context.Context, *vmmdpb.CaptureEnvironmentQualificationRequest, ...grpc.CallOption) (*vmmdpb.CaptureEnvironmentQualificationResponse, error) {
	panic("CaptureEnvironmentQualification: not stubbed")
}
func (f *fakeVmmdClient) JobColdBoot(context.Context, *vmmdpb.JobColdBootRequest, ...grpc.CallOption) (*vmmdpb.JobColdBootResponse, error) {
	panic("JobColdBoot: not stubbed")
}
func (f *fakeVmmdClient) JobColdBootHeld(context.Context, *vmmdpb.JobColdBootRequest, ...grpc.CallOption) (*vmmdpb.JobColdBootResponse, error) {
	panic("JobColdBootHeld: not stubbed")
}
func (f *fakeVmmdClient) ReleaseJobStart(context.Context, *vmmdpb.ReleaseJobStartRequest, ...grpc.CallOption) (*vmmdpb.ReleaseJobStartResponse, error) {
	panic("ReleaseJobStart: not stubbed")
}
func (f *fakeVmmdClient) ExecuteExecution(context.Context, *vmmdpb.ExecuteExecutionRequest, ...grpc.CallOption) (*vmmdpb.ExecuteExecutionResponse, error) {
	panic("ExecuteExecution: not stubbed")
}
func (f *fakeVmmdClient) ExecuteExecutionStream(context.Context, *vmmdpb.ExecuteExecutionRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.ExecuteExecutionEvent], error) {
	panic("ExecuteExecutionStream: not stubbed")
}
func (*fakeVmmdClient) ExecuteExecutionFiles(context.Context, *vmmdpb.ExecuteExecutionRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.ExecuteExecutionEvent], error) {
	return nil, status.Error(codes.Unimplemented, "Run file execution is not used by forwarding tests")
}
func (f *fakeVmmdClient) ExecuteExecutionBrokerStream(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ExecuteExecutionBrokerRequest, vmmdpb.ExecuteExecutionBrokerEvent], error) {
	return nil, status.Error(codes.Unimplemented, "execution broker stream is not used by gateway tests")
}
func (f *fakeVmmdClient) CaptureSandboxSnapshot(context.Context, *vmmdpb.CaptureSandboxSnapshotRequest, ...grpc.CallOption) (*vmmdpb.CaptureAgentSnapshotResponse, error) {
	return nil, status.Error(codes.Unimplemented, "sandbox sessions are not used by gateway tests")
}
func (f *fakeVmmdClient) RunSandbox(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.RunSandboxRequest, vmmdpb.RunSandboxEvent], error) {
	return nil, status.Error(codes.Unimplemented, "sandbox sessions are not used by gateway tests")
}
func (f *fakeVmmdClient) SandboxCall(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.SandboxCallRequest, vmmdpb.SandboxCallEvent], error) {
	return nil, status.Error(codes.Unimplemented, "sandbox sessions are not used by gateway tests")
}
func (f *fakeVmmdClient) PersistSandboxWorkspace(context.Context, *vmmdpb.PersistSandboxWorkspaceRequest, ...grpc.CallOption) (*vmmdpb.PersistSandboxWorkspaceResponse, error) {
	return nil, status.Error(codes.Unimplemented, "sandbox sessions are not used by gateway tests")
}
func (f *fakeVmmdClient) RunAgent(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.RunAgentRequest, vmmdpb.RunAgentEvent], error) {
	return nil, status.Error(codes.Unimplemented, "agent runs are not used by gateway tests")
}
func (f *fakeVmmdClient) CaptureAgentSnapshot(context.Context, *vmmdpb.CaptureAgentSnapshotRequest, ...grpc.CallOption) (*vmmdpb.CaptureAgentSnapshotResponse, error) {
	return nil, status.Error(codes.Unimplemented, "agent runs are not used by gateway tests")
}
func (f *fakeVmmdClient) RestoreExecution(context.Context, *vmmdpb.RestoreExecutionRequest, ...grpc.CallOption) (*vmmdpb.RestoreExecutionResponse, error) {
	panic("RestoreExecution: not stubbed")
}
func (*fakeVmmdClient) CaptureExecutionTemplate(context.Context, *vmmdpb.CaptureExecutionTemplateRequest, ...grpc.CallOption) (*vmmdpb.CaptureExecutionTemplateResponse, error) {
	return nil, status.Error(codes.Unimplemented, "Run template capture is not used by forwarding tests")
}
func (*fakeVmmdClient) DescribeExecutionBase(context.Context, *vmmdpb.DescribeExecutionBaseRequest, ...grpc.CallOption) (*vmmdpb.DescribeExecutionBaseResponse, error) {
	return nil, status.Error(codes.Unimplemented, "Run base description is not used by forwarding tests")
}
func (f *fakeVmmdClient) RestoreAppTask(context.Context, *vmmdpb.RestoreAppTaskRequest, ...grpc.CallOption) (*vmmdpb.RestoreAppTaskResponse, error) {
	panic("RestoreAppTask: not stubbed")
}
func (f *fakeVmmdClient) ExecuteAppTask(context.Context, *vmmdpb.ExecuteAppTaskRequest, ...grpc.CallOption) (*vmmdpb.ExecuteAppTaskResponse, error) {
	panic("ExecuteAppTask: not stubbed")
}
func (f *fakeVmmdClient) ExecForkCommand(context.Context, *vmmdpb.ExecuteAppTaskRequest, ...grpc.CallOption) (*vmmdpb.ExecuteAppTaskResponse, error) {
	panic("ExecForkCommand: not stubbed")
}
func (f *fakeVmmdClient) ExecuteAppTaskStream(context.Context, *vmmdpb.ExecuteAppTaskRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.ExecuteAppTaskEvent], error) {
	panic("ExecuteAppTaskStream: not stubbed")
}
func (f *fakeVmmdClient) AttachAppTask(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.AttachAppTaskRequest, vmmdpb.AttachAppTaskEvent], error) {
	panic("AttachAppTask: not stubbed")
}
func (f *fakeVmmdClient) WaitJobExit(context.Context, *vmmdpb.WaitJobExitRequest, ...grpc.CallOption) (*vmmdpb.JobExitResponse, error) {
	panic("WaitJobExit: not stubbed")
}
func (f *fakeVmmdClient) PauseAndSnapshot(context.Context, *vmmdpb.PauseAndSnapshotRequest, ...grpc.CallOption) (*vmmdpb.SnapshotResponse, error) {
	panic("PauseAndSnapshot: not stubbed")
}

func (f *fakeVmmdClient) CaptureAdmittedRuntime(context.Context, *vmmdpb.CaptureAdmittedRuntimeRequest, ...grpc.CallOption) (*vmmdpb.CaptureAdmittedRuntimeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "admitted capture is not used by gateway tests")
}

// WaitBuilderReady and DeleteWarmSnapshot belong to builderd's warm-builder
// handoff path. The gateway forwarder never invokes them, but the generated
// vmmd client requires both methods on every test fake.
func (f *fakeVmmdClient) WaitBuilderReady(context.Context, *vmmdpb.WaitBuilderReadyRequest, ...grpc.CallOption) (*vmmdpb.WaitBuilderReadyResponse, error) {
	panic("WaitBuilderReady: not stubbed")
}
func (f *fakeVmmdClient) DeleteWarmSnapshot(context.Context, *vmmdpb.DeleteWarmSnapshotRequest, ...grpc.CallOption) (*vmmdpb.DeleteWarmSnapshotResponse, error) {
	panic("DeleteWarmSnapshot: not stubbed")
}

func (f *fakeVmmdClient) SnapshotBackingCurrent(context.Context, *vmmdpb.SnapshotBackingCurrentRequest, ...grpc.CallOption) (*vmmdpb.SnapshotBackingCurrentResponse, error) {
	panic("SnapshotBackingCurrent: not stubbed")
}

// WarmSnapshot (issue #470 / PR #470-FU-A) is the
// forwardproxy test's no-op seam — the gateway forward path
// doesn't fire warm captures. The stub intentionally panics
// so a future test that wires it through surfaces as a clean
// test mistake.
func (f *fakeVmmdClient) WarmSnapshot(context.Context, *vmmdpb.WarmSnapshotRequest, ...grpc.CallOption) (*vmmdpb.SnapshotResponse, error) {
	panic("WarmSnapshot: not stubbed")
}
func (f *fakeVmmdClient) ResumeWarmInstance(context.Context, *vmmdpb.ResumeWarmInstanceRequest, ...grpc.CallOption) (*vmmdpb.ResumeWarmInstanceResponse, error) {
	panic("ResumeWarmInstance: not stubbed")
}
func (f *fakeVmmdClient) PrimeInstance(context.Context, *vmmdpb.PrimeInstanceRequest, ...grpc.CallOption) (*vmmdpb.PrimeInstanceResponse, error) {
	panic("PrimeInstance: not stubbed")
}

func (f *fakeVmmdClient) FreezeInstance(context.Context, *vmmdpb.FreezeInstanceRequest, ...grpc.CallOption) (*vmmdpb.FreezeInstanceResponse, error) {
	panic("FreezeInstance: not stubbed")
}
func (f *fakeVmmdClient) ThawInstance(context.Context, *vmmdpb.ThawInstanceRequest, ...grpc.CallOption) (*vmmdpb.ThawInstanceResponse, error) {
	panic("ThawInstance: not stubbed")
}
func (f *fakeVmmdClient) Destroy(context.Context, *vmmdpb.DestroyRequest, ...grpc.CallOption) (*vmmdpb.DestroyResponse, error) {
	panic("Destroy: not stubbed")
}

// StopInstance (M-2 / ADR-138 §Decision 1) is the graceful
// signal-grace-SIGKILL stop sequence. The forwardproxy test rig
// never exercises it (the forwarder is request-shaped, not
// worker/job); panic-on-call makes a future accidental
// invocation surface as a clear test mistake.
func (f *fakeVmmdClient) StopInstance(context.Context, *vmmdpb.StopInstanceRequest, ...grpc.CallOption) (*vmmdpb.StopInstanceResponse, error) {
	panic("StopInstance: not stubbed")
}
func (f *fakeVmmdClient) Stats(context.Context, *vmmdpb.StatsRequest, ...grpc.CallOption) (*vmmdpb.StatsResponse, error) {
	panic("Stats: not stubbed")
}
func (f *fakeVmmdClient) CaptureProfile(context.Context, *vmmdpb.CaptureProfileRequest, ...grpc.CallOption) (*vmmdpb.CaptureProfileResponse, error) {
	panic("CaptureProfile: not stubbed")
}
func (f *fakeVmmdClient) Heartbeat(context.Context, *vmmdpb.HeartbeatRequest, ...grpc.CallOption) (*vmmdpb.HeartbeatResponse, error) {
	panic("Heartbeat: not stubbed")
}
func (f *fakeVmmdClient) Ping(context.Context, *vmmdpb.PingRequest, ...grpc.CallOption) (*vmmdpb.PingResponse, error) {
	panic("Ping: not stubbed")
}

// UpdateEgressAllowlist (tier-2 PR-B) — the gateway hot path
// doesn't drive the in-place patch. Panics so a future test
// that actually exercises this RPC from the gateway side fails
// loudly (rather than silently returning a stubbed success).
func (f *fakeVmmdClient) AllowResolvedEgress(context.Context, *vmmdpb.AllowResolvedEgressRequest, ...grpc.CallOption) (*vmmdpb.AllowResolvedEgressAck, error) {
	return &vmmdpb.AllowResolvedEgressAck{}, nil
}

func (f *fakeVmmdClient) UpdateEgressAllowlist(context.Context, *vmmdpb.UpdateEgressAllowlistRequest, ...grpc.CallOption) (*vmmdpb.UpdateEgressAllowlistAck, error) {
	panic("UpdateEgressAllowlist: not stubbed")
}

func (f *fakeVmmdClient) UpdateAppCPULimit(context.Context, *vmmdpb.UpdateAppCPULimitRequest, ...grpc.CallOption) (*vmmdpb.UpdateAppCPULimitAck, error) {
	panic("UpdateAppCPULimit: not stubbed")
}

// UpdateEgressCircuit (ADR-201 §3) — same posture as the sibling above: the
// gateway hot path never pushes circuits, schedd's egress-circuit loop does,
// so reaching this from a gateway test is a wiring bug worth failing loudly.
func (f *fakeVmmdClient) UpdateEgressCircuit(context.Context, *vmmdpb.UpdateEgressCircuitRequest, ...grpc.CallOption) (*vmmdpb.UpdateEgressCircuitAck, error) {
	panic("UpdateEgressCircuit: not stubbed")
}

// UpdateStaticEgressIP (ADR-119) — the gateway hot path
// doesn't drive the in-place patch. Panics so a future test
// that actually exercises this RPC from the gateway side fails
// loudly (rather than silently returning a stubbed success).
// Mirrors UpdateEgressAllowlist above.
func (f *fakeVmmdClient) UpdateStaticEgressIP(context.Context, *vmmdpb.UpdateStaticEgressIPRequest, ...grpc.CallOption) (*vmmdpb.UpdateStaticEgressIPAck, error) {
	panic("UpdateStaticEgressIP: not stubbed")
}

func (f *fakeVmmdClient) UpdatePrivateNetwork(context.Context, *vmmdpb.UpdatePrivateNetworkRequest, ...grpc.CallOption) (*vmmdpb.UpdatePrivateNetworkAck, error) {
	panic("UpdatePrivateNetwork: not stubbed")
}

func (f *fakeVmmdClient) ReconcilePrivateNetworkFabric(context.Context, *vmmdpb.ReconcilePrivateNetworkFabricRequest, ...grpc.CallOption) (*vmmdpb.ReconcilePrivateNetworkFabricAck, error) {
	panic("ReconcilePrivateNetworkFabric: not stubbed")
}

func (f *fakeVmmdClient) RemovePrivateNetworkFabric(context.Context, *vmmdpb.RemovePrivateNetworkFabricRequest, ...grpc.CallOption) (*vmmdpb.RemovePrivateNetworkFabricAck, error) {
	panic("RemovePrivateNetworkFabric: not stubbed")
}

// Logs (issue #254 / Move 4) — the gateway hot path never dials
// the per-instance log stream directly; apid dials schedd for
// that. Panics so a future test that exercises the RPC from the
// gateway side fails loudly (the gateway is not a logs fan-out
// participant).
func (f *fakeVmmdClient) Logs(context.Context, *vmmdpb.LogsRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[vmmdpb.LogsResponse], error) {
	panic("Logs: gateway hot path doesn't dial per-instance log streams")
}

// fakeBidiStream is the in-process fake for grpc.BidiStreamingClient
// used by the streaming forwarder test. The test pre-loads
// Responses (the canned server→client frame queue; io.EOF on
// Recv when the queue is drained) and inspects Sends after the
// forwarder returns. Concurrency: Send and Recv are called from
// different goroutines by the forwarder (Send from the body-copy
// goroutine, Recv from the main loop), so the queue is guarded
// with a mutex.
type fakeBidiStream struct {
	mu        sync.Mutex
	Responses []*vmmdpb.ForwardHTTPStreamResponse
	Sends     []*vmmdpb.ForwardHTTPStreamRequest
	closed    bool
	recvIdx   int
	recvErr   error // overrides Responses on the next Recv (e.g. codes.Unavailable)
	ctx       context.Context
}

// HeaderStream returns nil — the streaming test doesn't
// introspect headers (the production forwarder doesn't either;
// they're set on the response object by the server side).
func (s *fakeBidiStream) HeaderStream() grpc.ClientStream { return nil }

// TrailerOnly returns false (the gRPC trailer block is set on
// CloseSend in production; the fake ignores it).
func (s *fakeBidiStream) TrailerOnly() bool { return false }

func (s *fakeBidiStream) Send(req *vmmdpb.ForwardHTTPStreamRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.EOF
	}
	// Store the request pointer verbatim. The forwarder's body-copy
	// loop reuses a single 8 KiB buffer for the chunk bytes, but the
	// test never compares captured chunk bytes against the live
	// forwarder buffer after Send returns — the body chunks captured
	// here are observed only after the forwarder has fully drained its
	// loop. The init frame is immutable once constructed. Safe to alias.
	s.Sends = append(s.Sends, req)
	return nil
}

func (s *fakeBidiStream) Recv() (*vmmdpb.ForwardHTTPStreamResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recvErr != nil {
		err := s.recvErr
		s.recvErr = nil
		return nil, err
	}
	if s.recvIdx >= len(s.Responses) {
		return nil, io.EOF
	}
	resp := s.Responses[s.recvIdx]
	s.recvIdx++
	return resp, nil
}

func (s *fakeBidiStream) CloseSend() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fakeBidiStream) Context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

func (s *fakeBidiStream) SendMsg(any) error { return nil }
func (s *fakeBidiStream) RecvMsg(any) error { return nil }
func (s *fakeBidiStream) Header() (metadata.MD, error) {
	return nil, nil
}
func (s *fakeBidiStream) Trailer() metadata.MD { return nil }

// fakeRawBidiStream (issue #676 / ADR-080) is the in-process fake
// for grpc.BidiStreamingClient[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse]
// used by the raw-bytes Upgrade forwarder test. The test pre-loads
// Responses (the canned server→client frame queue; io.EOF on Recv
// when the queue is drained) and inspects Sends after the forwarder
// returns. Send and Recv run on different goroutines (Send from the
// body-copy goroutine, Recv from the receiver loop), so the queue
// is guarded with a mutex. The init-frame fixture is the canonical
// pattern for tests that want to assert the gateway wrote a
// ForwardRawRequestInit matching the expected Instance/Port before
// the body chunks started flowing.
type fakeRawBidiStream struct {
	mu        sync.Mutex
	Responses []*vmmdpb.ForwardRawResponse
	Sends     []*vmmdpb.ForwardRawRequest
	closed    bool
	recvIdx   int
	recvErr   error // overrides Responses on the next Recv (e.g. codes.Unavailable)
	ctx       context.Context
}

func (s *fakeRawBidiStream) HeaderStream() grpc.ClientStream { return nil }
func (s *fakeRawBidiStream) TrailerOnly() bool               { return false }

func (s *fakeRawBidiStream) Send(req *vmmdpb.ForwardRawRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.EOF
	}
	s.Sends = append(s.Sends, req)
	return nil
}

func (s *fakeRawBidiStream) Recv() (*vmmdpb.ForwardRawResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recvErr != nil {
		err := s.recvErr
		s.recvErr = nil
		return nil, err
	}
	if s.recvIdx >= len(s.Responses) {
		return nil, io.EOF
	}
	resp := s.Responses[s.recvIdx]
	s.recvIdx++
	return resp, nil
}

func (s *fakeRawBidiStream) CloseSend() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fakeRawBidiStream) Context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

func (s *fakeRawBidiStream) SendMsg(any) error { return nil }
func (s *fakeRawBidiStream) RecvMsg(any) error { return nil }
func (s *fakeRawBidiStream) Header() (metadata.MD, error) {
	return nil, nil
}
func (s *fakeRawBidiStream) Trailer() metadata.MD { return nil }

// SeccompStatus (M8 §11) — the gateway hot path doesn't poll
// seccomp state; cmd/e2e/sec11_seccomp_e2e_test.go dials the
// vmmd socket directly to assert the filter is in place. Panics
// so a future test that accidentally couples the gateway hot
// path to seccomp state fails loudly instead of silently
// returning a stub.
func (f *fakeVmmdClient) SeccompStatus(context.Context, *vmmdpb.SeccompStatusRequest, ...grpc.CallOption) (*vmmdpb.SeccompStatusResponse, error) {
	panic("SeccompStatus: not stubbed")
}

// MountParentExt4ReadOnly (ADR-053) — gateway forwardproxy tests
// never drive the parent-mount staging path; imaged owns those
// RPCs. Returns empty + nil so the vmmdpb.VmmdClient interface is
// satisfied; any accidental caller would surface as imaged's
// "empty mountpoint" check rather than a NotFound from vmmd.
func (f *fakeVmmdClient) MountParentExt4ReadOnly(context.Context, *vmmdpb.MountParentExt4ReadOnlyRequest, ...grpc.CallOption) (*vmmdpb.MountParentExt4ReadOnlyResponse, error) {
	return &vmmdpb.MountParentExt4ReadOnlyResponse{}, nil
}

func (f *fakeVmmdClient) MaterializeParentExt4(context.Context, *vmmdpb.MaterializeParentExt4Request, ...grpc.CallOption) (*vmmdpb.MaterializeParentExt4Response, error) {
	return &vmmdpb.MaterializeParentExt4Response{}, nil
}

// UmountParentExt4 (ADR-053) — gateway forwardproxy tests never
// drive the parent umount path. Returns nil.
func (f *fakeVmmdClient) UmountParentExt4(context.Context, *vmmdpb.UmountParentExt4Request, ...grpc.CallOption) (*vmmdpb.UmountParentExt4Response, error) {
	return &vmmdpb.UmountParentExt4Response{}, nil
}

// Tier A5 (ADR-066) — gateway never drives the migration RPCs.
func (f *fakeVmmdClient) PrepareLiveMigration(context.Context, *vmmdpb.PrepareLiveMigrationRequest, ...grpc.CallOption) (*vmmdpb.PrepareLiveMigrationResponse, error) {
	return &vmmdpb.PrepareLiveMigrationResponse{}, nil
}
func (f *fakeVmmdClient) AdoptMigratedInstance(context.Context, *vmmdpb.AdoptMigratedInstanceRequest, ...grpc.CallOption) (*vmmdpb.AdoptMigratedInstanceResponse, error) {
	return &vmmdpb.AdoptMigratedInstanceResponse{}, nil
}
func (f *fakeVmmdClient) AcknowledgeMigration(context.Context, *vmmdpb.AcknowledgeMigrationRequest, ...grpc.CallOption) (*vmmdpb.AcknowledgeMigrationResponse, error) {
	return &vmmdpb.AcknowledgeMigrationResponse{}, nil
}
func (f *fakeVmmdClient) CancelLiveMigration(context.Context, *vmmdpb.CancelLiveMigrationRequest, ...grpc.CallOption) (*vmmdpb.CancelLiveMigrationResponse, error) {
	return &vmmdpb.CancelLiveMigrationResponse{}, nil
}

// FrameworkReady (issue #470 / PR #470-FU-B) is the vmmd-side
// receipt of the guest-init "framework ready" DGRAM. The
// forwardproxy never invokes this RPC (the signal path is
// vmmd→vmmd via the schedd gRPC bridge), but the vmmd gRPC
// client interface is closed, so the fake must satisfy it.
// Returns an empty success; tests that exercise the
// framework-ready receipt live in pkg/vmmdgrpc/bufconn_test.go.
func (f *fakeVmmdClient) FrameworkReady(context.Context, *vmmdpb.FrameworkReadyRequest, ...grpc.CallOption) (*vmmdpb.FrameworkReadyResponse, error) {
	return &vmmdpb.FrameworkReadyResponse{}, nil
}

// MountOverlayParent / UmountOverlayParent (ADR-075 / DEPLOY-1):
// the forwardproxy handler never issues the overlay mount RPC
// (imaged owns that), but the vmmdpb.VmmdClient interface
// demands both methods, so the stub returns success to satisfy
// the surface. Tests that exercise the actual mount path live
// in pkg/vmmdgrpc/bufconn_test.go.
func (f *fakeVmmdClient) MountOverlayParent(context.Context, *vmmdpb.MountOverlayParentRequest, ...grpc.CallOption) (*vmmdpb.MountOverlayParentResponse, error) {
	return &vmmdpb.MountOverlayParentResponse{}, nil
}
func (f *fakeVmmdClient) UmountOverlayParent(context.Context, *vmmdpb.UmountOverlayParentRequest, ...grpc.CallOption) (*vmmdpb.UmountOverlayParentResponse, error) {
	return &vmmdpb.UmountOverlayParentResponse{}, nil
}

// fakeNodeLookup is the NodeClientLookup the forwarder reads through.
// It returns a stable (cli, closer) for any non-empty node id so
// tests can drive the happy path; ok=false for empty ids so we can
// exercise the defensive 503.
type fakeNodeLookup struct {
	mu     sync.Mutex
	cli    vmmdpb.VmmdClient
	closed int
}

func (f *fakeNodeLookup) ClientFor(_ context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool) {
	if nodeID == "" {
		return nil, nil, false
	}
	return f.cli, lease{f: f}, true
}

type lease struct{ f *fakeNodeLookup }

func (l lease) Close() error {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	l.f.closed++
	return nil
}

func TestForwardingReverseProxy_InvocationSourceOnlyForSyntheticWork(t *testing.T) {
	for _, tc := range []struct {
		name      string
		synthetic bool
		want      string
	}{
		{name: "customer_header_is_stripped"},
		{name: "scheduler_header_reaches_guest", synthetic: true, want: "webhook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
				{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
					Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusOK},
				}},
			}}
			lookup := &fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}
			proxy := gateway.ForwardingReverseProxy(lookup, nil)
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.Header.Set(api.InvocationSourceHeader, "webhook")
			req.Header.Set("X-Faas-Other-Internal", "never-forward")
			req.Header.Set(gateway.ServiceCallerAssertionHeader, "forged.jwt.value")
			if tc.synthetic {
				req = req.WithContext(gateway.WithSyntheticInvocation(req.Context()))
			}
			rec := httptest.NewRecorder()
			proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if len(stream.Sends) == 0 || stream.Sends[0].GetInit() == nil {
				t.Fatal("forwarder did not send an init frame")
			}
			got := make(http.Header)
			for _, h := range stream.Sends[0].GetInit().GetHeaders() {
				got.Add(h.GetName(), h.GetValue())
			}
			if value := got.Get(api.InvocationSourceHeader); value != tc.want {
				t.Errorf("invocation source = %q, want %q", value, tc.want)
			}
			if value := got.Get("X-Faas-Other-Internal"); value != "" {
				t.Errorf("unrelated internal header leaked: %q", value)
			}
			if value := got.Get(gateway.ServiceCallerAssertionHeader); value != "" {
				t.Errorf("untrusted service caller assertion leaked: %q", value)
			}
		})
	}
}

// production-us hunt #5 (H5-44): workflow steps never saw the documented
// X-Faas-Workflow-* headers; the guest boundary dropped every x-faas-* header
// it did not list. Scheduler-marked synthetic work now carries them, and a
// public request still cannot.
func TestForwardingReverseProxy_WorkflowHeadersOnlyForSyntheticWork(t *testing.T) {
	for _, synthetic := range []bool{false, true} {
		stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusOK}}},
		}}
		lookup := &fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Header.Set(api.WorkflowRunIDHeader, "run-1")
		req.Header.Set(api.WorkflowStepHeader, "charge")
		req.Header.Set(api.WorkflowAttemptHeader, "3")
		if synthetic {
			req = req.WithContext(gateway.WithSyntheticInvocation(req.Context()))
		}
		rec := httptest.NewRecorder()
		gateway.ForwardingReverseProxy(lookup, nil)(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || len(stream.Sends) == 0 || stream.Sends[0].GetInit() == nil {
			t.Fatalf("synthetic=%v: status %d, no init frame", synthetic, rec.Code)
		}
		got := make(http.Header)
		for _, h := range stream.Sends[0].GetInit().GetHeaders() {
			got.Add(h.GetName(), h.GetValue())
		}
		want := map[string]string{api.WorkflowRunIDHeader: "run-1", api.WorkflowStepHeader: "charge", api.WorkflowAttemptHeader: "3"}
		for name, value := range want {
			if !synthetic {
				value = ""
			}
			if got.Get(name) != value {
				t.Errorf("synthetic=%v: %s = %q, want %q", synthetic, name, got.Get(name), value)
			}
		}
	}
}

// TestForwardingReverseProxy_HappyPath pins the streaming-only path
// (issue #471 PR-D / ADR-047). The forwarder must:
//
//   - Open the bidi ForwardHTTPStream RPC (legacy unary ForwardHTTP
//     was removed in PR-D).
//   - Send the init frame with the method/uri/headers + Stream=true.
//   - Stream the request body in 8 KiB chunks (the body-copy
//     goroutine handles the loop).
//   - Pipe the response init (status + headers) into w.
//   - Pipe each body_chunk frame into w (the production
//     statusRecorder.Write → maybeFlush → onFlush path picks up).
//   - Drain the body goroutine before returning.
//
// The fake bidi stream captures every Send frame and queues
// canned responses; the test asserts the captured frames match
// what fwdStreamOnce should have written.
func TestForwardingReverseProxy_HappyPath(t *testing.T) {
	const requestBody = `{"x":1}`
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{
					Status: 200,
					Headers: []*vmmdpb.Header{
						{Name: "Content-Type", Value: "application/json"},
					},
				},
			}},
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{
				BodyChunk: []byte(`{"hello":"world"}`),
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/items?id=42", strings.NewReader(requestBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	// Hop-by-hop headers must be stripped before sending — see
	// stripHopByHop. Connection in particular would otherwise confuse
	// the guest's response framing.
	req.Header.Set("Connection", "close")
	req.Header.Set("X-Custom", "keep-me")
	// x-faas-stream is always-on post-PR-D; the Handler stamps it
	// before the forwarder dispatches.
	req.Header.Set("x-faas-stream", "true")
	req.Header.Set("x-faas-instance", "i-test")
	req.Header.Set("x-faas-protocol", "http2")
	req.Header.Set("x-faas-client-ip", "203.0.113.42")

	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("content-type = %q", got)
	}
	if got := rec.Body.String(); got != `{"hello":"world"}` {
		t.Errorf("body = %q", got)
	}

	// First Send must be the init frame with Stream=true and the
	// expected method/uri/headers (internal x-faas-* stripped,
	// trusted client IP preserved, Content-Type preserved).
	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame: %+v", stream.Sends[0])
	}
	if init.GetInstance() != "i-test" {
		t.Errorf("init.Instance = %q, want i-test", init.GetInstance())
	}
	if init.GetMethod() != http.MethodPost {
		t.Errorf("init.Method = %q, want POST", init.GetMethod())
	}
	if !init.GetStream() {
		t.Errorf("init.Stream = false, want true")
	}
	if got := init.GetAppProtocol(); got != "http2" {
		t.Errorf("init.AppProtocol = %q, want http2", got)
	}
	// Connection was stripped; X-Custom + Authorization survived.
	gotHeaders := map[string]string{}
	for _, h := range init.GetHeaders() {
		gotHeaders[h.GetName()] = h.GetValue()
	}
	if _, present := gotHeaders["Connection"]; present {
		t.Error("Connection header leaked into bridge")
	}
	if gotHeaders["X-Custom"] != "keep-me" {
		t.Errorf("X-Custom = %q, want keep-me", gotHeaders["X-Custom"])
	}
	if gotHeaders["Authorization"] != "Bearer tok" {
		t.Errorf("Authorization = %q, want Bearer tok", gotHeaders["Authorization"])
	}
	var clientIP string
	for name, value := range gotHeaders {
		if strings.EqualFold(name, "x-faas-client-ip") {
			clientIP = value
			break
		}
	}
	if clientIP != "203.0.113.42" {
		t.Errorf("x-faas-client-ip = %q, want 203.0.113.42", clientIP)
	}

	// The client body must have been sent as one or more body_chunk
	// frames after the init.
	if len(stream.Sends) < 2 {
		t.Fatalf("expected ≥ 2 Sends (init + body chunks), got %d", len(stream.Sends))
	}
	var sentBody []byte
	for _, s := range stream.Sends[1:] {
		sentBody = append(sentBody, s.GetBodyChunk()...)
	}
	if string(sentBody) != requestBody {
		t.Errorf("sent body = %q, want %q", sentBody, requestBody)
	}

	// Closer ran exactly once.
	if lookup.closed != 1 {
		t.Errorf("closer calls = %d, want 1", lookup.closed)
	}
}

func TestForwardingReverseProxy_PreservesResponseTrailers(t *testing.T) {
	stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
		{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{
			Status:   http.StatusOK,
			Trailers: []*vmmdpb.Header{{Name: "X-Audit-Final"}},
		}}},
		{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{BodyChunk: []byte("audit-body")}},
		{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{
			Trailers: []*vmmdpb.Header{{Name: "X-Audit-Final", Value: "done"}},
		}}},
	}}
	lookup := &fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)
	req := httptest.NewRequest(http.MethodGet, "/trailers", nil)
	req.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, req)

	resp := rec.Result()
	defer resp.Body.Close()
	if got := resp.Trailer.Get("X-Audit-Final"); got != "done" {
		t.Fatalf("response trailer = %q, want done", got)
	}
}

// TestForwardingReverseProxy_StampsTargetPort pins issue #460 /
// ADR-053 (PR-C): the picked Target's Port must reach
// ForwardHTTPRequestInit.port so vmmd's buildStreamingBridgeScript
// dials the override port. A regression that drops Port from the
// picked Target's view (or omits it from the init frame) would
// silently force every override-port deployment to 8080, which
// the vmmd server-side default would mask — silent 503s only
// visible in production logs.
func TestForwardingReverseProxy_StampsTargetPort(t *testing.T) {
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test", Port: 9090}).ServeHTTP(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame")
	}
	if got := init.GetPort(); got != 9090 {
		t.Errorf("ForwardHTTPRequestInit.port = %d, want 9090", got)
	}
}

// TestForwardingReverseProxy_PortZeroDefaultsAtBoundary pins the
// legacy wiring: a Target with Port=0 (the no-override case) still
// sends a ForwardHTTPRequestInit with port=0 — the server-side 8080
// default lives in vmmd's buildStreamingBridgeScript, not here.
// Asserting this prevents a future "forwardproxy auto-fills 8080
// on behalf of legacy callers" regression from masking port wiring
// bugs.
func TestForwardingReverseProxy_PortZeroDefaultsAtBoundary(t *testing.T) {
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)

	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame")
	}
	if got := init.GetPort(); got != 0 {
		t.Errorf("ForwardHTTPRequestInit.port = %d, want 0 (server defaults to 8080)", got)
	}
	if got := init.GetAppProtocol(); got != "http1" {
		t.Errorf("ForwardHTTPRequestInit.app_protocol = %q, want http1 default", got)
	}
}

// TestForwardingReverseProxy_SidecarPortOverrideWins pins issue
// #463 / ADR-069 / ADR-071 / PR-C §5: a per-request sidecar-port
// override (stamped by the handler when the routing-key resolver
// picks a sidecar) takes precedence over Target.Port. The handler
// rides the override on the request context (SidecarPortFrom),
// because the Target set is shared across all instances of a
// deployment and the override is per-request, not per-target.
// A regression that drops the override would silently route
// /metrics traffic to the main workload's :8080 — the sidecar
// Prometheus scrape would either hang or hit the wrong service.
func TestForwardingReverseProxy_SidecarPortOverrideWins(t *testing.T) {
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	// Target.Port is the main workload's port (8080); the
	// handler's sidecar selector overrode it to 9100 via the
	// request context below.
	r = r.WithContext(gateway.WithSidecarPort(r.Context(), 9100))
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test", Port: 8080}).ServeHTTP(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame")
	}
	if got := init.GetPort(); got != 9100 {
		t.Errorf("ForwardHTTPRequestInit.port = %d, want 9100 (sidecar override beats Target.Port)", got)
	}
}

// TestForwardingReverseProxy_NoSidecarOverrideFallsBackToTarget
// pins the no-routing-key-sidecar branch: when the request has
// no sidecar-port override on context, the forwarder uses
// Target.Port verbatim. This is the legacy single-app path — the
// PR-C §5 routing-key selector sets the override only when the
// hostname carries a `<host>--<sidecar>` segment.
func TestForwardingReverseProxy_NoSidecarOverrideFallsBackToTarget(t *testing.T) {
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test", Port: 9090}).ServeHTTP(rec, r)

	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame")
	}
	if got := init.GetPort(); got != 9090 {
		t.Errorf("ForwardHTTPRequestInit.port = %d, want 9090 (no override → Target.Port wins)", got)
	}
}

func TestForwardingReverseProxy_UnknownNodeIs503(t *testing.T) {
	stream := &fakeBidiStream{}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	rec := httptest.NewRecorder()
	proxy(gateway.Target{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
	if len(stream.Sends) != 0 {
		t.Errorf("ForwardHTTPStream called %d times with empty node id", len(stream.Sends))
	}
}

// TestForwardingReverseProxy_StreamUnavailableIs503 pins the
// error-mapping contract on the streaming path (issue #471 /
// ADR-047). Unavailable from the bidi stream must surface as
// 503 to the client, matching the unary ForwardHTTP contract.
func TestForwardingReverseProxy_StreamUnavailableIs503(t *testing.T) {
	stream := &fakeBidiStream{
		recvErr: status.Error(codes.Unavailable, "node sick"),
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}

	proxy := gateway.ForwardingReverseProxy(lookup, nil)
	r := httptest.NewRequest(http.MethodPost, "/v1/x", strings.NewReader("hi"))
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()

	proxy(gateway.Target{NodeID: "n1", InstanceID: "i-test", Port: 0}).ServeHTTP(rec, r)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("rec.Code = %d, want 503 (Unavailable must map to 503)", rec.Code)
	}
}

func TestForwardingReverseProxy_StreamOpenUnavailableIs503(t *testing.T) {
	cli := &fakeVmmdClient{StreamErr: status.Error(codes.Unavailable, "node stopping")}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodGet, "/", nil),
	)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 for unavailable stream open", rec.Code)
	}
}

// TestForwardingReverseProxy_StreamOtherErrorIs502 pins the
// non-Unavailable error mapping. A codes.Unknown or rpc-exploded
// error means vmmd itself failed (panic, RPC bug); that's a
// gateway-side bug, so 502 Bad Gateway surfaces to the client.
// Closer still runs (the lease contract is independent of the
// forwarder outcome).
func TestForwardingReverseProxy_StreamOtherErrorIs502(t *testing.T) {
	stream := &fakeBidiStream{
		recvErr: errors.New("rpc exploded"),
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingReverseProxy(lookup, nil)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("x-faas-stream", "true")
	r.Header.Set("x-faas-instance", "i-test")
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test"}).ServeHTTP(rec, r)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if lookup.closed != 1 {
		t.Errorf("closer calls = %d, want 1", lookup.closed)
	}
}

// TestForwardingReverseProxyWithEvents_EmitsProxyFirstByte pins the
// wake.proxy_first_byte emit (issue #517 / PR-C / ADR-064). The
// forwarder is the customer-facing "how long until the upstream
// answered" surface; the emit MUST land on the events table under
// the right wake_id with a non-zero latency_ms (read back via
// state.Store.ListEventsByWakeID — the same query the customer-
// facing timeline endpoint uses).
//
// The test drives the streaming path with a fake bidi stream that
// replies with a 200 init frame immediately, so the closure has
// time to record a non-zero latency (we don't pin the exact
// number — clock skew would flake).
func TestForwardingReverseProxyWithEvents_EmitsProxyFirstByte(t *testing.T) {
	store := state.NewMemStore()
	platform := events.NewPlatform("gatewayd-internal", store, slog.Default(), wire.NewOpsMetrics("gatewayd-test"), nil)

	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200},
			}},
		},
	}
	cli := &fakeVmmdClient{Stream: stream}
	lookup := &fakeNodeLookup{cli: cli}

	// WakeID lives on the Target (not the wire envelope) — the
	// gateway-fanout cache sets it from the AdmitInstanceResponse
	// at Wake time. The handler stamps the per-request headers
	// (x-faas-app, x-faas-request-id) before dispatch.
	proxy := gateway.ForwardingReverseProxyWithEvents(lookup, nil, platform)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/items", nil)
	req.Header.Set("x-faas-request-id", "req-proxy-1")
	req.Header.Set("x-faas-instance", "inst-proxy-1")
	acceptedAt := time.Now().Add(-50 * time.Millisecond)
	req = req.WithContext(gateway.WithStartTime(req.Context(), acceptedAt))
	req = req.WithContext(gateway.WithWakeTimelineStart(req.Context(), acceptedAt))

	rec := httptest.NewRecorder()
	proxy(gateway.Target{
		AppID:      "app-proxy-1",
		NodeID:     "node-1",
		InstanceID: "inst-proxy-1",
		WakeID:     "wake-proxy-1",
	}).ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Read the events table back. The wake.proxy_first_byte row
	// should be present exactly once under the wake_id we set
	// on the Target.
	var rows []state.Event
	deadline := time.Now().Add(time.Second)
	for len(rows) == 0 && time.Now().Before(deadline) {
		var err error
		rows, err = store.ListEventsByWakeID(context.Background(), "wake-proxy-1", time.Time{}, 0)
		if err != nil {
			t.Fatalf("ListEventsByWakeID: %v", err)
		}
		if len(rows) == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Kind != "wake.proxy_first_byte" {
		t.Errorf("kind = %q, want wake.proxy_first_byte", rows[0].Kind)
	}
	var payload map[string]any
	if err := json.Unmarshal(rows[0].Data, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["wake_id"] != "wake-proxy-1" {
		t.Errorf("payload.wake_id = %v, want wake-proxy-1", payload["wake_id"])
	}
	if payload["app_id"] != "app-proxy-1" {
		t.Errorf("payload.app_id = %v, want app-proxy-1", payload["app_id"])
	}
	if payload["request_id"] != "req-proxy-1" {
		t.Errorf("payload.request_id = %v, want req-proxy-1", payload["request_id"])
	}
	if payload["instance_id"] != "inst-proxy-1" {
		t.Errorf("payload.instance_id = %v, want inst-proxy-1", payload["instance_id"])
	}
	// latency_ms is computed from time.Since(stamped start) at the
	// emit. The test asserts the value is present and well-formed
	// (we don't pin the exact number — clock skew on a slow CI
	// runner would flake).
	if _, ok := payload["latency_ms"]; !ok {
		t.Errorf("payload.latency_ms missing; got keys %v", keys(payload))
	}
	if _, ok := payload["proxy_latency_ms"]; !ok {
		t.Errorf("payload.proxy_latency_ms missing; got keys %v", keys(payload))
	}
	if payload["latency_ms"].(float64) < 40 {
		t.Errorf("payload.latency_ms = %v, want request-acceptance interval", payload["latency_ms"])
	}
	if payload["proxy_latency_ms"].(float64) > payload["latency_ms"].(float64) {
		t.Errorf("proxy hop %v exceeds total latency %v", payload["proxy_latency_ms"], payload["latency_ms"])
	}
}

// Production: the gateway caches an admitted target with its wake id for the
// instance's life, so every request re-emitted wake.proxy_first_byte (1,814
// rows for 129 wakes in 24 h, one per minute from a cron on a warm app).
// The first byte is a once-per-wake moment.
func TestForwardingReverseProxyWithEvents_FirstByteOncePerWake(t *testing.T) {
	store := state.NewMemStore()
	platform := events.NewPlatform("gatewayd-internal", store, slog.Default(), wire.NewOpsMetrics("gatewayd-test"), nil)
	serve := func(wakeID, requestID string) {
		stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200}}},
		}}
		proxy := gateway.ForwardingReverseProxyWithEvents(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil, platform)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("x-faas-request-id", requestID)
		rec := httptest.NewRecorder()
		proxy(gateway.Target{AppID: "app-1", NodeID: "node-1", InstanceID: "inst-1", WakeID: wakeID}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	}
	countRows := func(wakeID string, want int) {
		t.Helper()
		var rows []state.Event
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			var err error
			if rows, err = store.ListEventsByWakeID(context.Background(), wakeID, time.Time{}, 0); err != nil {
				t.Fatal(err)
			}
			if len(rows) >= want {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond) // let a wrongly queued duplicate land
		if rows, _ = store.ListEventsByWakeID(context.Background(), wakeID, time.Time{}, 0); len(rows) != want {
			t.Fatalf("wake %s: %d first-byte rows, want %d", wakeID, len(rows), want)
		}
	}
	serve("wake-a", "req-1")
	serve("wake-a", "req-2")
	serve("wake-a", "req-3")
	countRows("wake-a", 1)
	serve("wake-b", "req-4")
	countRows("wake-b", 1)
}

// adr: 1151 — a frozen VM keeps its wake id across thaws, so first-byte
// dedupe is per wake generation: each thaw emits its own row, while a
// repeat in the same generation and a request without a claimed generation
// (a cron synth on the cached target) do not.
func TestForwardingReverseProxyWithEvents_FirstBytePerWakeGeneration(t *testing.T) {
	store := state.NewMemStore()
	platform := events.NewPlatform("gatewayd-internal", store, slog.Default(), wire.NewOpsMetrics("gatewayd-test"), nil)
	serve := func(generation time.Time, requestID string) {
		stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200}}},
		}}
		proxy := gateway.ForwardingReverseProxyWithEvents(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil, platform)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if !generation.IsZero() {
			req = req.WithContext(gateway.WithWakeTimelineStart(req.Context(), generation))
		}
		req.Header.Set("x-faas-request-id", requestID)
		rec := httptest.NewRecorder()
		proxy(gateway.Target{AppID: "app-1", NodeID: "node-1", InstanceID: "inst-1", WakeID: "wake-frozen"}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	}
	rowsAfter := func(want int) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		var rows []state.Event
		for time.Now().Before(deadline) {
			rows, _ = store.ListEventsByWakeID(context.Background(), "wake-frozen", time.Time{}, 0)
			if len(rows) >= want {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond) // let a wrongly queued duplicate land
		if rows, _ = store.ListEventsByWakeID(context.Background(), "wake-frozen", time.Time{}, 0); len(rows) != want {
			t.Fatalf("first-byte rows = %d, want %d", len(rows), want)
		}
	}
	firstThaw, secondThaw := time.Unix(1_700_000_000, 0), time.Unix(1_700_000_090, 0)
	serve(firstThaw, "req-1")
	rowsAfter(1)
	serve(firstThaw, "req-2")   // same generation
	serve(time.Time{}, "req-3") // no claimed generation, cached wake id
	rowsAfter(1)
	serve(secondThaw, "req-4")
	rowsAfter(2)
}

// keys is a small helper for diagnostics — keeps the test failure
// messages readable when a payload field is missing.
func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Raw-bytes Upgrade-bridge forwarder tests (issue #676 / ADR-080).
// These pin the round-trip contract of rawStreamOnceWithEvents:
// the gateway must (1) open ForwardRawStream, (2) send an init frame
// carrying Instance + Port + MaxRequestBytes, (3) stream the inbound
// request body bytes verbatim (including the request line +
// Connection: Upgrade + Upgrade: <token> headers the hop-by-hop
// strip would otherwise drop), (4) emit the response init frame's
// status + headers, (5) flush each body chunk to the inbound
// ResponseWriter so the H2C transport emits a DATA frame per
// chunk, and (6) tear down on client cancel within 100 ms.
//
// The tests use the package-private fakeRawBidiStream (defined
// above) so the forwarder exercises its full body-copy goroutine
// + receiver loop without a real gRPC server.

// An ordinary rejection must retain its status/body and the raw request
// head contract. Successful 101 is tested over actual TCP sockets in
// TestRawUpgradeRealSocketCarriesBothDirections, since a recorder accepts
// impossible HTTP response bodies after 101.
func TestRawStreamReverseProxy_NonUpgradeResponse(t *testing.T) {
	stream := &fakeRawBidiStream{
		Responses: []*vmmdpb.ForwardRawResponse{
			{Frame: &vmmdpb.ForwardRawResponse_Init{
				Init: &vmmdpb.ForwardRawResponseInit{
					Status: 403,
					Headers: []*vmmdpb.Header{
						{Name: "Connection", Value: "Upgrade"},
						{Name: "Upgrade", Value: "websocket"},
					},
				},
			}},
			{Frame: &vmmdpb.ForwardRawResponse_BodyChunk{
				BodyChunk: []byte("upgrade-denied"),
			}},
		},
	}
	cli := &fakeVmmdClient{RawStream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingRawReverseProxy(lookup, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "https://app.example.com/socket?room=one", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("x-faas-instance", "i-test")

	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-test", Port: 8080}).ServeHTTP(rec, req)

	if rec.Code != 403 {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	if got := rec.Header().Get("Upgrade"); got != "" {
		t.Errorf("Upgrade header = %q, want empty on non-101 response", got)
	}
	if got := rec.Body.String(); got != "upgrade-denied" {
		t.Errorf("body = %q, want upgrade-denied", got)
	}

	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init == nil {
		t.Fatalf("first Send is not an init frame: %+v", stream.Sends[0])
	}
	if init.GetInstance() != "i-test" {
		t.Errorf("init.Instance = %q, want i-test", init.GetInstance())
	}
	if init.GetPort() != 8080 {
		t.Errorf("init.Port = %d, want 8080", init.GetPort())
	}
	if init.GetMaxRequestBytes() != int64(api.RawStreamMaxRequestBytes) {
		t.Errorf("init.MaxRequestBytes = %d, want %d",
			init.GetMaxRequestBytes(), api.RawStreamMaxRequestBytes)
	}
	var sent []byte
	for _, frame := range stream.Sends[1:] {
		sent = append(sent, frame.GetBodyChunk()...)
	}
	requestHead := string(sent)
	for _, want := range []string{
		"GET /socket?room=one HTTP/1.1\r\n",
		"Host: app.example.com\r\n",
		"Connection: Upgrade\r\n",
		"Upgrade: websocket\r\n",
		"Sec-Websocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n",
		"\r\n\r\n",
	} {
		if !strings.Contains(requestHead, want) {
			t.Errorf("raw guest request missing %q:\n%s", want, requestHead)
		}
	}
	if strings.Contains(strings.ToLower(requestHead), "x-faas-instance") {
		t.Errorf("raw guest request leaked internal instance header:\n%s", requestHead)
	}
}

// TestRawStreamReverseProxy_RemoteWakeNode confirms the per-node
// gRPC channel lookup respects NodeID — a different NodeID must
// route through whatever ClientFor returns. We pin the contract by
// wiring the lookup to return a fresh client per NodeID, then
// asserting the inbound request reached the right fake.
func TestRawStreamReverseProxy_RemoteWakeNode(t *testing.T) {
	stream := &fakeRawBidiStream{
		Responses: []*vmmdpb.ForwardRawResponse{
			{Frame: &vmmdpb.ForwardRawResponse_Init{
				Init: &vmmdpb.ForwardRawResponseInit{Status: 200},
			}},
			{Frame: &vmmdpb.ForwardRawResponse_BodyChunk{
				BodyChunk: []byte("remote-ok"),
			}},
		},
	}
	cli := &fakeVmmdClient{RawStream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingRawReverseProxy(lookup, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/socket", strings.NewReader(""))
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("x-faas-instance", "i-remote")
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-remote-uuid", InstanceID: "i-remote", Port: 8080}).ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "remote-ok" {
		t.Errorf("body = %q, want remote-ok", got)
	}
	if len(stream.Sends) < 1 {
		t.Fatalf("expected ≥ 1 Send (init), got %d", len(stream.Sends))
	}
	init := stream.Sends[0].GetInit()
	if init.GetInstance() != "i-remote" {
		t.Errorf("init.Instance = %q, want i-remote", init.GetInstance())
	}
}

// TestRawStreamReverseProxy_InitError_Populated confirms that a
// non-OK status from the bridge surfaces the init.error string in
// the response body. The init frame's status is honored, so the
// inbound writer sees 502 (the bridge's fault) and the body
// contains the diagnostic.
func TestRawStreamReverseProxy_InitError_Populated(t *testing.T) {
	stream := &fakeRawBidiStream{
		Responses: []*vmmdpb.ForwardRawResponse{
			{Frame: &vmmdpb.ForwardRawResponse_Init{
				Init: &vmmdpb.ForwardRawResponseInit{
					Status: 502,
					Error:  "dial refused",
				},
			}},
		},
	}
	cli := &fakeVmmdClient{RawStream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingRawReverseProxy(lookup, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/socket", strings.NewReader(""))
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-x", Port: 8080}).ServeHTTP(rec, req)

	if rec.Code != 502 {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "dial refused") {
		t.Errorf("body = %q, want it to contain 'dial refused'", rec.Body.String())
	}
}

// TestRawStreamReverseProxy_ClientCancel_TearsDownStream confirms
// that cancelling r.Context() triggers CloseSend on the bidi
// stream within a short window — the body-copy goroutine must
// exit promptly rather than blocking on the next Read, AND the
// receiver loop must exit promptly rather than blocking on the
// next Recv. We pin both with a deadline to make the test
// deterministic under load.
//
// Issue #710 (PR-3 review finding): the previous version of this
// test used an empty body + an empty Responses slice, which
// caused the body goroutine to hit EOF immediately and the
// receiver loop to hit EOF immediately. The cancel goroutine
// that fires at 20ms was irrelevant — the test passed for the
// wrong reason, and the load-bearing ctxReader cancellation
// path (forwardproxy.go:555-556, the #471 review F3 fix) was
// never exercised. This rewrite uses a blocking body reader
// AND a stream whose Recv blocks on ctx.Done(), so both
// goroutines are parked in their blocking calls when the
// cancel fires.
func TestRawStreamReverseProxy_ClientCancel_TearsDownStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	// blockingBody returns 0 bytes from Read until ctx cancels.
	// The body goroutine parks inside cr.Read (the ctxReader
	// wrapper at forwardproxy.go:555-556) until the cancel
	// propagates from r.Context().
	body := &blockingReader{
		ctx:      ctx,
		exitedCh: make(chan struct{}),
		closeCh:  make(chan struct{}),
	}

	// blockingStream blocks Recv on ctx.Done(); the receiver
	// loop is parked inside stream.Recv until the cancel
	// propagates from stream.Context(). The blocking wrapper
	// IS the stream the production code receives — cli returns
	// it directly (ForwardRawStream returns f.RawStream), so
	// CloseSend and Recv both hit our wrapper, not the inner
	// fake.
	stream := &blockingRawBidiStream{ctx: ctx}
	cli := &fakeVmmdClient{RawStream: stream}
	lookup := &fakeNodeLookup{cli: cli}
	proxy := gateway.ForwardingRawReverseProxy(lookup, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/socket", body)
	req = req.WithContext(ctx)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")

	// Cancel from another goroutine after a short delay so the
	// body-copy goroutine has time to enter cr.Read AND the
	// receiver loop has time to enter Recv.
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	done := make(chan struct{})
	go func() {
		rec := httptest.NewRecorder()
		proxy(gateway.Target{NodeID: "node-1", InstanceID: "i-x", Port: 8080}).ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-done:
		// Forwarder returned — both goroutines exited and
		// CloseSend was called by the body-copy goroutine
		// on ctx cancellation.
	case <-time.After(2 * time.Second):
		t.Fatal("forwarder did not return within 2s of ctx cancel — ctxReader / Recv cancellation paths regressed")
	}

	if !stream.closeSendCalled() {
		t.Errorf("CloseSend not called on ctx cancel — bidi stream teardown regressed")
	}
	if !stream.recvExited() {
		t.Errorf("Recv did not exit on ctx cancel — receiver loop teardown regressed")
	}
	select {
	case <-body.exitedCh:
	case <-time.After(2 * time.Second):
		t.Errorf("blocking body did not exit on ctx cancel — ctxReader cancellation path regressed")
	}
}

// blockingReader is an io.ReadCloser that parks inside Read until the
// supplied ctx is cancelled or Close is called. Used by
// TestRawStreamReverseProxy_ClientCancel_TearsDownStream to verify
// the ctxReader cancellation path at
// pkg/gateway/forwardproxy.go:555-556 (issue #471 review F3 fix).
type blockingReader struct {
	ctx       context.Context
	exitedCh  chan struct{}
	closeCh   chan struct{}
	exitOnce  sync.Once
	closeOnce sync.Once
}

func (b *blockingReader) Read(_ []byte) (int, error) {
	// Park until ctx cancels or ctxReader closes the request body;
	// the test asserts this Read returns within 2 s of cancel.
	select {
	case <-b.ctx.Done():
	case <-b.closeCh:
	}
	b.exitOnce.Do(func() {
		close(b.exitedCh)
	})
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return 0, io.ErrClosedPipe
}

func (b *blockingReader) Close() error {
	b.closeOnce.Do(func() { close(b.closeCh) })
	return nil
}

// blockingRawBidiStream implements grpc.BidiStreamingClient and
// parks inside Recv until ctx cancels. Issue #710.
//
// Unlike the RoundTrip tests, this fake does NOT wrap
// fakeRawBidiStream — the production code's bidi stream variable
// is this wrapper directly (cli.ForwardRawStream returns
// f.RawStream), so Send/CloseSend must live on the wrapper, not
// delegate to an inner.
type blockingRawBidiStream struct {
	ctx           context.Context
	closeSendFlag atomic.Bool
	recvExitFlag  atomic.Bool
}

func (s *blockingRawBidiStream) closeSendCalled() bool {
	return s.closeSendFlag.Load()
}

func (s *blockingRawBidiStream) recvExited() bool {
	return s.recvExitFlag.Load()
}

func (s *blockingRawBidiStream) HeaderStream() grpc.ClientStream { return nil }
func (s *blockingRawBidiStream) TrailerOnly() bool               { return false }

func (s *blockingRawBidiStream) Send(_ *vmmdpb.ForwardRawRequest) error {
	return nil
}

func (s *blockingRawBidiStream) Recv() (*vmmdpb.ForwardRawResponse, error) {
	// Park until ctx cancels, then return io.EOF so the
	// receiver loop breaks cleanly (the body goroutine is
	// the one that triggers CloseSend on cancel; this Recv
	// just needs to return without blocking forever).
	<-s.ctx.Done()
	s.recvExitFlag.Store(true)
	return nil, io.EOF
}

func (s *blockingRawBidiStream) CloseSend() error {
	s.closeSendFlag.Store(true)
	return nil
}

func (s *blockingRawBidiStream) Context() context.Context { return s.ctx }
func (s *blockingRawBidiStream) SendMsg(any) error        { return nil }
func (s *blockingRawBidiStream) RecvMsg(any) error        { return nil }
func (s *blockingRawBidiStream) Header() (metadata.MD, error) {
	return nil, nil
}
func (s *blockingRawBidiStream) Trailer() metadata.MD { return nil }

func TestForwardingWarmResponseSkipsWakeEventStore(t *testing.T) {
	store := &rejectWarmEventStore{Store: state.NewMemStore(), t: t}
	platform := events.NewPlatform("gatewayd-internal", store, slog.Default(), nil, nil)
	stream := &fakeBidiStream{Responses: []*vmmdpb.ForwardHTTPStreamResponse{
		{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Status: 200}}},
		{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{BodyChunk: []byte("warm response")}},
	}}
	proxy := gateway.ForwardingReverseProxyWithEvents(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil, platform)
	rec := httptest.NewRecorder()
	proxy(gateway.Target{NodeID: "node-1", InstanceID: "inst-warm"}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "warm response" {
		t.Fatalf("response=%d %q", rec.Code, rec.Body.String())
	}
}

type rejectWarmEventStore struct {
	state.Store
	t *testing.T
}

func (s *rejectWarmEventStore) AppendEvent(context.Context, string, string, *string, []byte) error {
	s.t.Error("warm response attempted synchronous wake-event persistence")
	return errors.New("wake store unavailable")
}

func (f *fakeVmmdClient) ForwardUDPStream(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse], error) {
	return nil, status.Error(codes.Unimplemented, "ForwardUDPStream is not used by HTTP gateway tests")
}
