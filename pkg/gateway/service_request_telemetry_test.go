// adr: 429
package gateway

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/chaos"
)

func TestServiceRequestObservationUsesCompletedOutcomeAndAuthoritativeIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		status, observedStatus        int
		handled, scenario, appTimeout bool
		grpcStatus                    *string
		grpcResponseType              string
	}{
		{"guest success", 200, 200, true, true, false, nil, ""},
		{"guest error", 503, 503, true, true, false, nil, ""},
		{"production guest", 200, 200, true, false, false, nil, ""},
		{"platform error", 503, 503, false, true, false, nil, ""},
		{"target timeout", 504, 504, false, true, true, nil, ""},
		{"unattributed timeout", 504, 504, false, true, false, nil, ""},
		{"successful gRPC", 200, 200, true, false, false, new("0"), "application/grpc"},
		{"missing gRPC status", 200, 502, true, false, false, new(""), "application/grpc"},
		{"malformed gRPC status", 200, 502, true, false, false, new("invalid"), "application/grpc"},
		{"wrong gRPC response content type", 200, 502, true, false, false, new(""), "text/html"},
		{"gRPC received HTTP no content", 204, 502, true, false, false, new(""), ""},
		{"HTTP no content", 204, 204, true, false, false, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountID, appID, deploymentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			at := time.Date(2026, 10, 2, 3, 1, 17, 123000000, time.UTC)
			now := at
			recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
			handler := &Handler{requestTelemetry: recorder}
			endpoint := ServiceEndpoint{InstanceID: "selected-instance", NodeID: "selected-node", DeploymentID: deploymentID, CommitSHA: "selected-commit", Port: 8080}
			provider := &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{endpoint}}}
			proxy := NewServiceProxy(ServiceProxyConfig{
				Provider: provider, Now: func() time.Time { return now }, ObserveRequest: handler.RecordServiceRequest,
				Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
					runID := ""
					if tc.scenario {
						runID = "verified-run"
					}
					return ServiceTarget{AppID: appID, ScenarioTestRunID: runID}, true, nil
				},
				Authorize: func(context.Context, string, string) (ServiceCaller, error) {
					return ServiceCaller{AppID: "verified-caller", AccountID: accountID}, nil
				},
				Forward: func(target Target) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if tc.handled {
							recordForwardedFirstByte(r.Context())
						}
						if tc.appTimeout {
							markAppBudgetExpired(r)
						}
						if tc.grpcResponseType != "" {
							w.Header().Set("Content-Type", tc.grpcResponseType)
						}
						w.WriteHeader(tc.status)
						if tc.grpcStatus != nil && *tc.grpcStatus != "" {
							w.Header().Set(http.TrailerPrefix+"Grpc-Status", *tc.grpcStatus)
						}
						now = at.Add(5 * time.Second)
						if tc.status != http.StatusNoContent {
							_, _ = io.WriteString(w, "response")
						}
					})
				},
			})
			method := http.MethodGet
			if tc.grpcStatus != nil {
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, "/v1/internal/services/worker/private-secret?credential=secret", nil)
			if tc.grpcStatus != nil {
				req.Header.Set("Content-Type", "application/grpc")
			}
			req.Header.Set(ServiceProxyCallerAppHeader, "verified-caller")
			req.Header.Set("x-faas-instance", "spoofed-instance")
			req.Header.Set("x-faas-account", uuid.NewString())
			req.Header.Set("x-gregale-test-run-id", "spoofed-run")
			proxy.ServeHTTP(httptest.NewRecorder(), req)
			rows := recorder.DrainBatch(10)
			if !tc.handled && !tc.appTimeout {
				if len(rows) != 0 {
					t.Fatalf("platform response created handled evidence: %+v", rows)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("rows=%+v", rows)
			}
			row := rows[0]
			if row.AccountID.String() != accountID || row.AppID.String() != appID || row.DeploymentID.String() != deploymentID || row.InstanceID != endpoint.InstanceID || row.NodeID != endpoint.NodeID || row.CommitSHA != endpoint.CommitSHA || row.Status != tc.observedStatus {
				t.Fatalf("lost authoritative target identity: %+v", row)
			}
			wantRoute := method + " /private-secret"
			if tc.appTimeout {
				wantRoute = otherRouteLabel
			}
			if row.Route != wantRoute || row.ConsumerID != "" || row.PlatformTenantID != "" || !row.UsageOutboxed || row.EventID == uuid.Nil || row.Count != 1 || row.preserveExact != tc.scenario || !row.ReceivedAt.Equal(at) || row.LatencyMS != 5000 {
				t.Fatalf("privacy/accounting/scenario contract: %+v", row)
			}
		})
	}
}

func TestServiceRequestTelemetryMarksExplicitDeployment(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
	handler := &Handler{requestTelemetry: recorder}
	provider := &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{
		{InstanceID: "stable", NodeID: "node-1", DeploymentID: overrideStableID, Port: 8080, trafficKnown: true, trafficPercent: 100},
		{InstanceID: "canary", NodeID: "node-1", DeploymentID: overrideCandidateID, Port: 8080, trafficKnown: true},
	}}}
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: provider, ObserveRequest: handler.RecordServiceRequest,
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "app-client", AccountID: accountID}, nil
		},
		ValidateDeployment: func(_ context.Context, app, deployment string) (bool, error) {
			return app == appID && deployment == overrideCandidateID, nil
		},
		Forward: func(Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordForwardedFirstByte(r.Context())
				w.WriteHeader(http.StatusOK)
			})
		},
	})
	for _, sample := range []struct {
		override   []string
		deployment string
		pinned     bool
	}{
		{deployment: overrideStableID},
		{override: []string{overrideCandidateID}, deployment: overrideCandidateID, pinned: true},
	} {
		response := overrideServiceRequest(proxy, sample.override...)
		rows := recorder.DrainBatch(4)
		if response.Code != http.StatusOK || len(rows) != 1 || rows[0].Route != "GET /health" ||
			rows[0].DeploymentID.String() != sample.deployment || rows[0].DeploymentPinned != sample.pinned || rows[0].AdmittedMinute.IsZero() {
			t.Fatalf("internal service telemetry for %s, want pinned=%v: status %d, rows %+v", sample.deployment, sample.pinned, response.Code, rows)
		}
	}
}

type stagingServiceRoutePins string

func (project stagingServiceRoutePins) RouteLabelPin(_ context.Context, app App, route string) RouteLabelPin {
	if app.ProjectID == string(project) && app.Scope == "staging" && route == "GET /checkout" {
		return RouteLabelBudgetPin
	}
	return RouteLabelUnpinned
}

func TestServiceRequestTelemetryPrefersScopedRouteBudget(t *testing.T) {
	accountID, appID, projectID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
	handler := (&Handler{requestTelemetry: recorder}).WithRouteLabelPins(stagingServiceRoutePins(projectID))
	proxy := NewServiceProxy(ServiceProxyConfig{ObserveRequest: handler.RecordServiceRequest})
	for _, sample := range []struct {
		callerEnvironment string
		bindingScope      string
		wantLabel         string
	}{
		{callerEnvironment: "staging", wantLabel: "GET /checkout"},
		{bindingScope: "staging", wantLabel: "GET /checkout"},
		{callerEnvironment: "production", wantLabel: otherRouteLabel},
	} {
		set := newRouteLabelSetWithCap(1)
		set.admit("GET /busy")
		handler.routeSets.Store(appID, set)
		req := httptest.NewRequest(http.MethodGet, "/checkout", nil)
		target := ServiceTarget{AppID: appID, ProjectID: projectID, Scope: sample.bindingScope}
		req = req.WithContext(context.WithValue(req.Context(), pinnedServicePolicyKey{}, pinnedServicePolicy{
			snapshot: ServicePolicySnapshot{Target: target, Routing: &ServiceRoutingSnapshot{CallerEnvironment: sample.callerEnvironment}},
		}))
		req, observe := proxy.withServiceRequestObservation(req, target, ServiceCaller{AccountID: accountID},
			ServiceEndpoint{InstanceID: "selected", DeploymentID: uuid.NewString()}, false)
		recordForwardedFirstByte(req.Context())
		observe(req, http.StatusOK, time.Time{})
		rows := recorder.DrainBatch(4)
		if len(rows) != 1 || rows[0].Route != sample.wantLabel {
			t.Fatalf("telemetry label for caller environment %q and binding scope %q = %+v, want %q",
				sample.callerEnvironment, sample.bindingScope, rows, sample.wantLabel)
		}
	}
}

func TestServiceRequestObservationPublishedWhenEventStreamCloses(t *testing.T) {
	observed := make(chan ServiceRequestObservation, 2)
	headersWritten := make(chan struct{})
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	done := make(chan struct{})
	appID := uuid.NewString()
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{{InstanceID: "stream-instance", NodeID: "node-1", Port: 8080}}}},
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller", AccountID: uuid.NewString()}, nil
		},
		ObserveRequest: func(r *http.Request, o ServiceRequestObservation) {
			if !trafficDecisionEvidence(r.Context(), o.Status, false).longLived(false) {
				t.Error("event stream observation was included in the latency cohort")
			}
			observed <- o
		},
		Forward: func(Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordForwardedFirstByte(r.Context())
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(200)
				close(headersWritten)
				<-release
			})
		},
	})
	req := httptest.NewRequest("GET", "/v1/internal/services/worker/stream", nil)
	req.Header.Set(ServiceProxyCallerAppHeader, "caller")
	go func() { defer close(done); proxy.ServeHTTP(httptest.NewRecorder(), req) }()
	defer func() { finish(); <-done }()
	select {
	case <-headersWritten:
	case <-time.After(2 * time.Second):
		t.Fatal("event stream did not write its headers")
	}
	select {
	case o := <-observed:
		t.Fatalf("event stream recorded before completion: %+v", o)
	default:
	}
	finish()
	<-done
	if len(observed) != 1 {
		t.Fatalf("completed event stream recorded %d outcomes", len(observed))
	}
	if o := <-observed; o.Target.InstanceID != "stream-instance" || o.Status != http.StatusOK {
		t.Fatalf("observation=%+v", o)
	}
}

func TestServiceRequestObservationDoesNotCarryFirstByteAcrossRetries(t *testing.T) {
	appID := uuid.NewString()
	var observations []ServiceRequestObservation
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{{InstanceID: "guest-error", NodeID: "node-1", Port: 8080}, {InstanceID: "transport-error", NodeID: "node-1", Port: 8080}}}},
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller"}, nil
		},
		ObserveRequest: func(_ *http.Request, o ServiceRequestObservation) { observations = append(observations, o) },
		Forward: func(target Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if target.InstanceID == "guest-error" {
					recordForwardedFirstByte(r.Context())
				}
				markStaleTarget(r.Context())
				w.WriteHeader(503)
			})
		},
	})
	req := httptest.NewRequest("GET", "/v1/internal/services/worker/", nil)
	req.Header.Set(ServiceProxyCallerAppHeader, "caller")
	proxy.ServeHTTP(httptest.NewRecorder(), req)
	if len(observations) != 1 || observations[0].Target.InstanceID != "guest-error" {
		t.Fatalf("observations=%+v", observations)
	}
}

func TestScenarioRequestTelemetryPreservesExactTimeAndStableEvents(t *testing.T) {
	base := makeCollapseRow(uuid.New(), uuid.New(), uuid.New(), otherRouteLabel, "GET", 200, 17, false, "", time.Date(2026, 10, 2, 3, 1, 17, 0, time.UTC))
	first, second := base, base
	first.EventID, second.EventID = uuid.New(), uuid.New()
	first.InstanceID, second.InstanceID = "instance-a", "instance-b"
	first.preserveExact, second.preserveExact = true, true
	second.ReceivedAt = first.ReceivedAt.Add(150 * time.Millisecond)
	ordinary := base
	ordinary.EventID = uuid.New()
	rows := collapseRequestTelemetry([]RequestTelemetryRow{first, second, ordinary, ordinary})
	if len(rows) != 3 || rows[0].EventID != first.EventID || rows[1].EventID != second.EventID || !rows[0].ReceivedAt.Equal(first.ReceivedAt) || !rows[1].ReceivedAt.Equal(second.ReceivedAt) || rows[0].LatencyMS != 17 || rows[0].Count != 1 || rows[1].InstanceID != second.InstanceID {
		t.Fatalf("scenario evidence was collapsed: %+v", rows)
	}
	if rows[2].Count != 2 || !rows[2].ReceivedAt.Equal(base.ReceivedAt.Truncate(time.Minute)) || rows[2].LatencyMS != 20 {
		t.Fatalf("ordinary aggregation changed: %+v", rows[2])
	}
	retry := collapseRequestTelemetry(rows)
	if retry[0].EventID != first.EventID || retry[1].EventID != second.EventID || !retry[1].ReceivedAt.Equal(second.ReceivedAt) {
		t.Fatalf("retry changed evidence: %+v", retry)
	}
}

func TestServiceRequestTelemetryRejectsInvalidIdentity(t *testing.T) {
	valid := ServiceRequestObservation{AccountID: uuid.NewString(), Target: Target{AppID: uuid.NewString(), DeploymentID: uuid.NewString(), InstanceID: "selected"}, Status: 200, ReceivedAt: time.Now()}
	for _, tc := range []struct {
		name   string
		change func(*ServiceRequestObservation)
	}{
		{"account", func(o *ServiceRequestObservation) { o.AccountID = "spoof" }},
		{"app", func(o *ServiceRequestObservation) { o.Target.AppID = uuid.Nil.String() }},
		{"deployment", func(o *ServiceRequestObservation) { o.Target.DeploymentID = "spoof" }},
		{"instance", func(o *ServiceRequestObservation) { o.Target.InstanceID = "" }},
		{"time", func(o *ServiceRequestObservation) { o.ReceivedAt = time.Time{} }},
		{"status", func(o *ServiceRequestObservation) { o.Status = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
			o := valid
			tc.change(&o)
			(&Handler{requestTelemetry: recorder}).RecordServiceRequest(httptest.NewRequest("GET", "/", nil), o)
			if recorder.PendingCount() != 0 {
				t.Fatal("invalid identity reached recorder")
			}
		})
	}
}

func TestServiceRequestObservationRejectsSyntheticChaosResponse(t *testing.T) {
	appID := uuid.NewString()
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: &serviceProxyProvider{},
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID, ScenarioTestRunID: "verified-run"}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller"}, nil
		},
		ResolveChaos: func(context.Context, string, string, string) (chaos.Lease, error) {
			return chaos.Lease{ExpiresAt: time.Now().Add(time.Minute), Rules: []chaos.Rule{{From: "caller", To: "worker", Kind: chaos.KindHTTPStatus, Percent: 100, StatusCode: 503}}}, nil
		},
		Forward:        func(Target) http.Handler { t.Fatal("synthetic chaos forwarded to guest"); return nil },
		ObserveRequest: func(*http.Request, ServiceRequestObservation) { t.Fatal("synthetic fault became handled evidence") },
	})
	req := httptest.NewRequest("GET", "/v1/internal/services/worker/", nil)
	req.Header.Set(ServiceProxyCallerAppHeader, "caller")
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, req)
	if response.Code != 503 || response.Header().Get("X-Gregale-Chaos-Injected") != chaos.KindHTTPStatus {
		t.Fatalf("response=%d/%v", response.Code, response.Header())
	}
}

func TestServiceRequestObservationMarksActualWake(t *testing.T) {
	appID := uuid.NewString()
	provider := &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID}}
	var observed []ServiceRequestObservation
	wakes := 0
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: provider,
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller"}, nil
		},
		Wake: func(context.Context, string) error {
			wakes++
			provider.snapshot.Endpoints = []ServiceEndpoint{{InstanceID: "woken-instance", NodeID: "node-1", Port: 8080}}
			return nil
		},
		ObserveRequest: func(_ *http.Request, o ServiceRequestObservation) { observed = append(observed, o) },
		Forward: func(Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordForwardedFirstByte(r.Context())
				w.WriteHeader(200)
			})
		},
	})
	for range 2 {
		req := httptest.NewRequest("GET", "/v1/internal/services/worker/", nil)
		req.Header.Set(ServiceProxyCallerAppHeader, "caller")
		proxy.ServeHTTP(httptest.NewRecorder(), req)
	}
	if wakes != 1 || len(observed) != 2 || !observed[0].ColdBoot || observed[1].ColdBoot {
		t.Fatalf("wakes=%d observations=%+v", wakes, observed)
	}
}

// A call that restored its target names the wake it started or joined, and
// carries the runtime's reported execution time, so the trace view can split
// the hop into restore and app time.
func TestServiceRequestObservationCarriesWakeAndGuestEvidence(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	admitted := time.Date(2026, 12, 3, 11, 2, 59, 0, time.UTC)
	now := admitted
	provider := &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID}}
	recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true}, nopLog())
	handler := &Handler{requestTelemetry: recorder}
	var observed []ServiceRequestObservation
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: provider,
		Now:      func() time.Time { return now },
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller", AccountID: accountID}, nil
		},
		Wake: func(ctx context.Context, _ string) error {
			now = now.Add(5 * time.Second)
			recordServiceWakeID(ctx, "wake-1")
			recordServiceWakeID(ctx, "wake-2") // the first wake is the call's
			provider.snapshot.Endpoints = []ServiceEndpoint{{InstanceID: "woken-instance", NodeID: "node-1", Port: 8080}}
			return nil
		},
		ObserveRequest: func(r *http.Request, o ServiceRequestObservation) {
			observed = append(observed, o)
			handler.RecordServiceRequest(r, o)
		},
		Forward: func(Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordGuestExecutionEvidence(r.Context(), "X-Faas-Guest-Duration-Ms", "42")
				recordGuestExecutionEvidence(r.Context(), "X-Faas-Guest-Runtime", "node22")
				recordForwardedFirstByte(r.Context())
				w.WriteHeader(200)
			})
		},
	})
	for range 2 {
		req := httptest.NewRequest("GET", "/v1/internal/services/worker/", nil)
		req.Header.Set(ServiceProxyCallerAppHeader, "caller")
		proxy.ServeHTTP(httptest.NewRecorder(), req)
	}
	if len(observed) != 2 || observed[0].WakeID != "wake-1" || observed[0].Guest.DurationMS != 42 || observed[0].Guest.Runtime != "node22" {
		t.Fatalf("cold call observation = %+v", observed)
	}
	if observed[1].ColdBoot || observed[1].WakeID != "" || observed[1].Guest.DurationMS != 42 {
		t.Fatalf("warm call must carry guest evidence but no wake: %+v", observed[1])
	}
	rows := recorder.DrainBatch(10)
	if len(rows) != 2 || rows[0].WakeID != "wake-1" || rows[0].GuestDurationMS != 42 || rows[0].GuestRuntime != "node22" || rows[1].WakeID != "" {
		t.Fatalf("rows = %+v", rows)
	}
	if !rows[0].AdmittedMinute.Equal(admitted.Truncate(time.Minute)) || !rows[0].ReceivedAt.Equal(now) ||
		!rows[1].AdmittedMinute.Equal(now.Truncate(time.Minute)) {
		t.Fatalf("a wake must preserve the original admission minute: %+v", rows)
	}
}

// ADR-1138: an inferred trace id must never merge with a propagated one, or
// the row would carry the wrong mark.
func TestCollapseKeepsInferredTracesApart(t *testing.T) {
	base := RequestTelemetryRow{AccountID: uuid.New(), AppID: uuid.New(), Route: otherRouteLabel, Method: "GET", Status: http.StatusOK,
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", ReceivedAt: time.Unix(1_800_000_000, 0), Count: 1}
	inferred := base
	inferred.TraceInferred = true
	out := collapseRequestTelemetry([]RequestTelemetryRow{base, inferred, inferred})
	if len(out) != 2 || out[0].TraceInferred || out[0].Count != 1 || !out[1].TraceInferred || out[1].Count != 2 {
		t.Fatalf("collapsed = %+v", out)
	}
}

func TestServiceWakeRecorderNeedsAServiceCall(t *testing.T) {
	recordServiceWakeID(context.Background(), "wake-1") // no recorder: a no-op
	if got := serviceWakeIDFrom(context.Background()); got != "" {
		t.Fatalf("wake id without a recorder = %q", got)
	}
	r := withServiceWakeRecorder(httptest.NewRequest("GET", "/", nil))
	recordServiceWakeID(r.Context(), "")
	if got := serviceWakeIDFrom(r.Context()); got != "" {
		t.Fatalf("an empty wake id was recorded: %q", got)
	}
}

func TestServiceRequestObservationOnRealUpgradeSocketBeforeDisconnect(t *testing.T) {
	appID := uuid.NewString()
	observed := make(chan ServiceRequestObservation, 1)
	finished := make(chan struct{})
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: appID, Endpoints: []ServiceEndpoint{{InstanceID: "socket-instance", NodeID: "node-1", Port: 8080}}}},
		Resolve: func(context.Context, string, string) (ServiceTarget, bool, error) {
			return ServiceTarget{AppID: appID, WebSocketEnabled: true}, true, nil
		},
		Authorize: func(context.Context, string, string) (ServiceCaller, error) {
			return ServiceCaller{AppID: "caller"}, nil
		},
		Forward: func(Target) http.Handler {
			return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("upgrade used ordinary forwarding") })
		},
		RawForward: func(target Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rawStreamOnceWithEvents(w, r, &upgradeWireClient{}, slog.Default(), target, nil, nil)
			})
		},
		ObserveRequest: func(_ *http.Request, o ServiceRequestObservation) { observed <- o },
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(finished); proxy.ServeHTTP(w, r) }))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET /v1/internal/services/worker/socket HTTP/1.1\r\nHost: localhost\r\nX-Faas-Caller-App: caller\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 101 {
		t.Fatalf("upgrade=%d", response.StatusCode)
	}
	select {
	case o := <-observed:
		if o.Status != 101 || o.Target.InstanceID != "socket-instance" {
			t.Fatalf("observation=%+v", o)
		}
	case <-time.After(time.Second):
		t.Fatal("upgrade evidence waited for socket EOF")
	}
	select {
	case <-finished:
		t.Fatal("socket ended before evidence")
	default:
	}
	if _, err := conn.Write([]byte("binary-roundtrip")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("binary-roundtrip"))
	if _, err := io.ReadFull(reader, got); err != nil || string(got) != "binary-roundtrip" {
		t.Fatalf("roundtrip=%q/%v", got, err)
	}
	_ = conn.Close()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("socket disconnect did not cancel forwarding")
	}
}
