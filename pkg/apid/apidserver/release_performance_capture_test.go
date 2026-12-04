package apidserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type snapshotCoverageReader func(context.Context, string, time.Time, time.Time) ([]string, error)

func (r snapshotCoverageReader) RequestTelemetryCompleteness(ctx context.Context, appID string, from, until time.Time) ([]string, error) {
	return r(ctx, appID, from, until)
}

func TestAutomaticSnapshotCoverageUsesExactSettledWindow(t *testing.T) {
	const appID = "test-app"
	asOf := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	settled := asOf.Add(-api.RequestAnalyticsSettleLag)
	readFailure := errors.New("coverage lookup failed")
	for _, tc := range []struct {
		name     string
		until    time.Time
		gaps     []string
		readErr  error
		wantRead bool
		noReader bool
		complete bool
		wantErr  error
	}{
		{name: "still settling", until: settled.Add(time.Second), wantErr: errAutomaticSnapshotCoveragePending},
		{name: "verified", until: settled, wantRead: true, complete: true},
		{name: "durable loss", until: settled, gaps: []string{"telemetry_window_incomplete"}, wantRead: true},
		{name: "durable loss with pending rows", until: settled, gaps: []string{"telemetry_window_incomplete", "telemetry_ingestion_pending"}, wantRead: true},
		{name: "pending rows", until: settled, gaps: []string{"telemetry_ingestion_pending"}, wantRead: true, wantErr: errAutomaticSnapshotCoveragePending},
		{name: "missing delivery proof", until: settled, gaps: []string{"telemetry_coverage_unknown"}, wantRead: true},
		{name: "missing proof with pending rows", until: settled, gaps: []string{"telemetry_coverage_unknown", "telemetry_ingestion_pending"}, wantRead: true, wantErr: errAutomaticSnapshotCoveragePending},
		{name: "coverage reader unavailable", until: settled, noReader: true},
		{name: "read failed", until: settled, readErr: readFailure, wantRead: true, wantErr: readFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := tc.until.Add(-30 * time.Minute)
			calls := 0
			var reader requestAnalyticsCompletenessReader = snapshotCoverageReader(func(_ context.Context, id string, start, end time.Time) ([]string, error) {
				if id != appID || !start.Equal(from) || !end.Equal(tc.until) {
					t.Fatalf("checked %s over [%s, %s), want %s over [%s, %s)", id, start, end, appID, from, tc.until)
				}
				calls++
				return tc.gaps, tc.readErr
			})
			if tc.noReader {
				reader = nil
			}
			complete, err := checkAutomaticSnapshotCoverage(t.Context(), reader, appID, from, tc.until, asOf)
			if (calls == 1) != tc.wantRead || calls > 1 || complete != tc.complete || !errors.Is(err, tc.wantErr) {
				t.Fatalf("coverage = %t, %v with %d reads, want %t, %v", complete, err, calls, tc.complete, tc.wantErr)
			}
		})
	}
}

type captureSnapshotCoverageReader struct {
	snapshotCoverageReader
	capture snapshotCoverageReader
}

func (r captureSnapshotCoverageReader) RequestTelemetryCaptureCompleteness(ctx context.Context, appID string, from, until time.Time) ([]string, error) {
	return r.capture(ctx, appID, from, until)
}

func TestAutomaticSnapshotCoverageRetriesDelayedWatermark(t *testing.T) {
	until := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	from := until.Add(-30 * time.Minute)
	asOf := until.Add(api.RequestAnalyticsSettleLag)
	pending := true
	reader := captureSnapshotCoverageReader{
		snapshotCoverageReader: func(context.Context, string, time.Time, time.Time) ([]string, error) {
			t.Fatal("capture used the general coverage verdict")
			return nil, nil
		},
		capture: func(context.Context, string, time.Time, time.Time) ([]string, error) {
			if pending {
				return []string{"telemetry_ingestion_pending"}, nil
			}
			return nil, nil
		},
	}
	if complete, err := checkAutomaticSnapshotCoverage(t.Context(), reader, "test-app", from, until, asOf); complete || !errors.Is(err, errAutomaticSnapshotCoveragePending) {
		t.Fatalf("lagging watermark: coverage = %t, %v", complete, err)
	}
	pending = false
	if complete, err := checkAutomaticSnapshotCoverage(t.Context(), reader, "test-app", from, until, asOf.Add(time.Minute)); !complete || err != nil {
		t.Fatalf("advanced watermark: coverage = %t, %v", complete, err)
	}
}
