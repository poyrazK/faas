// spec: §4.1

package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// failAfterFramesStream replays frames, then fails every later Recv with err:
// the guest bridge dying after the response is already committed.
type failAfterFramesStream struct {
	frames     []*vmmdpb.ForwardHTTPStreamResponse
	err        error
	onTerminal func()
}

func (s *failAfterFramesStream) Send(*vmmdpb.ForwardHTTPStreamRequest) error { return nil }
func (s *failAfterFramesStream) Recv() (*vmmdpb.ForwardHTTPStreamResponse, error) {
	if len(s.frames) > 0 {
		f := s.frames[0]
		s.frames = s.frames[1:]
		return f, nil
	}
	if s.onTerminal != nil {
		s.onTerminal()
	}
	return nil, s.err
}
func (s *failAfterFramesStream) CloseSend() error             { return nil }
func (s *failAfterFramesStream) Context() context.Context     { return context.Background() }
func (s *failAfterFramesStream) Header() (metadata.MD, error) { return nil, nil }
func (s *failAfterFramesStream) Trailer() metadata.MD         { return nil }
func (s *failAfterFramesStream) SendMsg(any) error            { return nil }
func (s *failAfterFramesStream) RecvMsg(any) error            { return nil }

type failAfterFramesClient struct {
	vmmdpb.VmmdClient
	stream *failAfterFramesStream
}

type singleClientLookup struct{ cli vmmdpb.VmmdClient }

func (l singleClientLookup) ClientFor(context.Context, string) (vmmdpb.VmmdClient, io.Closer, bool) {
	return l.cli, io.NopCloser(nil), true
}

func (c *failAfterFramesClient) ForwardHTTPStream(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse], error) {
	return c.stream, nil
}

// TestForwarder_MidStreamFailureAbortsCommittedResponse — once the init frame
// has put a status on the wire, a bridge failure must abort the response. The
// forwarder used to append a problem document to the customer's body under
// the committed 200, producing `{"items":[1,2{"type":...}` that terminated
// cleanly and looked complete.
func TestForwarder_MidStreamFailureAbortsCommittedResponse(t *testing.T) {
	for _, code := range []codes.Code{codes.Unavailable, codes.NotFound, codes.Internal} {
		t.Run(code.String(), func(t *testing.T) {
			stream := &failAfterFramesStream{
				frames: []*vmmdpb.ForwardHTTPStreamResponse{
					{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{
						Status:  http.StatusOK,
						Headers: []*vmmdpb.Header{{Name: "Content-Type", Value: "application/json"}},
					}}},
					{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{BodyChunk: []byte(`{"items":[1,2`)}},
				},
				err: status.Error(code, "guest connection reset"),
			}
			nodes := singleClientLookup{cli: &failAfterFramesClient{stream: stream}}
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fwdOnceWithEvents(w, r, nodes, log, Target{NodeID: "n1"}, nil)
			}))
			t.Cleanup(srv.Close)
			// Silence net/http's "http: panic serving" line for the abort.
			srv.Config.ErrorLog = nil

			resp, err := srv.Client().Get(srv.URL + "/list")
			if err != nil {
				// Aborted before the buffered status line was flushed:
				// the client sees a transport error, which is the truth.
				return
			}
			defer func() { _ = resp.Body.Close() }()
			body, readErr := io.ReadAll(resp.Body)
			if strings.Contains(string(body), `"type"`) {
				t.Fatalf("problem document appended to committed %d body: %q", resp.StatusCode, body)
			}
			if readErr == nil {
				t.Fatalf("truncated body %q read back cleanly under %d; want a transport error", body, resp.StatusCode)
			}
		})
	}
}

func TestPublicRequestObservationRecordsCommittedResponseAbort(t *testing.T) {
	const appID = "11111111-1111-4111-8111-111111111111"
	const accountID = "22222222-2222-4222-8222-222222222222"
	const deploymentID = "33333333-3333-4333-8333-333333333333"
	stream := &failAfterFramesStream{
		frames: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusOK}}},
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{BodyChunk: []byte("partial")}},
		},
		err: status.Error(codes.Internal, "guest connection reset"),
	}
	backend := &fakeBackend{app: App{ID: appID, AccountID: accountID, Plan: api.PlanPro}, host: "customer.example", upstream: "node"}
	backend.AddTarget(Target{NodeID: "node", InstanceID: "44444444-4444-4444-8444-444444444444", DeploymentID: deploymentID})
	h := NewHandlerWith(backend, NewMetrics(), nopLog())
	h.requestTelemetry = makeTestRecorder()
	h.WithForwarding(ForwardingReverseProxy(singleClientLookup{cli: &failAfterFramesClient{stream: stream}}, nopLog()))
	out := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://customer.example/orders", nil)
	var abort any
	func() {
		defer func() { abort = recover() }()
		h.ServeHTTP(out, req)
	}()
	if abort != http.ErrAbortHandler || out.Code != http.StatusOK || out.Body.String() != "partial" { //nolint:errorlint // net/http compares its abort sentinel by identity.
		t.Fatalf("unexpected wire outcome: status=%d body=%q abort=%v", out.Code, out.Body, abort)
	}
	rows := h.requestTelemetry.DrainBatch(10)
	if len(rows) != 1 || rows[0].Status != http.StatusBadGateway || rows[0].DeploymentID.String() != deploymentID ||
		rows[0].Route != "GET /orders" || !rows[0].UsageOutboxed || rows[0].PlatformRefusal || rows[0].AdmittedMinute.IsZero() {
		t.Fatalf("unexpected public abort evidence: %+v", rows)
	}
}

type disconnectedBodyWriter struct{ *httptest.ResponseRecorder }

func (disconnectedBodyWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestServiceRequestObservationRecordsCommittedResponseOutcome(t *testing.T) {
	const accountID = "11111111-1111-4111-8111-111111111111"
	const appID = "22222222-2222-4222-8222-222222222222"
	const deploymentID = "33333333-3333-4333-8333-333333333333"
	for _, tc := range []struct {
		name        string
		streamErr   error
		timeout     bool
		disconnect  bool
		failedWrite bool
		session     bool
		wantStatus  int
	}{
		{name: "completed", streamErr: io.EOF, wantStatus: http.StatusOK},
		{name: "truncated", streamErr: status.Error(codes.Internal, "guest connection reset"), wantStatus: http.StatusBadGateway},
		{name: "timed out", streamErr: context.DeadlineExceeded, timeout: true, wantStatus: http.StatusGatewayTimeout},
		{name: "caller disconnected", streamErr: context.Canceled, disconnect: true},
		{name: "caller disconnected during write", streamErr: io.EOF, failedWrite: true},
		{name: "completed event stream", streamErr: io.EOF, session: true, wantStatus: http.StatusOK},
		{name: "truncated event stream", streamErr: status.Error(codes.Internal, "guest connection reset"), session: true, wantStatus: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			contentType := "application/json"
			if tc.session {
				contentType = "text/event-stream"
			}
			stream := &failAfterFramesStream{
				frames: []*vmmdpb.ForwardHTTPStreamResponse{
					{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{
						Status: http.StatusOK, Headers: []*vmmdpb.Header{{Name: "Content-Type", Value: contentType}},
					}}},
					{Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{BodyChunk: []byte("body")}},
				},
				err: tc.streamErr,
			}
			nodes := singleClientLookup{cli: &failAfterFramesClient{stream: stream}}
			forward := ForwardingReverseProxyWithEvents(nodes, nopLog(), nil)
			recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
			handler := &Handler{requestTelemetry: recorder}
			proxy := NewServiceProxy(ServiceProxyConfig{
				Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{
					{InstanceID: "target", NodeID: "node", DeploymentID: deploymentID, Port: 8080},
				}}},
				Now: func() time.Time { return now },
				Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
					return ServiceTarget{AppID: appID}, true, nil
				},
				Authorize: func(context.Context, string, string) (ServiceCaller, error) {
					return ServiceCaller{AppID: "caller", AccountID: accountID}, nil
				},
				ObserveRequest: handler.RecordServiceRequest,
				Forward: func(target Target) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						ctx, cancel := context.WithCancel(r.Context())
						defer cancel()
						if tc.timeout {
							var stop context.CancelFunc
							ctx, stop, _ = reqbudget.WithRemaining(ctx, time.Second, time.Second, "test", "service")
							defer stop()
						}
						stream.onTerminal = func() {
							now = now.Add(5 * time.Second)
							if tc.timeout {
								<-ctx.Done()
							}
							if tc.disconnect {
								cancel()
							}
						}
						forward(target).ServeHTTP(w, r.WithContext(ctx))
					})
				},
			})
			req := httptest.NewRequest(http.MethodGet, "/v1/internal/services/worker/orders", nil)
			req.Header.Set(ServiceProxyCallerAppHeader, "caller")
			out := httptest.NewRecorder()
			var dst http.ResponseWriter = out
			wantBody := "body"
			if tc.failedWrite {
				dst = disconnectedBodyWriter{out}
				wantBody = ""
			}
			var abort any
			func() {
				defer func() { abort = recover() }()
				proxy.ServeHTTP(dst, req)
			}()
			wantAbort := !errors.Is(tc.streamErr, io.EOF)
			if out.Code != http.StatusOK || out.Body.String() != wantBody || (wantAbort && abort != http.ErrAbortHandler) || (!wantAbort && abort != nil) { //nolint:errorlint // net/http compares its abort sentinel by identity.
				t.Fatalf("unexpected wire outcome: status=%d body=%q abort=%v", out.Code, out.Body, abort)
			}
			rows := recorder.DrainBatch(10)
			if tc.wantStatus == 0 {
				if len(rows) != 0 {
					t.Fatalf("caller disconnect recorded as target evidence: %+v", rows)
				}
				return
			}
			wantLatency := 5000
			if tc.session {
				wantLatency = 0
			}
			if len(rows) != 1 || rows[0].Status != tc.wantStatus || rows[0].LongLived != tc.session ||
				rows[0].Route != "GET /orders" || rows[0].DeploymentID.String() != deploymentID || rows[0].LatencyMS != wantLatency {
				t.Fatalf("unexpected target evidence: %+v", rows)
			}
		})
	}
}
