package apidserver_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestDebugTelemetryCursorRoundTrip(t *testing.T) {
	appID := uuid.New()
	requestID := uuid.New()
	receivedAt := time.Date(2026, 9, 12, 10, 11, 12, 123456789, time.UTC)
	windowStart := receivedAt.Add(-time.Hour)
	windowEnd := receivedAt.Add(time.Minute)
	row := sqlc.ListRequestTelemetryByAppRow{
		ID:         pgtype.UUID{Bytes: requestID, Valid: true},
		ReceivedAt: pgtype.Timestamptz{Time: receivedAt, Valid: true},
	}
	raw := apidserver.EncodeDebugTelemetryCursor(appID.String(), "GET /orders", windowStart, windowEnd, true, row)
	if raw == "" {
		t.Fatal("encodeDebugTelemetryCursor() returned empty cursor")
	}
	got, err := apidserver.DecodeDebugTelemetryCursor(raw)
	if err != nil {
		t.Fatalf("decodeDebugTelemetryCursor() error = %v", err)
	}
	if got.AppID != appID.String() || got.Route != "GET /orders" || got.ID != requestID.String() {
		t.Fatalf("decoded cursor = %+v", got)
	}
	if !got.RetentionClamped {
		t.Fatal("decoded cursor lost retention clamp metadata")
	}
	if !got.WindowStart.Equal(windowStart) || !got.WindowEnd.Equal(windowEnd) || !got.ReceivedAt.Equal(receivedAt) {
		t.Fatalf("decoded times = %+v, want start=%s end=%s received=%s", got, windowStart, windowEnd, receivedAt)
	}
	received, id := apidserver.DebugTelemetryCursorParams(got)
	if !received.Valid || !received.Time.Equal(receivedAt) || !id.Valid || uuid.UUID(id.Bytes) != requestID {
		t.Fatalf("cursor params = received=%+v id=%+v", received, id)
	}
}

func TestDebugTelemetryCursorCarriesAllFilters(t *testing.T) {
	appID := uuid.New()
	requestID := uuid.New()
	receivedAt := time.Date(2026, 9, 12, 10, 11, 12, 0, time.UTC)
	coldBoot := false
	row := sqlc.ListRequestTelemetryByAppRow{
		ID:         pgtype.UUID{Bytes: requestID, Valid: true},
		ReceivedAt: pgtype.Timestamptz{Time: receivedAt, Valid: true},
	}
	filters := apidserver.DebugTelemetryCursorFilters{
		DeploymentID: uuid.NewString(), Status: 503, ColdBoot: &coldBoot,
		ConsumerID: apidserver.DebugTelemetryAnonymousConsumer, MinLatencyMS: 250,
		Method: "POST", MinStatus: 500, ExactRoute: true, WarmOnly: true,
	}
	raw := apidserver.EncodeDebugTelemetryCursorWithFilters(appID.String(), "/checkout", filters, receivedAt.Add(-time.Hour), receivedAt.Add(time.Hour), false, row)
	got, err := apidserver.DecodeDebugTelemetryCursor(raw)
	if err != nil {
		t.Fatalf("decodeDebugTelemetryCursor() error = %v", err)
	}
	publicFilters := apidserver.DebugTelemetryFilters{
		DeploymentID: filters.DeploymentID, Status: filters.Status, ColdBoot: filters.ColdBoot,
		ConsumerID: filters.ConsumerID, MinLatencyMS: filters.MinLatencyMS,
		Method: filters.Method, MinStatus: filters.MinStatus,
		ExactRoute: filters.ExactRoute, WarmOnly: filters.WarmOnly,
	}
	if !publicFilters.Same(got.Filters()) {
		t.Fatalf("decoded filters = %+v, want %+v", got.Filters(), filters)
	}
}

func TestDebugTelemetryCursorRejectsMalformedAndOutOfWindow(t *testing.T) {
	for _, raw := range []string{"not-base64", "", "e30"} {
		if raw == "" {
			continue
		}
		if _, err := apidserver.DecodeDebugTelemetryCursor(raw); err == nil {
			t.Errorf("decodeDebugTelemetryCursor(%q) error = nil", raw)
		}
	}
	appID := uuid.New()
	row := sqlc.ListRequestTelemetryByAppRow{
		ID:         pgtype.UUID{Bytes: uuid.New(), Valid: true},
		ReceivedAt: pgtype.Timestamptz{Time: time.Unix(100, 0).UTC(), Valid: true},
	}
	raw := apidserver.EncodeDebugTelemetryCursor(appID.String(), "", time.Unix(0, 0).UTC(), time.Unix(200, 0).UTC(), false, row)
	if _, err := apidserver.DecodeDebugTelemetryCursor(raw); err != nil {
		t.Fatalf("decodeDebugTelemetryCursor(valid) error = %v", err)
	}
}

// A full-retention list keeps paging: the cursor's start is clamped to the
// horizon instead of expiring the cursor; a window wholly past retention or
// ending in the future still expires.
func TestDebugCursorWindowClampsToRetention(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	for _, tc := range []struct {
		name               string
		start, end         time.Time
		wantStart          time.Time
		wantClamped, valid bool
	}{
		{"inside", now.Add(-time.Hour), now.Add(-time.Minute), now.Add(-time.Hour), false, true},
		{"full retention a moment later", now.Add(-week - 5*time.Second), now.Add(-5 * time.Second), now.Add(-week), true, true},
		{"wholly past retention", now.Add(-2 * week), now.Add(-week - time.Second), time.Time{}, false, false},
		{"ends in the future", now.Add(-time.Hour), now.Add(2 * time.Minute), time.Time{}, false, false},
	} {
		start, _, clamped, ok := apidserver.DebugCursorWindow(tc.start, tc.end, now, week)
		if ok != tc.valid || clamped != tc.wantClamped || (ok && !start.Equal(tc.wantStart)) {
			t.Errorf("%s: start=%v clamped=%v ok=%v", tc.name, start, clamped, ok)
		}
	}
}
