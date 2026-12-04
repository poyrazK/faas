// adr: 386
// adr: 696
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/gateway/activity"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRawUpgradeRealSocketCarriesBothDirections(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(map[bool]string{false: "after handshake", true: "buffered with handshake"}[early], func(t *testing.T) {
			tracker, err := activity.New(uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			target := Target{Port: 3000, AppID: uuid.NewString(), DeploymentID: uuid.NewString()}
			forward := WithDeploymentActivity(func(target Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					rawStreamOnceWithEvents(w, r, &upgradeWireClient{}, slog.Default(), target, nil, nil)
				})
			}, tracker)(target)
			finished := make(chan struct{})
			handshake := make(chan struct{}, 2)
			observed := make(chan struct {
				status int
				bytes  int64
			}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(finished)
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				ctx, cancelBudget, _ := reqbudget.WithRemaining(ctx, 100*time.Millisecond, 100*time.Millisecond, "upgrade", "GET:/ws")
				defer cancelBudget()
				r = r.WithContext(withRawUpgradeObservation(ctx, func(*http.Request) { handshake <- struct{}{} }))
				r.Header.Set("x-faas-instance", "wire-instance")
				recorder := &statusRecorder{ResponseWriter: w, status: 200}
				forward.ServeHTTP(recorder, r)
				observed <- struct {
					status int
					bytes  int64
				}{recorder.status, recorder.Bytes}
			}))
			defer server.Close()
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			head := []byte("GET /ws HTTP/1.1\r\nHost: wire.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
			payload := bytes.Repeat([]byte{0x82, 0xfe, 0, 0, 0xff, 0x80, 0x0d, 0x0a}, 9600)
			initial := head
			if early {
				initial = append(append([]byte(nil), head...), payload...)
			}
			if _, err := conn.Write(initial); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			response, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
			if err != nil {
				t.Fatalf("upgrade response never reached the real socket: %v", err)
			}
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode != 101 || response.Header.Get("Upgrade") != "websocket" {
				t.Fatalf("upgrade response: %d %v", response.StatusCode, response.Header)
			}
			select {
			case <-handshake:
			case <-time.After(time.Second):
				t.Fatal("upgrade was not observed while the tunnel was still open")
			}

			if got := tracker.Observe(target.AppID, target.DeploymentID); !got.CoverageKnown || got.ActiveForwards != 1 {
				t.Fatalf("101 handshake ended activity before socket close: %+v", got)
			}
			if !early {
				time.Sleep(150 * time.Millisecond)
				if _, err := conn.Write(payload); err != nil {
					t.Fatal(err)
				}
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(reader, got); err != nil {
				t.Fatalf("upgraded bytes did not round trip: %v", err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatal("upgraded binary bytes changed")
			}
			if got := tracker.Observe(target.AppID, target.DeploymentID); !got.CoverageKnown || got.ActiveForwards != 1 {
				t.Fatalf("long-lived raw pump dropped activity: %+v", got)
			}
			_ = conn.Close()
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("client disconnect did not cancel the RPC and handler")
			}
			select {
			case <-handshake:
				t.Fatal("upgrade was observed twice")
			default:
			}

			if got := <-observed; got.status != 101 || got.bytes != int64(len(payload)) {
				t.Fatalf("recorded upgrade status/bytes = %+v", got)
			}
			if got := tracker.Observe(target.AppID, target.DeploymentID); !got.CoverageKnown || got.ActiveForwards != 0 || got.ActivityVersion != 3 {
				t.Fatalf("socket disconnect retained activity: %+v", got)
			}
		})
	}
}

func TestRawUpgradeRequiresSocketOwnership(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	writer := httptest.NewRecorder()
	rawStreamOnceWithEvents(writer, request, &upgradeWireClient{}, slog.Default(), Target{Port: 3000}, nil, nil)
	if writer.Code != http.StatusBadGateway || writer.Header().Get("Upgrade") != "" {
		t.Fatalf("unsupported writer must refuse an upgrade: %d %v", writer.Code, writer.Header())
	}
}

func TestRawUpgradeFallbackRecordsTerminalHTTPOutcome(t *testing.T) {
	appID, accountID, deploymentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const body = "fallback body"
	for _, tc := range []struct {
		name        string
		method      string
		wireStatus  int32
		framing     *vmmdpb.Header
		wireBody    string
		wantBody    string
		terminalErr error
		wantAbort   bool
	}{
		{name: "completed", wireStatus: http.StatusOK, wireBody: body, wantBody: body},
		{name: "interrupted", wireStatus: http.StatusOK, wireBody: body, wantBody: body, wantAbort: true,
			terminalErr: status.Error(codes.Internal, "guest connection reset")},
		{name: "short content length", wireStatus: http.StatusOK, wireBody: body, wantBody: body, wantAbort: true,
			framing: &vmmdpb.Header{Name: "Content-Length", Value: "20"}},
		{name: "missing final chunk", wireStatus: http.StatusOK, wireBody: "d\r\n" + body + "\r\n", wantBody: body, wantAbort: true,
			framing: &vmmdpb.Header{Name: "Transfer-Encoding", Value: "chunked"}},
		{name: "completed chunked", wireStatus: http.StatusOK, wireBody: "d\r\n" + body + "\r\n0\r\n\r\n", wantBody: body,
			framing: &vmmdpb.Header{Name: "Transfer-Encoding", Value: "chunked"}},
		{name: "head response", method: http.MethodHead, wireStatus: http.StatusOK,
			framing: &vmmdpb.Header{Name: "Content-Length", Value: "20"}},
		{name: "not modified", wireStatus: http.StatusNotModified,
			framing: &vmmdpb.Header{Name: "Content-Length", Value: "20"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := func(target Target) http.Handler {
				headers := []*vmmdpb.Header{{Name: "Content-Type", Value: "text/plain"}}
				if tc.framing != nil {
					headers = append(headers, tc.framing)
				}
				stream := &queuedInitStream[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse]{
					frames: []*vmmdpb.ForwardRawResponse{
						{Frame: &vmmdpb.ForwardRawResponse_Init{Init: &vmmdpb.ForwardRawResponseInit{
							Status: tc.wireStatus, Headers: headers,
						}}},
						{Frame: &vmmdpb.ForwardRawResponse_BodyChunk{BodyChunk: []byte(tc.wireBody)}},
					},
					terminalErr: tc.terminalErr,
				}
				return ForwardingRawReverseProxy(singleClientLookup{cli: &stubVmmdClient{rawStream: stream}}, nopLog(), nil)(target)
			}
			recorder := makeTestRecorder()
			check := func(t *testing.T, handler http.Handler, uri string) {
				t.Helper()
				method := tc.method
				if method == "" {
					method = http.MethodGet
				}
				req := httptest.NewRequest(method, uri, nil)
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
				req.Header.Set(ServiceProxyCallerAppHeader, "caller")
				w := httptest.NewRecorder()
				var abort any
				func() {
					defer func() { abort = recover() }()
					handler.ServeHTTP(w, req)
				}()
				var wantAbort any
				wantStatus := int(tc.wireStatus)
				if tc.wantAbort {
					wantAbort = http.ErrAbortHandler
					wantStatus = http.StatusBadGateway
				}
				if abort != wantAbort || w.Code != int(tc.wireStatus) || w.Body.String() != tc.wantBody {
					t.Fatalf("unexpected fallback wire outcome: abort=%v status=%d body=%q", abort, w.Code, w.Body)
				}
				rows := recorder.DrainBatch(10)
				if len(rows) != 1 || rows[0].Status != wantStatus || rows[0].LongLived || rows[0].PlatformRefusal ||
					rows[0].DeploymentID.String() != deploymentID {
					t.Fatalf("unexpected fallback outcome: %+v", rows)
				}
			}

			t.Run("public", func(t *testing.T) {
				backend := &fakeBackend{app: App{ID: appID, AccountID: accountID, Plan: api.PlanPro, WebSocketEnabled: true}, host: "customer.example", upstream: "node"}
				backend.AddTarget(Target{NodeID: "node", InstanceID: uuid.NewString(), DeploymentID: deploymentID, Port: 3000})
				h := NewHandlerWith(backend, NewMetrics(), nopLog()).WithRawForwarding(raw)
				h.requestTelemetry = recorder
				check(t, h, "http://customer.example/ws")
			})
			t.Run("internal", func(t *testing.T) {
				h := &Handler{requestTelemetry: recorder}
				proxy := NewServiceProxy(ServiceProxyConfig{
					Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{
						{InstanceID: "socket-instance", NodeID: "node", DeploymentID: deploymentID, Port: 3000},
					}}},
					Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
						return ServiceTarget{AppID: appID, WebSocketEnabled: true}, true, nil
					},
					Authorize: func(context.Context, string, string) (ServiceCaller, error) {
						return ServiceCaller{AppID: "caller", AccountID: accountID}, nil
					},
					ObserveRequest: h.RecordServiceRequest,
					Forward:        raw,
					RawForward:     raw,
				})
				check(t, proxy, "/v1/internal/services/worker/ws")
			})
		})
	}
}

type failedUpgradeWriter struct {
	*httptest.ResponseRecorder
	attempts int
}

func (w *failedUpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.attempts++
	return nil, nil, io.ErrClosedPipe
}

func TestFailedRawUpgradeHandoffDoesNotRecordSuccess(t *testing.T) {
	appID, accountID, deploymentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	raw := func(target Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawStreamOnceWithEvents(w, r, &upgradeWireClient{}, nopLog(), target, nil, nil)
		})
	}
	serveFailedHandoff := func(t *testing.T, handler http.Handler, path string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set(ServiceProxyCallerAppHeader, "caller")
		writer := &failedUpgradeWriter{ResponseRecorder: httptest.NewRecorder()}
		abort := func() (recovered any) {
			defer func() { recovered = recover() }()
			handler.ServeHTTP(writer, req)
			return nil
		}()
		if writer.attempts != 1 || abort != http.ErrAbortHandler || writer.Body.Len() != 0 { //nolint:errorlint // net/http compares its abort sentinel by identity.
			t.Fatalf("failed handoff must abort the staged upgrade: attempts=%d abort=%v body=%q", writer.attempts, abort, writer.Body)
		}
	}

	t.Run("public gateway", func(t *testing.T) {
		backend := &fakeBackend{app: App{ID: appID, AccountID: accountID, Plan: api.PlanPro, WebSocketEnabled: true}, host: "customer.example", upstream: "node"}
		backend.AddTarget(Target{NodeID: "node", InstanceID: uuid.NewString(), DeploymentID: deploymentID, Port: 3000})
		h := NewHandlerWith(backend, NewMetrics(), nopLog()).WithRawForwarding(raw)
		h.requestTelemetry = makeTestRecorder()
		serveFailedHandoff(t, h, "http://customer.example/ws")
		rows := h.requestTelemetry.DrainBatch(10)
		if len(rows) != 1 || rows[0].Status != http.StatusBadGateway || rows[0].LongLived || !rows[0].PlatformRefusal {
			t.Fatalf("failed handoff must be excluded from release comparisons: %+v", rows)
		}
	})

	t.Run("internal service", func(t *testing.T) {
		const instanceID = "socket-instance"
		now := time.Unix(100, 0)
		config := circuit.DefaultConfig()
		config.MinRequests, config.FailureThreshold, config.OpenDuration = 1, 1, time.Second
		breaker := circuit.NewGroup(config, func() time.Time { return now })
		key := serviceProxyEndpointKey(appID, instanceID)
		breaker.Failure(key)
		now = now.Add(2 * time.Second)
		h := &Handler{requestTelemetry: makeTestRecorder()}
		proxy := NewServiceProxy(ServiceProxyConfig{
			Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{
				{InstanceID: instanceID, NodeID: "node", DeploymentID: deploymentID, Port: 3000},
			}}},
			Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
				return ServiceTarget{AppID: appID, WebSocketEnabled: true}, true, nil
			},
			Authorize: func(context.Context, string, string) (ServiceCaller, error) {
				return ServiceCaller{AppID: "caller", AccountID: accountID}, nil
			},
			ObserveRequest: h.RecordServiceRequest,
			Forward:        raw,
			RawForward:     raw,
			Breaker:        breaker,
		})
		serveFailedHandoff(t, proxy, "/v1/internal/services/worker/ws")
		if rows := h.requestTelemetry.DrainBatch(10); len(rows) != 0 {
			t.Fatalf("failed handoff published an internal service outcome: %+v", rows)
		}
		if breaker.State(key) != circuit.StateHalfOpen || !breaker.Allow(key) {
			t.Fatal("failed handoff should release its half-open probe without closing the breaker")
		}
	})
}

func TestRawUpgradeUsageRefusalStaysHTTP(t *testing.T) {
	usage := newUsageCommitFixture(t, http.MethodGet, 1, true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decisionCtx := withTrafficDecision(r.Context(), false)
		r = r.WithContext(withRawUpgradeObservation(decisionCtx, func(*http.Request) { t.Error("a refused upgrade was observed as accepted") }))
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK, request: r, usage: usage.holder}
		defer abortUnrecordedResponse(usage.holder, recorder)
		rawStreamOnceWithEvents(recorder, r, &upgradeWireClient{}, slog.Default(), Target{Port: 3000}, nil, nil)
		decision := trafficDecisionEvidence(decisionCtx, recorder.status, false)
		if recorder.status != http.StatusServiceUnavailable || !decision.platformRefusal(recorder.status) {
			t.Errorf("refused upgrade was attributed to the guest: status %d, decision %+v", recorder.status, decision)
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Upgrade") != "" {
		t.Fatalf("client received %d %v, want ordinary 503", response.StatusCode, response.Header)
	}
}

type upgradeWireClient struct{ stubVmmdClient }

func (*upgradeWireClient) ForwardRawStream(ctx context.Context, _ ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse], error) {
	return &upgradeWireStream{ctx: ctx, responses: make(chan *vmmdpb.ForwardRawResponse, 16)}, nil
}

type upgradeWireStream struct {
	grpc.ClientStream
	ctx       context.Context
	responses chan *vmmdpb.ForwardRawResponse
	headSent  bool
}

func (s *upgradeWireStream) Context() context.Context { return s.ctx }
func (*upgradeWireStream) CloseSend() error           { return nil }
func (s *upgradeWireStream) Send(request *vmmdpb.ForwardRawRequest) error {
	if request.GetInit() != nil {
		return nil
	}
	var response *vmmdpb.ForwardRawResponse
	if !s.headSent {
		s.headSent = true
		response = &vmmdpb.ForwardRawResponse{Frame: &vmmdpb.ForwardRawResponse_Init{Init: &vmmdpb.ForwardRawResponseInit{
			Status: 101, Headers: []*vmmdpb.Header{{Name: "Connection", Value: "Upgrade"}, {Name: "Upgrade", Value: "websocket"}},
		}}}
	} else {
		response = &vmmdpb.ForwardRawResponse{Frame: &vmmdpb.ForwardRawResponse_BodyChunk{BodyChunk: append([]byte(nil), request.GetBodyChunk()...)}}
	}
	select {
	case s.responses <- response:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}
func (s *upgradeWireStream) Recv() (*vmmdpb.ForwardRawResponse, error) {
	select {
	case response := <-s.responses:
		return response, nil
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}
