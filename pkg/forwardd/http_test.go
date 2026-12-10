package forwardd_test

// adr: 20261017 connection survival, §1 forwardd (P2)

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/bridgecompletion"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

type httpResult struct {
	init     *vmmdpb.ForwardHTTPResponseInit
	body     string
	trailers []*vmmdpb.Header
	err      error
}

// forwardHTTP sends one request through forwardd and collects the answer.
func forwardHTTP(t *testing.T, f *fixture, init *vmmdpb.ForwardHTTPRequestInit, body string) httpResult {
	t.Helper()
	stream, err := f.client.ForwardHTTPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardHTTPStreamRequest{Frame: &vmmdpb.ForwardHTTPStreamRequest_Init{Init: init}}); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		_ = stream.Send(&vmmdpb.ForwardHTTPStreamRequest{Frame: &vmmdpb.ForwardHTTPStreamRequest_BodyChunk{BodyChunk: []byte(body)}})
	}
	_ = stream.CloseSend()
	return collectHTTP(stream)
}

func collectHTTP(stream grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse]) httpResult {
	var r httpResult
	var body strings.Builder
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			r.err = err
			break
		}
		switch {
		case frame.GetInit() != nil && r.init == nil:
			r.init = frame.GetInit()
		case frame.GetInit() != nil:
			r.trailers = frame.GetInit().GetTrailers()
		default:
			body.WriteString(string(frame.GetBodyChunk()))
		}
	}
	r.body = body.String()
	return r
}

func httpInit() *vmmdpb.ForwardHTTPRequestInit {
	return &vmmdpb.ForwardHTTPRequestInit{
		Instance: instance, WakeId: wakeID, Method: "POST", RequestUri: "/echo?q=1", Stream: true,
		Headers: []*vmmdpb.Header{{Name: "Host", Value: "app.example"}, {Name: "X-Faas-Bridge-Wait-For-Exchange", Value: "spoof"}},
	}
}

func (f *fixture) setBridge(h http.Handler) { f.bridge.Store(&h) }

func header(hs []*vmmdpb.Header, name string) string {
	for _, h := range hs {
		if strings.EqualFold(h.GetName(), name) {
			return h.GetValue()
		}
	}
	return ""
}

// A request reaches the bridge marked for reporting, with the bridge's
// routing headers and none of the client's X-Faas-Bridge-* ones; the
// guest's answer comes back without the bridge's private headers.
func TestForwardHTTPThroughRegistryBridge(t *testing.T) {
	f := newFixture(t)
	f.setBridge(bridgecompletion.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name, want := range map[string]string{
			instancebridge.ReportHeader:          "1",
			forwardstream.BridgePersistentHeader: "1",
			forwardstream.BridgePortHeader:       "8080",
			forwardstream.BridgeHostHeader:       "app.example",
			forwardstream.BridgeProtocolHeader:   "h1",
			bridgecompletion.RetainRequestHeader: bridgecompletion.RetainRequestValue,
			bridgecompletion.WaitHeader:          "",
		} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("bridge request %s = %q, want %q", name, got, want)
			}
		}
		if r.Host != "app.example" || r.URL.RequestURI() != "/echo?q=1" {
			t.Errorf("bridge request host %q uri %q", r.Host, r.URL.RequestURI())
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Trailer", "X-Sum")
		w.Header().Set("X-Guest", "yes")
		w.Header().Set(forwardstream.BridgeFramingHeader, "h1")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(append([]byte("echo:"), body...))
		w.Header().Set("X-Sum", "42")
	})))
	got := forwardHTTP(t, f, httpInit(), "hello")
	if got.err != nil || got.init.GetStatus() != http.StatusCreated || got.body != "echo:hello" {
		t.Fatalf("response = %+v", got)
	}
	if header(got.init.GetHeaders(), "X-Guest") != "yes" {
		t.Fatalf("guest header missing: %v", got.init.GetHeaders())
	}
	for _, h := range got.init.GetHeaders() {
		if strings.HasPrefix(strings.ToLower(h.GetName()), "x-faas-bridge-") {
			t.Fatalf("private header %s reached the client", h.GetName())
		}
	}
	if header(got.trailers, "X-Sum") != "42" {
		t.Fatalf("trailers = %v", got.trailers)
	}
}

// The bridge's refusals become the statuses vmmd answers with; a guest
// sending the same headers is relayed as its own answer.
func TestForwardHTTPMapsBridgeRefusals(t *testing.T) {
	refuse := func(code int, name, value string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(name, value)
			http.Error(w, "refused", code)
		})
	}
	tests := []struct {
		name       string
		bridge     http.Handler
		wantErr    error
		wantStatus int32
	}{
		{"busy", refuse(http.StatusTooManyRequests, instancebridge.BusyHeader, "3 4"), forwardstream.InstanceBusy(3, 4), 0},
		{"frozen", refuse(http.StatusServiceUnavailable, forwardstream.BridgeGateHeader, instancebridge.GateFrozen), forwardstream.FrozenStatus(), 0},
		{"closing", refuse(http.StatusServiceUnavailable, forwardstream.BridgeGateHeader, instancebridge.GateClosing), status.Error(codes.Unavailable, "instance bridge is closing"), 0},
		{"resuming passes through", refuse(http.StatusServiceUnavailable, "Retry-After", "1"), nil, http.StatusServiceUnavailable},
		{"guest spoofing a frozen gate", bridgecompletion.Wrap(refuse(http.StatusServiceUnavailable, forwardstream.BridgeGateHeader, instancebridge.GateFrozen)), nil, http.StatusServiceUnavailable},
		{"guest spoofing busy", bridgecompletion.Wrap(refuse(http.StatusTooManyRequests, instancebridge.BusyHeader, "1 2")), nil, http.StatusTooManyRequests},
		{"open-exchange limit", bridgecompletion.WrapLimit(http.NotFoundHandler(), 0), forwardstream.InstanceBusy(1, 2), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.setBridge(tt.bridge)
			got := forwardHTTP(t, f, httpInit(), "")
			if tt.wantErr != nil {
				if status.Code(got.err) != status.Code(tt.wantErr) {
					t.Fatalf("err = %v, want %v", got.err, tt.wantErr)
				}
				if tt.name != "open-exchange limit" && status.Convert(got.err).Message() != status.Convert(tt.wantErr).Message() {
					t.Fatalf("err = %v, want %v", got.err, tt.wantErr)
				}
				return
			}
			if got.err != nil || got.init.GetStatus() != tt.wantStatus {
				t.Fatalf("response = %+v, want status %d", got, tt.wantStatus)
			}
		})
	}
}

// Sealed edge secret headers and a missing wake id are refused before the
// bridge sees the request; a wake without a bridge is NotFound.
func TestForwardHTTPRefusals(t *testing.T) {
	f := newFixture(t)
	f.setBridge(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("bridge reached") }))
	sealed := httpInit()
	sealed.EdgeSecretHeaders = []*vmmdpb.EdgeSecretHeader{{Name: "X-Key"}}
	noWake := httpInit()
	noWake.WakeId = ""
	otherWake := httpInit()
	otherWake.WakeId = "w2"
	for _, tt := range []struct {
		name string
		init *vmmdpb.ForwardHTTPRequestInit
		want codes.Code
	}{
		{"sealed edge headers", sealed, codes.FailedPrecondition},
		{"no wake id", noWake, codes.InvalidArgument},
		{"other wake", otherWake, codes.NotFound},
	} {
		if got := forwardHTTP(t, f, tt.init, ""); status.Code(got.err) != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got.err, tt.want)
		}
	}
}

// A registered bridge whose socket no longer accepts is refused before the
// route header, so the gateway can still fall back to vmmd.
func TestForwardHTTPDeadBridgeRefusedBeforeRoute(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(f.sock); err != nil {
		t.Fatal(err)
	}
	got := forwardHTTP(t, f, httpInit(), "body")
	if status.Code(got.err) != codes.Unavailable {
		t.Fatalf("err = %v, want Unavailable", got.err)
	}
	if got.init != nil {
		t.Fatalf("sent a response init %v before refusing", got.init)
	}
}

// vmmd's bridge framing override (FAAS_BRIDGE_PROTOCOL), published in the
// registry, applies to forwardd's requests too.
func TestForwardHTTPAppliesProtocolOverride(t *testing.T) {
	f := newFixture(t)
	f.rewrite(t, func(e *bridgeregistry.Entry) { e.ProtocolOverride = "h1" })
	got := make(chan string, 1)
	f.setBridge(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get(forwardstream.BridgeProtocolHeader)
	}))
	init := httpInit()
	init.AppProtocol = "grpc"
	if r := forwardHTTP(t, f, init, ""); r.err != nil {
		t.Fatal(r.err)
	}
	if p := <-got; p != "h1" {
		t.Fatalf("bridge protocol %q, want the override h1", p)
	}
}
