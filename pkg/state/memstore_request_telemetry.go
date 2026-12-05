// MemStore stubs for ADR-127 production debugger. The production
// path is Postgres via the sqlc-generated queries; MemStore exists
// for unit tests + local development.
//
// Every method here returns either an empty result or a sentinel
// "not implemented" error so the test suite fails loudly if a unit
// test exercises a request-telemetry code path against MemStore
// (the right answer is to mark the test //go:build metal or run it
// against the pgtest harness instead — same posture as
// memstore_app_errors.go for ADR-096 and memstore_app_webhooks.go
// for ADR-091).

package state

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// errMemStoreRequestTelemetry is the sentinel returned by every
// ADR-127 stub on MemStore. Catching this in a unit test means the
// test should be //go:build metal (run against pgtest) rather than
// MemStore.
var errMemStoreRequestTelemetry = errors.New("state: MemStore does not implement ADR-127 request_telemetry — run the test against pgtest")

// InsertRequestTelemetry (ADR-127 §Decision 1) — MemStore stub.
// Postgres-only.
func (m *MemStore) InsertRequestTelemetry(_ context.Context, _ sqlc.InsertRequestTelemetryParams) error {
	return errMemStoreRequestTelemetry
}

// InsertRequestTelemetryWithLogEvent is production Postgres only. Tests of the
// receiver use a narrow fake so an in-memory call cannot acknowledge a row
// without atomically writing both stores.
func (m *MemStore) InsertRequestTelemetryWithLogEvent(_ context.Context, _ sqlc.InsertRequestTelemetryParams, _ string) error {
	return errMemStoreRequestTelemetry
}

// ListRequestTelemetryByApp (ADR-127 §Decision 1) — MemStore stub.
// Postgres-only. Handlers depending on this query against MemStore
// should be //go:build metal.
func (m *MemStore) ListRequestTelemetryByApp(_ context.Context, _ sqlc.ListRequestTelemetryByAppParams) ([]sqlc.ListRequestTelemetryByAppRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// ListRequestTelemetryByPlatformTenant is Postgres-only because request
// telemetry is a retention-partitioned debugger evidence store.
func (m *MemStore) ListRequestTelemetryByPlatformTenant(_ context.Context, _ sqlc.ListRequestTelemetryByPlatformTenantParams) ([]sqlc.ListRequestTelemetryByPlatformTenantRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// ListRequestTelemetryDependencySpans is Postgres-only because
// request_telemetry is a partitioned SQL table.
func (m *MemStore) ListRequestTelemetryDependencySpans(_ context.Context, _ sqlc.ListRequestTelemetryDependencySpansParams) ([]sqlc.ListRequestTelemetryDependencySpansRow, error) {
	return nil, errMemStoreRequestTelemetry
}

func (m *MemStore) ListReleaseCompareTraceSamples(_ context.Context, _ sqlc.ListReleaseCompareTraceSamplesParams) ([]sqlc.ListReleaseCompareTraceSamplesRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryCoverage (customer debugger coverage) — MemStore stub.
// Postgres-only because request_telemetry is a partitioned SQL table.
func (m *MemStore) RequestTelemetryCoverage(_ context.Context, _ sqlc.RequestTelemetryCoverageParams) (sqlc.RequestTelemetryCoverageRow, error) {
	return sqlc.RequestTelemetryCoverageRow{}, errMemStoreRequestTelemetry
}

// GetRequestTelemetryByAppAndIdentifier (ADR-127) — MemStore stub.
// Postgres-only.
func (m *MemStore) GetRequestTelemetryByAppAndIdentifier(_ context.Context, _ sqlc.GetRequestTelemetryByAppAndIdentifierParams) (sqlc.GetRequestTelemetryByAppAndIdentifierRow, error) {
	return sqlc.GetRequestTelemetryByAppAndIdentifierRow{}, errMemStoreRequestTelemetry
}

// ListRequestTelemetryByAccountTrace — MemStore stub. Postgres-only.
func (m *MemStore) ListRequestTelemetryByAccountTrace(_ context.Context, _ sqlc.ListRequestTelemetryByAccountTraceParams) ([]sqlc.ListRequestTelemetryByAccountTraceRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryByDeployment (ADR-127 §Decision 1) — MemStore
// stub. Postgres-only.
func (m *MemStore) RequestTelemetryByDeployment(_ context.Context, _ sqlc.RequestTelemetryByDeploymentParams) ([]sqlc.RequestTelemetryByDeploymentRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryLatencyWeightsByRoute — MemStore stub. Postgres-only.
func (m *MemStore) RequestTelemetryLatencyWeightsByRoute(_ context.Context, _ sqlc.RequestTelemetryLatencyWeightsByRouteParams) ([]sqlc.RequestTelemetryLatencyWeightsByRouteRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryBaselineP95ByRoute (ADR-127 PR-B) — MemStore
// stub. Postgres-only.
func (m *MemStore) RequestTelemetryBaselineP95ByRoute(_ context.Context, _ sqlc.RequestTelemetryBaselineP95ByRouteParams) ([]sqlc.RequestTelemetryBaselineP95ByRouteRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryErrorsByRoute — MemStore stub. Postgres-only.
func (m *MemStore) RequestTelemetryErrorsByRoute(_ context.Context, _ sqlc.RequestTelemetryErrorsByRouteParams) ([]sqlc.RequestTelemetryErrorsByRouteRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryAnalyticsSummary (customer request analytics) — MemStore
// stub. Postgres-only because request_telemetry is a partitioned SQL table.
func (m *MemStore) RequestTelemetryAnalyticsSummary(_ context.Context, _ sqlc.RequestTelemetryAnalyticsSummaryParams) (sqlc.RequestTelemetryAnalyticsSummaryRow, error) {
	return sqlc.RequestTelemetryAnalyticsSummaryRow{}, errMemStoreRequestTelemetry
}

// RequestTelemetryAnalyticsByDimension (customer request analytics) —
// MemStore stub. Postgres-only because request_telemetry is partitioned.
func (m *MemStore) RequestTelemetryAnalyticsByDimension(_ context.Context, _ sqlc.RequestTelemetryAnalyticsByDimensionParams) ([]sqlc.RequestTelemetryAnalyticsByDimensionRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryAnalyticsByRoute (customer request analytics) — MemStore
// stub. Postgres-only because request_telemetry is a partitioned SQL table.
func (m *MemStore) RequestTelemetryAnalyticsByRoute(_ context.Context, _ sqlc.RequestTelemetryAnalyticsByRouteParams) ([]sqlc.RequestTelemetryAnalyticsByRouteRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryAnalyticsTimeseries (customer request analytics) —
// MemStore stub. Postgres-only because request_telemetry is a partitioned
// SQL table.
func (m *MemStore) RequestTelemetryAnalyticsTimeseries(_ context.Context, _ sqlc.RequestTelemetryAnalyticsTimeseriesParams) ([]sqlc.RequestTelemetryAnalyticsTimeseriesRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// RequestTelemetryAnalyticsTimeseriesGrouped (customer request analytics) —
// MemStore stub. Postgres-only because request_telemetry is partitioned.
func (m *MemStore) RequestTelemetryAnalyticsTimeseriesGrouped(_ context.Context, _ sqlc.RequestTelemetryAnalyticsTimeseriesGroupedParams) ([]sqlc.RequestTelemetryAnalyticsTimeseriesGroupedRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// uuid.UUID import retained for consistency with the memstore_app_errors
// stub pattern (future PRs may add an in-memory LRU helper).
var _ = uuid.Nil
