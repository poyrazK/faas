// adr: 127
// handler_request_telemetry_test.go — proves the Handler.observe
// → recorder wiring (ADR-127) emits a row end-to-end without going
// through the gateway's ServeHTTP / fakeBackend scaffolding.
//
// Why a focused test: the existing handler_test.go suite uses
// string-shaped IDs ("app-1", "acct-1") that aren't valid UUIDs —
// perfect for the legacy observe paths, but withAppAndAccount's
// parseUUID round-trip returns the zero UUID and the recorder
// drops the row. Exercising observe directly lets the test use
// real UUIDs to assert the recorder-side state machine.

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

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/usageoutbox"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// makeTestRecorder constructs a production-shaped recorder with the
// kill-switch off + a quiet logger.
func makeTestRecorder() *requestTelemetryRecorder {
	return NewRequestTelemetryRecorder(RequestTelemetryConfig{
		Enabled:  true,
		RingSize: 64,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestHandlerObserveRecordsUsageWithDebuggerDisabled(t *testing.T) {
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{usageOutbox: q}
	acct, app, consumer, tenant := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	r := httptest.NewRequest(http.MethodGet, "/items", nil)
	r = withAppAndAccount(r, acct, app)
	r = r.WithContext(authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{ID: consumer.String(), AppID: app.String()}))
	r = r.WithContext(withAuthenticated(r.Context(), Authenticated{ConsumerID: consumer.String(), PlatformTenantID: tenant.String()}))
	// A guest-authored 503 is billable; see
	// TestHandlerObserveDoesNotBillPlatformFailures for gateway failures.
	guestResponse := &firstByteRecorder{}
	guestResponse.record(time.Now())
	r = r.WithContext(WithFirstByteRecorder(r.Context(), guestResponse))
	h.observe(r, 503, app.String(), string(api.PlanPro), false, Target{})
	item, ok, err := q.Next()
	if err != nil || !ok {
		t.Fatalf("usage item ok=%t err=%v", ok, err)
	}
	if item.Event.PlatformTenantID != tenant.String() || item.Event.ConsumerID != consumer.String() || item.Event.ErrorCount != 1 || item.Event.BillableUnits != 1 {
		t.Fatalf("usage event=%+v", item.Event)
	}
}

// adr: 239
func TestHandlerAttributesAnonymousVerifiedSurfaceOnce(t *testing.T) {
	accountID, appID, tenantID, surfaceID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get(api.PlatformTenantIDHeader)))
	}))
	t.Cleanup(upstream.Close)
	backend := &fakeBackend{app: App{ID: appID, AccountID: accountID, Plan: api.PlanPro,
		ConsumerAuthMode: api.ConsumerAuthModeOptional, RoutedSurfaceID: surfaceID, PlatformTenantID: tenantID},
		host: "customer.example", upstream: upstream.Listener.Addr().String()}
	backend.AddTarget(Target{NodeID: upstream.Listener.Addr().String(), InstanceID: uuid.NewString()})
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWith(backend, NewMetrics(), nil)
	h.usageOutbox = q
	r := httptest.NewRequest(http.MethodGet, "http://customer.example/", nil)
	r.Header.Set(api.PlatformTenantIDHeader, "forged")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.String() != tenantID {
		t.Fatalf("status=%d body=%q, want tenant %q", w.Code, w.Body.String(), tenantID)
	}
	item, ok, err := q.Next()
	if err != nil || !ok || item.Event.PlatformTenantID != tenantID || item.Event.PlatformTenantSurfaceID != surfaceID || item.Event.ConsumerID != "" {
		t.Fatalf("surface usage item=%+v ok=%t err=%v", item, ok, err)
	}
}

func TestRequestTelemetryRouteSurvivesDisabledPrometheusRouteMetrics(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	backend := &fakeBackend{
		app:  App{ID: appID, AccountID: accountID, Plan: api.PlanPro, RouteMetricsEnabled: true},
		host: "customer.example", upstream: upstream.Listener.Addr().String(),
	}
	backend.AddTarget(Target{NodeID: upstream.Listener.Addr().String(), InstanceID: uuid.NewString()})
	h := NewHandlerWith(backend, NewMetrics(), nil)
	h.requestTelemetry = makeTestRecorder()
	h.WithRouteMetricsEnabled(false)

	r := httptest.NewRequest(http.MethodGet, "http://customer.example/profiles/238", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("request status = %d, want 200", w.Code)
	}
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 {
		t.Fatalf("request telemetry rows = %d, want one", len(rows))
	}
	if rows[0].Route != "GET /profiles/{id}" {
		t.Fatalf("request telemetry route = %q, want normalized route despite disabled metric series", rows[0].Route)
	}
}

// adr: 242
func TestHandlerObserveEnqueuesAuditEvidenceWithoutDebugger(t *testing.T) {
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{usageOutbox: q, requestAuditEnabled: true}
	acct, app, deployment := uuid.New(), uuid.New(), uuid.New()
	r := withAppAndAccount(httptest.NewRequest(http.MethodPost, "/payments/238?token=secret", nil), acct, app)
	r.Header.Set("X-Forwarded-For", "203.0.113.42")
	r = withAuditSourceIP(r, "203.0.113.42")
	r.Header.Set("X-Forwarded-For", "198.51.100.2")
	r = withAuditRoute(r, "POST /payments/{id}")
	h.observe(r, 201, app.String(), string(api.PlanPro), false, Target{DeploymentID: deployment.String(), CommitSHA: "f92c10"})
	item, ok, err := q.Next()
	if err != nil || !ok {
		t.Fatalf("audit item ok=%t err=%v", ok, err)
	}
	audit := item.Event.Audit
	if audit == nil || audit.RouteTemplate != "POST /payments/{id}" || audit.HTTPStatus != 201 || audit.CommitSHA != "f92c10" || audit.DeploymentID != deployment.String() || audit.SourceIP != "203.0.113.42" {
		t.Fatalf("audit evidence=%+v", audit)
	}
}

// adr: 244
func TestHandlerObserveEnqueuesDiscoveryWithoutExactAudit(t *testing.T) {
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{usageOutbox: q, apiDiscoveryEnabled: true}
	acct, app := uuid.New(), uuid.New()
	r := withAppAndAccount(httptest.NewRequest(http.MethodGet, "/profiles/238?token=secret", nil), acct, app)
	r = withAuditRoute(r, "GET /profiles/{id}")
	h.observe(r, 200, app.String(), string(api.PlanPro), false, Target{})
	item, ok, err := q.Next()
	if err != nil || !ok || item.Event.Audit != nil || item.Event.DiscoveredRoute != "GET /profiles/{id}" || item.Event.DiscoveredAtUnixMs == 0 {
		t.Fatalf("discovery item=%+v ok=%t err=%v", item.Event, ok, err)
	}
}

func TestHandlerObserveOutboxAndDebuggerShareEventIDWithoutDoubleUsage(t *testing.T) {
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{usageOutbox: q, requestTelemetry: makeTestRecorder()}
	acct, app, consumer := uuid.New(), uuid.New(), uuid.New()
	r := withAppAndAccount(httptest.NewRequest(http.MethodGet, "/items", nil), acct, app)
	r = r.WithContext(authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{ID: consumer.String(), AppID: app.String()}))
	h.observe(r, 200, app.String(), string(api.PlanPro), false, Target{})
	item, ok, err := q.Next()
	if err != nil || !ok {
		t.Fatalf("usage item ok=%t err=%v", ok, err)
	}
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 || !rows[0].UsageOutboxed || rows[0].EventID.String() != item.Event.EventID {
		t.Fatalf("debug row=%+v usage=%+v", rows, item.Event)
	}
}

// TestHandlerObserveDoesNotBillPlatformFailures pins that a 5xx the guest
// never started answering stays counted but carries no billable unit, while a
// guest-authored 5xx and ordinary responses remain billable.
func TestHandlerObserveDoesNotBillPlatformFailures(t *testing.T) {
	cases := []struct {
		name           string
		status         int
		guestResponded bool
		wantBillable   int64
		wantErrors     int64
	}{
		{"guest success", http.StatusOK, true, 1, 0},
		{"guest client error", http.StatusNotFound, true, 1, 1},
		{"guest server error", http.StatusInternalServerError, true, 1, 1},
		{"gateway capacity failure", http.StatusServiceUnavailable, false, 0, 1},
		{"gateway upstream failure", http.StatusBadGateway, false, 0, 1},
		{"gateway response without guest", http.StatusOK, false, 1, 0},
		// ADR-20261107170000: a refusal the gateway authored after the
		// consumer or tenant was identified is not billed.
		{"gateway auth refusal", http.StatusUnauthorized, false, 0, 1},
		{"gateway edge rule refusal", http.StatusForbidden, false, 0, 1},
		{"gateway rate limit refusal", http.StatusTooManyRequests, false, 0, 1},
		{"guest auth refusal", http.StatusUnauthorized, true, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := usageoutbox.Open(t.TempDir(), 4096)
			if err != nil {
				t.Fatal(err)
			}
			h := &Handler{usageOutbox: q, requestTelemetry: makeTestRecorder()}
			r := consumerUsageTestRequest(tc.guestResponded)
			h.observe(r, tc.status, appIDFromContext(r.Context()).String(), string(api.PlanPro), false, Target{})
			item, ok, err := q.Next()
			if err != nil || !ok {
				t.Fatalf("usage item ok=%t err=%v", ok, err)
			}
			if item.Event.RequestCount != 1 || item.Event.ErrorCount != tc.wantErrors || item.Event.BillableUnits != tc.wantBillable {
				t.Fatalf("usage=%+v, want requests=1 errors=%d billable=%d", item.Event, tc.wantErrors, tc.wantBillable)
			}
			if rows := h.requestTelemetry.DrainBatch(1); len(rows) != 1 || !rows[0].UsageOutboxed {
				t.Fatalf("debug row=%+v, want one outboxed row", rows)
			}
		})
	}
}

// TestHandlerObserveKeepsPlatformFailuresOutOfLegacyUsage pins that the
// debugger fallback, which bills every row it writes, never receives a
// platform failure, while a guest-authored 5xx still reaches it.
func TestHandlerObserveKeepsPlatformFailuresOutOfLegacyUsage(t *testing.T) {
	for _, guestResponded := range []bool{false, true} {
		h := &Handler{requestTelemetry: makeTestRecorder()}
		r := consumerUsageTestRequest(guestResponded)
		h.observe(r, http.StatusServiceUnavailable, appIDFromContext(r.Context()).String(), string(api.PlanPro), false, Target{})
		rows := h.requestTelemetry.DrainBatch(1)
		if len(rows) != 1 || rows[0].UsageOutboxed == guestResponded {
			t.Fatalf("guestResponded=%t row=%+v, want legacy usage only for the guest response", guestResponded, rows)
		}
	}
}

func consumerUsageTestRequest(guestResponded bool) *http.Request {
	acct, app, consumer := uuid.New(), uuid.New(), uuid.New()
	r := withAppAndAccount(httptest.NewRequest(http.MethodGet, "/items", nil), acct, app)
	r = r.WithContext(authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{ID: consumer.String(), AppID: app.String()}))
	rec := &firstByteRecorder{}
	if guestResponded {
		rec.record(time.Now())
	}
	return r.WithContext(WithFirstByteRecorder(r.Context(), rec))
}

// adr: 234
// TestHandlerObserveSkipsUnattributedAnonymousUsage pins the amendment: an
// anonymous request with no tenant, audit, or discovery evidence is not
// journaled. Its debugger row is still marked outboxed, so apid's legacy
// fallback cannot write the skipped fact either.
func TestHandlerObserveSkipsUnattributedAnonymousUsage(t *testing.T) {
	q, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{usageOutbox: q, requestTelemetry: makeTestRecorder()}
	acct, app := uuid.New(), uuid.New()
	r := withAppAndAccount(httptest.NewRequest(http.MethodGet, "/items", nil), acct, app)
	h.observe(r, 200, app.String(), string(api.PlanPro), false, Target{})
	if item, ok, err := q.Next(); err != nil || ok {
		t.Fatalf("anonymous usage was journaled: item=%+v ok=%t err=%v", item, ok, err)
	}
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 || !rows[0].UsageOutboxed {
		t.Fatalf("debug row=%+v, want one row marked outboxed so apid skips its legacy write", rows)
	}
}

func TestUnattributedUsage(t *testing.T) {
	id := uuid.NewString()
	cases := []struct {
		name  string
		event usageoutbox.Event
		want  bool
	}{
		{"anonymous", usageoutbox.Event{}, true},
		{"consumer", usageoutbox.Event{ConsumerID: id}, false},
		{"tenant", usageoutbox.Event{PlatformTenantID: id}, false},
		{"tenant surface", usageoutbox.Event{PlatformTenantSurfaceID: id}, false},
		{"tenant jwt rule", usageoutbox.Event{PlatformTenantJWTAuthorizationRuleID: id}, false},
		{"audit", usageoutbox.Event{Audit: &usageoutbox.AuditEvidence{}}, false},
		{"discovered route", usageoutbox.Event{DiscoveredRoute: "/items/{id}"}, false},
	}
	for _, tc := range cases {
		if got := unattributedUsage(tc.event); got != tc.want {
			t.Errorf("%s: unattributedUsage = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestHandlerObserveEnqueuesRow proves the wiring is end-to-end:
// Handler.observe builds a RequestTelemetryRow from r.Context()
// (account/app) + target.DeploymentID + the elapsed/cold/status
// args, then enqueues via the recorder. After observe returns,
// the recorder's ringbuffer holds one row with the expected
// fields.
func TestHandlerObserveEnqueuesRow(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	acct := uuid.New()
	app := uuid.New()
	deployment := uuid.New()
	now := time.Now()
	r := httptest.NewRequest(http.MethodPost, "/checkout", nil)
	r = withAppAndAccount(r, acct, app)

	h.observe(r, 201, app.String(), string(api.PlanPro), false, Target{
		NodeID:              "n1",
		InstanceID:          "i1",
		DeploymentID:        deployment.String(),
		Region:              "eu-west",
		CommitSHA:           "sha-orders",
		DeploymentTag:       "stable",
		DeploymentCreatedAt: "2026-09-22T12:00:00Z",
		ImageDigest:         "sha256:orders",
	})

	// Simulate a request that took 200ms.
	r = r.WithContext(WithStartTime(r.Context(), now.Add(-200*time.Millisecond)))
	h.observe(r, 200, app.String(), string(api.PlanPro), true, Target{
		NodeID:              "n1",
		InstanceID:          "i2",
		WakeID:              "wake-2",
		DeploymentID:        deployment.String(),
		Region:              "eu-west",
		CommitSHA:           "sha-orders",
		DeploymentTag:       "stable",
		DeploymentCreatedAt: "2026-09-22T12:00:00Z",
		ImageDigest:         "sha256:orders",
	})

	batch := h.requestTelemetry.DrainBatch(16)
	if len(batch) != 2 {
		t.Fatalf("expected 2 rows enqueued, got %d", len(batch))
	}
	// Walk the rows; we don't assume FIFO because observe may
	// fire in a different order than the calls above (each
	// observe runs synchronously, so FIFO should hold — but
	// asserting on field values is more durable than asserting
	// on order).
	var saw201, saw200 bool
	for _, row := range batch {
		if row.AccountID != acct {
			t.Errorf("AccountID mismatch: got %v, want %v", row.AccountID, acct)
		}
		if row.AppID != app {
			t.Errorf("AppID mismatch: got %v, want %v", row.AppID, app)
		}
		if row.DeploymentID != deployment {
			t.Errorf("DeploymentID mismatch: got %v, want %v", row.DeploymentID, deployment)
		}
		if row.NodeID != "n1" || row.Region != "eu-west" || row.CommitSHA != "sha-orders" ||
			row.DeploymentTag != "stable" || row.DeploymentCreatedAt != "2026-09-22T12:00:00Z" ||
			row.ImageDigest != "sha256:orders" {
			t.Errorf("deployment provenance = %+v", row)
		}
		if row.Route != otherRouteLabel {
			t.Errorf("route without opt-in = %q, want bounded fallback", row.Route)
		}
		if row.Method != http.MethodPost {
			t.Errorf("Method: got %q, want POST", row.Method)
		}
		switch row.Status {
		case 201:
			saw201 = true
			if row.InstanceID != "i1" || row.WakeID != "" {
				t.Errorf("warm target identifiers = (%q, %q), want (i1, empty)", row.InstanceID, row.WakeID)
			}
			if row.ColdBoot {
				t.Errorf("first row: ColdBoot should be false, got true")
			}
		case 200:
			saw200 = true
			if row.InstanceID != "i2" || row.WakeID != "wake-2" {
				t.Errorf("cold target identifiers = (%q, %q), want (i2, wake-2)", row.InstanceID, row.WakeID)
			}
			if !row.ColdBoot {
				t.Errorf("second row: ColdBoot should be true, got false")
			}
		default:
			t.Errorf("unexpected status %d", row.Status)
		}
	}
	if !saw201 || !saw200 {
		t.Fatalf("missing one of the expected status codes (saw201=%v, saw200=%v)", saw201, saw200)
	}
}

func TestHandlerObserveCarriesConsumerIdentity(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	acct := uuid.New()
	app := uuid.New()
	consumer := uuid.New()
	r := httptest.NewRequest(http.MethodGet, "/checkout", nil)
	r = withAppAndAccount(r, acct, app)
	r = r.WithContext(authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{
		ID: consumer.String(), AppID: app.String(), KeyID: uuid.NewString(),
	}))
	tenant := uuid.New()
	r = r.WithContext(withAuthenticated(r.Context(), Authenticated{ConsumerID: consumer.String(), PlatformTenantID: tenant.String()}))

	h.observe(r, 200, app.String(), string(api.PlanPro), false, Target{DeploymentID: uuid.NewString()})
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 {
		t.Fatalf("expected one telemetry row, got %d", len(rows))
	}
	if rows[0].ConsumerID != consumer.String() {
		t.Fatalf("ConsumerID = %q, want %q", rows[0].ConsumerID, consumer.String())
	}
	if rows[0].PlatformTenantID != tenant.String() {
		t.Fatalf("PlatformTenantID = %q, want %q", rows[0].PlatformTenantID, tenant)
	}
}

func TestHandlerObserveIgnoresMalformedConsumerIdentity(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	r := httptest.NewRequest(http.MethodGet, "/checkout", nil)
	r = withAppAndAccount(r, uuid.New(), uuid.New())
	r = r.WithContext(authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{ID: "legacy-consumer"}))

	h.observe(r, 200, "app", string(api.PlanPro), false, Target{DeploymentID: uuid.NewString()})
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 {
		t.Fatalf("expected one telemetry row, got %d", len(rows))
	}
	if rows[0].ConsumerID != "" {
		t.Fatalf("ConsumerID = %q, want empty for malformed identity", rows[0].ConsumerID)
	}
}

// TestHandlerObserveNoRecorderPassesThrough proves the kill-switch:
// when h.requestTelemetry is nil (unit-test seam + older call
// paths), observe does not panic and does not allocate a row.
func TestHandlerObserveNoRecorderPassesThrough(t *testing.T) {
	h := &Handler{} // requestTelemetry is nil
	// Should not panic.
	h.observe(httptest.NewRequest(http.MethodGet, "/", nil), 200, "app-1", string(api.PlanFree), false, Target{})
}

// TestHandlerObserveDropsPrePicker proves that a request without
// an account/app stamp on its context is silently dropped (the
// recorder ringbuffer stays empty). This is the contract that
// keeps 404 / pre-resolve traffic out of the telemetry table.
func TestHandlerObserveDropsPrePicker(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	// No context stamps → pre-picker path.
	h.observe(httptest.NewRequest(http.MethodGet, "/", nil), 404, "", "", false, Target{})
	if got := h.requestTelemetry.PendingCount(); got != 0 {
		t.Fatalf("expected 0 rows for pre-picker request, got %d", got)
	}
}

// TestWithAppAndAccountNoOpWhenEmpty proves the stamp helper
// preserves the original request (does not allocate a new
// context) when either id is empty — important because ServeHTTP
// calls this for every request and we don't want to allocate on
// the hot path when the kill-switch is off OR the app is not
// resolved.
func TestWithAppAndAccountNoOpWhenEmpty(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	got := withAppAndAccount(r, uuid.Nil, uuid.Nil)
	if got != r {
		t.Fatalf("expected same *http.Request back when both UUIDs are zero")
	}
}

func TestHandlerTelemetryAcceptsCustomRequestIDs(t *testing.T) {
	for _, id := range []string{"burst100-caller-id", "0123456789abcdef0123456789abcdef"} {
		t.Run(id, func(t *testing.T) {
			h := &Handler{requestTelemetry: makeTestRecorder()}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("x-faas-request-id", id)
			req = withAppAndAccount(req, uuid.New(), uuid.New())
			h.observe(req, 200, "app", string(api.PlanScale), false, Target{DeploymentID: uuid.NewString()})
			rows := h.requestTelemetry.DrainBatch(1)
			if len(rows) != 1 {
				t.Fatal("request record was dropped")
			}
			want := ""
			if len(id) == 32 {
				want = id
			}
			if rows[0].TraceID != want {
				t.Fatalf("trace ID = %q, want %q", rows[0].TraceID, want)
			}
			if req.Header.Get("x-faas-request-id") != id {
				t.Fatal("caller request ID mutated")
			}
		})
	}
}

func TestHandlerTelemetryUsesOTelTraceID(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	traceID, err := oteltrace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := oteltrace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/checkout", nil)
	r.Header.Set(api.RequestIDHeader, "legacy-request-id")
	r = r.WithContext(oteltrace.ContextWithSpanContext(r.Context(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID: traceID,
		SpanID:  spanID,
	})))
	r = withAppAndAccount(r, uuid.New(), uuid.New())

	h.observe(r, http.StatusOK, "app", string(api.PlanPro), false, Target{DeploymentID: uuid.NewString()})
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 {
		t.Fatalf("request record count = %d, want 1", len(rows))
	}
	if rows[0].TraceID != traceID.String() {
		t.Fatalf("trace ID = %q, want OTel trace %q", rows[0].TraceID, traceID.String())
	}
}

func TestHandlerObservePersistsGuestEvidence(t *testing.T) {
	h := &Handler{requestTelemetry: makeTestRecorder()}
	acct, app, deployment := uuid.New(), uuid.New(), uuid.New()
	r := httptest.NewRequest(http.MethodGet, "/checkout", nil)
	r = withAppAndAccount(r, acct, app)
	r = withGuestExecutionEvidence(r, true)
	for _, header := range []struct{ name, value string }{
		{"X-Faas-Guest-Runtime", "node24"},
		{"X-Faas-Guest-Duration-Ms", "125"},
		{"X-Faas-Guest-Outcome", "ok"},
	} {
		if !recordGuestExecutionEvidence(r.Context(), header.name, header.value) {
			t.Fatalf("failed to record %s", header.name)
		}
	}
	h.observe(r, 200, app.String(), string(api.PlanPro), false, Target{DeploymentID: deployment.String()})
	rows := h.requestTelemetry.DrainBatch(1)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].GuestRuntime != "node24" || rows[0].GuestDurationMS != 125 || rows[0].GuestOutcome != "ok" {
		t.Fatalf("guest evidence = (%q, %d, %q)", rows[0].GuestRuntime, rows[0].GuestDurationMS, rows[0].GuestOutcome)
	}
}

// ADR-634 (production-us hunt #4, H4-69): a journal write failure is counted
// but never stops the request; it used to answer 503 before guest work.
func TestHandlerJournalsPublicRequestIDAndNeverFailsTheRequest(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	traceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	spanID := "00f067aa0ba902b7"
	requestID := "customer-request-42"

	for _, failJournal := range []bool{false, true} {
		t.Run(map[bool]string{false: "persisted", true: "write_failure"}[failJournal], func(t *testing.T) {
			proxied := false
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				proxied = true
				w.WriteHeader(http.StatusNoContent)
			}))
			defer upstream.Close()
			backend := &fakeBackend{app: App{ID: appID, AccountID: accountID, Plan: api.PlanPro,
				ConsumerAuthMode: api.ConsumerAuthModeOptional}, host: "customer.example", upstream: upstream.Listener.Addr().String()}
			backend.AddTarget(Target{NodeID: upstream.Listener.Addr().String(), InstanceID: uuid.NewString()})
			h := NewHandlerWith(backend, NewMetrics(), nil)
			journaled := false
			h.WithRequestIDJournalWriter(func(_ context.Context, record RequestIDJournalRecord) error {
				journaled = true
				if record.RequestID != requestID || record.AccountID != accountID || record.AppID != appID || record.TraceID != traceID {
					t.Errorf("journal record = %+v", record)
				}
				if record.ID == "" || record.ReceivedAt.IsZero() {
					t.Errorf("journal record lacks durable identity/timestamp: %+v", record)
				}
				if failJournal {
					return errors.New("database unavailable")
				}
				return nil
			})

			r := httptest.NewRequest(http.MethodGet, "http://customer.example/", nil)
			r.Header.Set(api.RequestIDHeader, requestID)
			r.Header.Set("traceparent", "00-"+traceID+"-"+spanID+"-00") // unsampled traces still need exact correlation.
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if !journaled {
				t.Fatal("debugger-enabled request did not attempt journal write")
			}
			if w.Code != http.StatusNoContent || !proxied {
				t.Fatalf("status=%d proxied=%t, want successful proxy", w.Code, proxied)
			}
		})
	}
}

// TestHandlerObserveCountsRecordedAndUnrecordedRequests pins the counters
// FaasRequestTelemetryUnaccounted reads: a request with its account and app
// counts as recorded; one counted for an app without them counts as
// unrecorded; an unresolved host (app "-") and a route probe count as neither.
func TestHandlerObserveCountsRecordedAndUnrecordedRequests(t *testing.T) {
	m := NewMetrics()
	h := &Handler{requestTelemetry: makeTestRecorder(), metrics: m}
	acct, app := uuid.New(), uuid.New()

	h.observe(withAppAndAccount(httptest.NewRequest(http.MethodGet, "/", nil), acct, app), 200, app.String(), string(api.PlanPro), false, Target{})
	h.observe(httptest.NewRequest(http.MethodGet, "/", nil), 200, app.String(), string(api.PlanPro), false, Target{})
	h.observe(httptest.NewRequest(http.MethodGet, "/", nil), 404, "", "", false, Target{})

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		"gateway_request_telemetry_recorded_total 1",
		"gateway_request_telemetry_unrecorded_total 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics body missing %q", want)
		}
	}
	if got := h.requestTelemetry.PendingCount(); got != 1 {
		t.Fatalf("pending rows = %d, want 1", got)
	}
}
