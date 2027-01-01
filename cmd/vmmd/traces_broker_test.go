package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeTraceIdentities map[string]fcvm.TraceInstanceIdentity

func (f fakeTraceIdentities) InstanceTraceIdentity(id string) (fcvm.TraceInstanceIdentity, error) {
	identity, ok := f[id]
	if !ok {
		return fcvm.TraceInstanceIdentity{}, errors.New("not serving")
	}
	return identity, nil
}

type fakeTraceApps map[string]state.App

func (f fakeTraceApps) AppByID(_ context.Context, id string) (state.App, error) {
	app, ok := f[id]
	if !ok {
		return state.App{}, state.ErrNotFound
	}
	return app, nil
}

type fakeGuestSpansClient struct {
	got     *apidpb.IngestGuestSpansRequest
	rpc     string
	outcome string
	err     error
}

func (f *fakeGuestSpansClient) IngestGuestSpans(_ context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestSpansResponse, error) {
	f.got, f.rpc = req, "spans"
	if f.err != nil {
		return nil, f.err
	}
	return &apidpb.IngestGuestSpansResponse{Outcome: f.outcome}, nil
}

func (f *fakeGuestSpansClient) IngestGuestLogs(_ context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestLogsResponse, error) {
	f.got, f.rpc = req, "logs"
	if f.err != nil {
		return nil, f.err
	}
	return &apidpb.IngestGuestLogsResponse{Outcome: f.outcome}, nil
}

func (f *fakeGuestSpansClient) IngestGuestMetrics(_ context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestMetricsResponse, error) {
	f.got, f.rpc = req, "metrics"
	if f.err != nil {
		return nil, f.err
	}
	return &apidpb.IngestGuestMetricsResponse{Outcome: f.outcome}, nil
}

func (f *fakeGuestSpansClient) IngestGuestIssue(_ context.Context, req *apidpb.IngestGuestSpansRequest) (*apidpb.IngestGuestIssueResponse, error) {
	f.got, f.rpc = req, "issue"
	if f.err != nil {
		return nil, f.err
	}
	return &apidpb.IngestGuestIssueResponse{Outcome: f.outcome}, nil
}

func (f *fakeGuestSpansClient) Close() error { return nil }

// runTraceBroker sends raw bytes as the guest would and returns the ack.
func runTraceBroker(t *testing.T, b *traceBroker, instance string, raw []byte) (byte, string) {
	t.Helper()
	guest, host := net.Pipe()
	defer func() { _ = guest.Close() }()
	reasonCh := make(chan string, 1)
	go func() {
		reason, _ := b.handle(context.Background(), instance, host)
		_ = host.Close()
		reasonCh <- reason
	}()
	_ = guest.SetDeadline(time.Now().Add(5 * time.Second))
	go func() { _, _ = guest.Write(raw) }()
	var ack [1]byte
	if _, err := io.ReadFull(guest, ack[:]); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	return ack[0], <-reasonCh
}

func traceTestFrame(codec byte, body []byte) []byte {
	frame := make([]byte, 5+len(body))
	binary.BigEndian.PutUint32(frame[:4], uint32(1+len(body)))
	frame[4] = codec
	copy(frame[5:], body)
	return frame
}

func newTestTraceBroker(client *fakeGuestSpansClient, tracing *api.TracingConfig) *traceBroker {
	identities := fakeTraceIdentities{"vm": {AccountID: "acct", AppID: "app", DeploymentID: "dep"}}
	apps := fakeTraceApps{"app": {ID: "app", AccountID: "acct", Manifest: state.AppManifest{Tracing: tracing}}}
	b := newTraceBroker(identities, apps, client)
	b.timeout = 2 * time.Second
	return b
}

func TestTraceBrokerForwardsWithHostIdentity(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	b := newTestTraceBroker(client, &api.TracingConfig{Enabled: true})
	ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecGzipJSON, []byte("otlp")))
	if ack != api.TraceAckAccepted || reason != api.TraceIngestAccepted {
		t.Fatalf("ack=%d reason=%q", ack, reason)
	}
	got := client.got
	if got.GetAccountId() != "acct" || got.GetAppId() != "app" || got.GetDeploymentId() != "dep" || got.GetInstanceId() != "vm" {
		t.Fatalf("identity not host-owned: %+v", got)
	}
	if got.GetCodec() != uint32(api.TraceCodecGzipJSON) || string(got.GetPayload()) != "otlp" {
		t.Fatalf("payload altered: codec=%d payload=%q", got.GetCodec(), got.GetPayload())
	}
}

// adr: 213 — a log frame goes to IngestGuestLogs with the logs bit cleared
// and the same host-owned identity.
func TestTraceBrokerRoutesLogFrames(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestRateLimited}
	b := newTestTraceBroker(client, &api.TracingConfig{Enabled: true})
	ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf|api.TraceCodecLogsSignal, []byte("logs")))
	if ack != api.TraceAckLimited || reason != api.TraceIngestRateLimited || client.rpc != "logs" {
		t.Fatalf("ack=%d reason=%q rpc=%q", ack, reason, client.rpc)
	}
	if got := client.got; got.GetCodec() != uint32(api.TraceCodecProtobuf) || got.GetInstanceId() != "vm" || string(got.GetPayload()) != "logs" {
		t.Fatalf("log request = %+v", got)
	}
	client.rpc = ""
	if _, _ = runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("spans"))); client.rpc != "spans" {
		t.Fatalf("trace frame went to %q", client.rpc)
	}

	// Version skew: an apid without IngestGuestLogs refuses permanently so
	// the app's SDK stops retrying, instead of looping on unavailable.
	client.err = status.Error(codes.Unimplemented, "unknown method IngestGuestLogs")
	if ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf|api.TraceCodecLogsSignal, []byte("logs"))); ack != api.TraceAckRejected || reason != "unsupported" {
		t.Fatalf("old apid: ack=%d reason=%q", ack, reason)
	}
}

// adr: 20261108160000 — a metric frame goes to IngestGuestMetrics only for
// an app with tracing.metrics; a frame with both signal bits is malformed.
func TestTraceBrokerRoutesMetricFrames(t *testing.T) {
	frame := traceTestFrame(api.TraceCodecGzipProtobuf|api.TraceCodecMetricsSignal, []byte("metrics"))

	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	b := newTestTraceBroker(client, &api.TracingConfig{Enabled: true})
	if ack, reason := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckRejected || reason != "disabled" || client.rpc != "" {
		t.Fatalf("without tracing.metrics: ack=%d reason=%q rpc=%q", ack, reason, client.rpc)
	}

	b = newTestTraceBroker(client, &api.TracingConfig{Enabled: true, Metrics: true})
	ack, reason := runTraceBroker(t, b, "vm", frame)
	if ack != api.TraceAckAccepted || reason != api.TraceIngestAccepted || client.rpc != "metrics" {
		t.Fatalf("ack=%d reason=%q rpc=%q", ack, reason, client.rpc)
	}
	if got := client.got; got.GetCodec() != uint32(api.TraceCodecGzipProtobuf) || string(got.GetPayload()) != "metrics" {
		t.Fatalf("metric request = %+v", got)
	}

	client.rpc = ""
	both := traceTestFrame(api.TraceCodecProtobuf|api.TraceCodecLogsSignal|api.TraceCodecMetricsSignal, []byte("x"))
	if ack, reason := runTraceBroker(t, b, "vm", both); ack != api.TraceAckRejected || reason != "protocol" || client.rpc != "" {
		t.Fatalf("two signals: ack=%d reason=%q rpc=%q", ack, reason, client.rpc)
	}

	client.err = status.Error(codes.Unimplemented, "unknown method IngestGuestMetrics")
	if ack, reason := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckRejected || reason != "unsupported" {
		t.Fatalf("old apid: ack=%d reason=%q", ack, reason)
	}
}

// adr: 20261223211542 — an issue frame needs issue_capture: auto, not
// tracing, and goes to IngestGuestIssue with the signal bit cleared.
func TestTraceBrokerRoutesIssueFrames(t *testing.T) {
	frame := traceTestFrame(api.TraceCodecJSON|api.TraceCodecIssuesSignal, []byte("issue"))
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	for capture, wantRPC := range map[string]string{"": "", api.IssueCaptureOff: "", api.IssueCaptureAuto: "issue"} {
		client.rpc = ""
		b := newTestTraceBroker(client, &api.TracingConfig{Enabled: true})
		b.apps = fakeTraceApps{"app": {ID: "app", AccountID: "acct", Manifest: state.AppManifest{IssueCapture: capture}}}
		ack, _ := runTraceBroker(t, b, "vm", frame)
		if client.rpc != wantRPC || (ack == api.TraceAckAccepted) != (wantRPC != "") {
			t.Fatalf("issue_capture %q: ack=%d rpc=%q", capture, ack, client.rpc)
		}
		if wantRPC != "" && (client.got.GetCodec() != uint32(api.TraceCodecJSON) || client.got.GetDeploymentId() != "dep") {
			t.Fatalf("issue request = %+v", client.got)
		}
		client.rpc = ""
		if ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("spans"))); ack != api.TraceAckRejected || reason != "disabled" || client.rpc != "" {
			t.Fatalf("issue_capture must not admit traces: ack=%d reason=%q", ack, reason)
		}
	}
}

func TestTraceBrokerOutcomeAcks(t *testing.T) {
	for outcome, want := range map[string]byte{
		api.TraceIngestRateLimited: api.TraceAckLimited,
		api.TraceIngestUnavailable: api.TraceAckUnavailable,
		api.TraceIngestDisabled:    api.TraceAckRejected,
		api.TraceIngestInvalid:     api.TraceAckRejected,
		"surprise":                 api.TraceAckRejected,
	} {
		b := newTestTraceBroker(&fakeGuestSpansClient{outcome: outcome}, &api.TracingConfig{Enabled: true})
		if ack, _ := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("x"))); ack != want {
			t.Fatalf("outcome %q ack=%d, want %d", outcome, ack, want)
		}
	}
	b := newTestTraceBroker(&fakeGuestSpansClient{err: errors.New("apid down")}, &api.TracingConfig{Enabled: true})
	if ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("x"))); ack != api.TraceAckUnavailable || reason != "forward" {
		t.Fatalf("forward error ack=%d reason=%q", ack, reason)
	}
}

func TestTraceBrokerRefusesWithoutForwarding(t *testing.T) {
	oversized := make([]byte, 4)
	binary.BigEndian.PutUint32(oversized, api.TraceMaxFrameBytes+2)
	for _, tc := range []struct {
		name     string
		instance string
		tracing  *api.TracingConfig
		raw      []byte
		reason   string
	}{
		{name: "oversized", instance: "vm", tracing: &api.TracingConfig{Enabled: true}, raw: oversized, reason: "protocol"},
		{name: "codec only", instance: "vm", tracing: &api.TracingConfig{Enabled: true}, raw: traceTestFrame(api.TraceCodecProtobuf, nil), reason: "protocol"},
		{name: "unknown codec", instance: "vm", tracing: &api.TracingConfig{Enabled: true}, raw: traceTestFrame(0x7f, []byte("x")), reason: "protocol"},
		{name: "not serving", instance: "gone", tracing: &api.TracingConfig{Enabled: true}, raw: traceTestFrame(api.TraceCodecProtobuf, []byte("x")), reason: "identity"},
		{name: "tracing off", instance: "vm", tracing: &api.TracingConfig{}, raw: traceTestFrame(api.TraceCodecProtobuf, []byte("x")), reason: "disabled"},
		{name: "tracing unset", instance: "vm", raw: traceTestFrame(api.TraceCodecProtobuf, []byte("x")), reason: "disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
			b := newTestTraceBroker(client, tc.tracing)
			ack, reason := runTraceBroker(t, b, tc.instance, tc.raw)
			if ack != api.TraceAckRejected || reason != tc.reason {
				t.Fatalf("ack=%d reason=%q, want rejected/%q", ack, reason, tc.reason)
			}
			if client.got != nil {
				t.Fatal("refused frame reached apid")
			}
		})
	}
}

func TestTraceBrokerAccountMismatchRefused(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	identities := fakeTraceIdentities{"vm": {AccountID: "acct", AppID: "app", DeploymentID: "dep"}}
	apps := fakeTraceApps{"app": {ID: "app", AccountID: "other", Manifest: state.AppManifest{Tracing: &api.TracingConfig{Enabled: true}}}}
	b := newTraceBroker(identities, apps, client)
	if ack, _ := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("x"))); ack != api.TraceAckRejected || client.got != nil {
		t.Fatalf("mismatched account ack=%d forwarded=%v", ack, client.got != nil)
	}
}

// The node's forward slots are taken only after the frame was read, so a
// busy node refuses a complete frame as limited without reaching apid.
func TestTraceBrokerBusy(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	b := newTestTraceBroker(client, &api.TracingConfig{Enabled: true})
	for i := 0; i < cap(b.slots); i++ {
		b.slots <- struct{}{}
	}
	if ack, reason := runTraceBroker(t, b, "vm", traceTestFrame(api.TraceCodecProtobuf, []byte("x"))); ack != api.TraceAckLimited || reason != "limited" {
		t.Fatalf("busy ack=%d reason=%q", ack, reason)
	}
	if client.got != nil {
		t.Fatal("frame forwarded while every node slot was taken")
	}
	if b.perVM["vm"] != 0 {
		t.Fatalf("per-VM slot leaked: %d", b.perVM["vm"])
	}
}

// Logs/traces audit 2026-10-31 T7: a guest that opened four streams to the
// trace port and sent nothing held the node's only four slots for the
// transport timeout, so every other VM's exports were refused. Its streams
// now count against its own limit only.
func TestTraceBrokerStalledVMDoesNotBlockOtherVMs(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	identities := fakeTraceIdentities{
		"noisy": {AccountID: "acct", AppID: "app", DeploymentID: "dep"},
		"quiet": {AccountID: "acct", AppID: "app", DeploymentID: "dep"},
	}
	apps := fakeTraceApps{"app": {ID: "app", AccountID: "acct", Manifest: state.AppManifest{Tracing: &api.TracingConfig{Enabled: true}}}}
	b := newTraceBroker(identities, apps, client)
	b.timeout = 5 * time.Second
	stalled := make([]net.Conn, 0, api.TraceMaxConcurrentUploads)
	reasons := make(chan string, api.TraceMaxConcurrentUploads)
	for i := 0; i < api.TraceMaxConcurrentUploads; i++ {
		guest, host := net.Pipe()
		stalled = append(stalled, guest)
		go func() {
			reason, _ := b.handle(context.Background(), "noisy", host)
			_ = host.Close()
			reasons <- reason
		}()
		go func() { _, _ = io.Copy(io.Discard, guest) }() // drain the ack once refused
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		held := b.perVM["noisy"]
		b.mu.Unlock()
		if held == api.TraceMaxConcurrentUploads {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stalled streams hold %d slots, want %d", held, api.TraceMaxConcurrentUploads)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ack, reason := runTraceBroker(t, b, "noisy", traceTestFrame(api.TraceCodecProtobuf, []byte("x"))); ack != api.TraceAckLimited || reason != "limited" {
		t.Fatalf("stalled VM's next stream ack=%d reason=%q, want limited", ack, reason)
	}
	if ack, reason := runTraceBroker(t, b, "quiet", traceTestFrame(api.TraceCodecProtobuf, []byte("spans"))); ack != api.TraceAckAccepted || reason != api.TraceIngestAccepted {
		t.Fatalf("another VM's frame ack=%d reason=%q while one VM stalls, want accepted", ack, reason)
	}
	if got := client.got; got.GetInstanceId() != "quiet" || string(got.GetPayload()) != "spans" {
		t.Fatalf("forwarded %+v, want the quiet VM's frame", got)
	}
	for _, guest := range stalled {
		_ = guest.Close()
	}
	for range stalled {
		if reason := <-reasons; reason != "read" {
			t.Fatalf("stalled stream reason = %q, want read", reason)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.perVM) != 0 {
		t.Fatalf("per-VM slots leaked: %v", b.perVM)
	}
}

type countingTraceApps struct {
	apps  fakeTraceApps
	calls int
	err   error
}

func (c *countingTraceApps) AppByID(ctx context.Context, id string) (state.App, error) {
	c.calls++
	if c.err != nil {
		return state.App{}, c.err
	}
	return c.apps.AppByID(ctx, id)
}

// T7: every frame read the app row. The broker now reuses a lookup for
// traceAppCacheTTL, does not cache a failed lookup, and sees a tracing
// change once the entry expires.
func TestTraceBrokerCachesAppLookup(t *testing.T) {
	client := &fakeGuestSpansClient{outcome: api.TraceIngestAccepted}
	identities := fakeTraceIdentities{"vm": {AccountID: "acct", AppID: "app", DeploymentID: "dep"}}
	apps := &countingTraceApps{apps: fakeTraceApps{"app": {ID: "app", AccountID: "acct", Manifest: state.AppManifest{Tracing: &api.TracingConfig{Enabled: true}}}}}
	b := newTraceBroker(identities, apps, client)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	frame := traceTestFrame(api.TraceCodecProtobuf, []byte("x"))

	apps.err = errors.New("db down")
	if ack, reason := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckUnavailable || reason != "identity" {
		t.Fatalf("lookup error ack=%d reason=%q, want unavailable/identity", ack, reason)
	}
	apps.err = nil
	for i := 0; i < 3; i++ {
		if ack, _ := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckAccepted {
			t.Fatalf("frame %d ack=%d, want accepted", i, ack)
		}
	}
	if apps.calls != 2 {
		t.Fatalf("app lookups = %d, want 2 (the failed one is not cached, then one for three frames)", apps.calls)
	}

	apps.apps["app"] = state.App{ID: "app", AccountID: "acct", Manifest: state.AppManifest{Tracing: &api.TracingConfig{}}}
	if ack, _ := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckAccepted {
		t.Fatalf("cached entry ack=%d, want accepted until it expires", ack)
	}
	now = now.Add(traceAppCacheTTL)
	if ack, reason := runTraceBroker(t, b, "vm", frame); ack != api.TraceAckRejected || reason != "disabled" {
		t.Fatalf("after expiry ack=%d reason=%q, want rejected/disabled", ack, reason)
	}
	if apps.calls != 3 {
		t.Fatalf("app lookups = %d, want 3", apps.calls)
	}
}
