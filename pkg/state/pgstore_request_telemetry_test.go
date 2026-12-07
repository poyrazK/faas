package state_test

// Round-trip coverage for the pgstore side of the ADR-127
// request_telemetry surface (PR #1067 / migration 00427).
//
// These four methods (InsertRequestTelemetry, ListRequestTelemetryByApp,
// RequestTelemetryByDeployment, RequestTelemetryBaselineP95ByRoute)
// were added by main's PR #1067 merge and were the source of the
// 69.7% → 70.2% coverage delta in CI shard2: the pgstore wrappers
// themselves are thin one-line delegates to sqlc, but their bodies
// count against the package statement floor, and the previous
// PR #1064 branch had no test coverage for them. This file pins
// the happy paths so the pkg/state coverage gate (≥ 70%) is met
// on CI runners with stronger coverage probe variance.
//
// Test surface:
//   - InsertRequestTelemetry writes a row; ListRequestTelemetryByApp
//     reads it back scoped by (account_id, app_id, time window).
//   - RequestTelemetryByDeployment returns the same row when
//     scoped by deployment_id.
//   - RequestTelemetryBaselineP95ByRoute returns the route's
//     percentile-95 latency row (single-row aggregate).
//   - CHECK constraint violations surface as errors (not panics).
//
// Mirrors the seeded-fixture pattern in pgstore_endpoint_discovery_test.go
// — request_telemetry is partitioned + indexed but has no FKs, so
// the test inserts directly without parent rows.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// TestPgStoreRequestTelemetry_ConsumerDimension verifies that the customer
// analytics grouping keeps stable consumer identities separate and gives
// anonymous traffic an explicit, non-UUID bucket. This is the read-side
// contract used by consumer dashboards and future usage ledgers.
func TestPgStoreRequestTelemetry_ConsumerDimension(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	accountID := uuid.NewString()
	appID := uuid.NewString()
	deploymentID := uuid.NewString()
	consumerA := uuid.NewString()
	consumerB := uuid.NewString()
	now := time.Now().UTC()
	rows := []struct {
		consumer string
		status   int32
		latency  int32
		count    int32
	}{
		{consumer: consumerA, status: 200, latency: 10, count: 2},
		{consumer: consumerB, status: 500, latency: 20, count: 1},
		{consumer: "", status: 200, latency: 30, count: 3},
	}
	for i, row := range rows {
		params := sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        "GET /consumer-analytics",
			Method:       "GET",
			Status:       row.status,
			LatencyMs:    row.latency,
			ReceivedAt:   pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:        row.count,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}
		if row.consumer != "" {
			params.ConsumerID = pgtype.UUID{Bytes: parseUUID(t, row.consumer), Valid: true}
		}
		if err := store.InsertRequestTelemetry(ctx, params); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}

	got, err := store.RequestTelemetryAnalyticsByDimension(ctx, sqlc.RequestTelemetryAnalyticsByDimensionParams{
		AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
		AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now.Add(-time.Minute), Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
		GroupBy:      "consumer_id",
		Limit:        10,
	})
	if err != nil {
		t.Fatalf("ConsumerDimension: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("ConsumerDimension: got %d groups, want 3", len(got))
	}
	want := map[string]int64{
		consumerA:       2,
		consumerB:       1,
		"__anonymous__": 3,
	}
	for _, row := range got {
		value := fmt.Sprint(row.Dimension)
		if wantCount, ok := want[value]; !ok {
			t.Errorf("unexpected consumer group %q", value)
		} else if row.Requests != wantCount {
			t.Errorf("consumer %q requests = %d, want %d", value, row.Requests, wantCount)
		}
	}
}

// The gateway records a platform-delivered invocation with client family
// "gregale-<source>" (pkg/gateway invocationClientFamily). The ua_family CHECK
// must admit every source, or each such row fails and the gateway drops its
// whole batch (prod 2026-11-21).
func TestPgStoreRequestTelemetry_AcceptsInvocationClientFamilies(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	sources := []state.InvocationSource{state.InvocationAsyncInvoke, state.InvocationExclusiveOperation, state.InvocationInboundWebhook,
		state.InvocationQueue, state.InvocationDelayedTask, state.InvocationCron, state.InvocationReplay}
	for _, source := range sources {
		params := sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: uuid.New(), Valid: true},
			AppID:        pgtype.UUID{Bytes: uuid.New(), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: uuid.New(), Valid: true},
			Route:        "(other)", Method: "POST", Status: 200, Count: 1,
			ReceivedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
			UaFamily:   "gregale-" + string(source), ReferrerHost: "__none__", Country: "__unknown__",
		}
		if err := store.InsertRequestTelemetry(ctx, params); err != nil {
			t.Errorf("insert with client family %q: %v", params.UaFamily, err)
		}
	}
}

func TestPgStoreRequestTelemetryByPlatformTenantUsesRequestTimeAttribution(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, otherAccountID := uuid.NewString(), uuid.NewString()
	tenantID := uuid.NewString()
	appA, appB := uuid.NewString(), uuid.NewString()
	deploymentID := uuid.NewString()
	now := time.Now().UTC()

	rows := []struct {
		account, tenant, app string
		status, count        int32
		at                   time.Time
	}{
		{accountID, tenantID, appA, 503, 3, now.Add(-time.Minute)},
		{accountID, tenantID, appB, 200, 5, now.Add(-2 * time.Minute)},
		{accountID, uuid.NewString(), appA, 503, 7, now.Add(-3 * time.Minute)},
		// Even a matching tenant UUID cannot cross the account boundary.
		{otherAccountID, tenantID, appA, 503, 11, now.Add(-4 * time.Minute)},
	}
	for _, row := range rows {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, row.account), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, row.app), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        "GET /tenant-activity", Method: "GET", Status: row.status,
			LatencyMs: 24, Count: row.count, ReceivedAt: pgtype.Timestamptz{Time: row.at, Valid: true},
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
			PlatformTenantID: pgtype.UUID{Bytes: parseUUID(t, row.tenant), Valid: true},
		}); err != nil {
			t.Fatalf("Insert request telemetry: %v", err)
		}
	}

	got, err := store.ListRequestTelemetryByPlatformTenant(ctx, sqlc.ListRequestTelemetryByPlatformTenantParams{
		AccountID:        pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		PlatformTenantID: pgtype.UUID{Bytes: parseUUID(t, tenantID), Valid: true},
		ReceivedFrom:     pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedUntil:    pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
		Limit:            10,
	})
	if err != nil {
		t.Fatalf("List tenant activity: %v", err)
	}
	if len(got) != 2 || uuid.UUID(got[0].AppID.Bytes).String() != appA || got[0].Status != 503 || got[0].Count != 3 || uuid.UUID(got[1].AppID.Bytes).String() != appB {
		t.Fatalf("tenant activity = %+v, want only the two request-time matches for account/tenant", got)
	}

	filtered, err := store.ListRequestTelemetryByPlatformTenant(ctx, sqlc.ListRequestTelemetryByPlatformTenantParams{
		AccountID:        pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		PlatformTenantID: pgtype.UUID{Bytes: parseUUID(t, tenantID), Valid: true},
		ReceivedFrom:     pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedUntil:    pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
		AppIDFilter:      appA, StatusFilter: 503, Limit: 10,
	})
	if err != nil || len(filtered) != 1 || filtered[0].Count != 3 {
		t.Fatalf("filtered tenant activity = %+v, err=%v; want one matching 503 row", filtered, err)
	}
}

func TestPgStoreRequestTelemetry_AnalyticsByDeploymentCPUIsRequestWeighted(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID := uuid.NewString()
	appID := uuid.NewString()
	olderDeploymentID := uuid.NewString()
	newerDeploymentID := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Second)
	createdAt := now.Format(time.RFC3339Nano)

	rows := []struct {
		deploymentID string
		createdAt    string
		cpuMS        int32
		count        int32
		available    bool
	}{
		{deploymentID: olderDeploymentID, createdAt: createdAt, cpuMS: 10, count: 2, available: true},
		{deploymentID: olderDeploymentID, createdAt: createdAt, cpuMS: 20, count: 3, available: true},
		{deploymentID: olderDeploymentID, createdAt: createdAt, cpuMS: 99, count: 100, available: false},
		{deploymentID: newerDeploymentID, createdAt: now.Add(time.Minute).Format(time.RFC3339Nano), cpuMS: 20, count: 4, available: true},
	}
	for i, row := range rows {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, row.deploymentID), Valid: true},
			Route:        "GET /cpu", Method: "GET", Status: 200, LatencyMs: 10,
			ReceivedAt: pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:      row.count, UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
			CommitSha: row.deploymentID, DeploymentCreatedAt: row.createdAt,
			GuestCpuTimeMs: row.cpuMS, GuestResourceUsageAvailable: row.available,
		}); err != nil {
			t.Fatalf("InsertRequestTelemetry row %d: %v", i, err)
		}
	}

	got, err := store.RequestTelemetryAnalyticsByDeployment(ctx, sqlc.RequestTelemetryAnalyticsByDeploymentParams{
		AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
		AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now.Add(-time.Minute), Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: now.Add(time.Minute * 2), Valid: true},
		Limit:        10,
	})
	if err != nil {
		t.Fatalf("RequestTelemetryAnalyticsByDeployment: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d deployments, want 2", len(got))
	}
	byID := make(map[string]sqlc.RequestTelemetryAnalyticsByDeploymentRow, len(got))
	for _, row := range got {
		byID[row.DeploymentID] = row
	}
	older := byID[olderDeploymentID]
	if older.Requests != 105 || older.GuestCpuMeasuredRequests != 5 || older.GuestCpuAvgMs != 16 {
		t.Fatalf("older deployment aggregate = %+v, want 105 requests, 5 CPU samples, 16ms weighted mean", older)
	}
	newer := byID[newerDeploymentID]
	if newer.Requests != 4 || newer.GuestCpuMeasuredRequests != 4 || newer.GuestCpuAvgMs != 20 {
		t.Fatalf("newer deployment aggregate = %+v, want 4 requests, 4 CPU samples, 20ms mean", newer)
	}
	for _, row := range got {
		if row.TotalRequests != 109 {
			t.Fatalf("total_requests = %d, want 109", row.TotalRequests)
		}
	}
}

func TestPgStoreRequestTelemetry_AnalyticsByRouteDeploymentBoundsAndWeights(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID := uuid.NewString()
	appID := uuid.NewString()
	deploymentIDs := map[string]string{
		"v1": uuid.NewString(), "v2": uuid.NewString(), "v3": uuid.NewString(), "v4": uuid.NewString(),
	}
	now := time.Now().UTC().Truncate(time.Second)
	type requestRow struct {
		route, deployment, tag string
		count, cpuMS           int32
		cpuAvailable           bool
	}
	rows := []requestRow{
		{route: "GET /checkout", deployment: "v1", tag: "v1", count: 2, cpuMS: 10, cpuAvailable: true},
		{route: "GET /checkout", deployment: "v1", tag: "v1", count: 1, cpuMS: 40, cpuAvailable: true},
		{route: "GET /checkout", deployment: "v2", tag: "v2", count: 4, cpuMS: 50, cpuAvailable: true},
		{route: "GET /checkout", deployment: "v3", tag: "v3", count: 2},
		{route: "GET /checkout", deployment: "v4", tag: "v4", count: 1},
		{route: "GET /health", deployment: "v2", tag: "v2", count: 20, cpuMS: 5, cpuAvailable: true},
	}
	createdAt := map[string]string{
		"v1": now.Add(-2 * time.Hour).Format(time.RFC3339Nano),
		"v2": now.Add(-time.Hour).Format(time.RFC3339Nano),
		"v3": now.Add(-30 * time.Minute).Format(time.RFC3339Nano),
		"v4": now.Add(-15 * time.Minute).Format(time.RFC3339Nano),
	}
	for i, row := range rows {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentIDs[row.deployment]), Valid: true},
			Route:        row.route, Method: "GET", Status: 200, LatencyMs: int32(10 + i),
			ReceivedAt: pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:      row.count, UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
			CommitSha: "sha-" + row.deployment, DeploymentTag: row.tag, DeploymentCreatedAt: createdAt[row.deployment],
			GuestCpuTimeMs: row.cpuMS, GuestResourceUsageAvailable: row.cpuAvailable,
		}); err != nil {
			t.Fatalf("Insert request row %d: %v", i, err)
		}
	}

	got, err := store.RequestTelemetryAnalyticsByRouteDeployment(ctx, sqlc.RequestTelemetryAnalyticsByRouteDeploymentParams{
		AppID:           pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
		AccountID:       pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		ReceivedAt:      pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedAt_2:    pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
		DeploymentLimit: 2,
		RouteLimit:      10,
	})
	if err != nil {
		t.Fatalf("RequestTelemetryAnalyticsByRouteDeployment: %v", err)
	}
	byRouteDeployment := make(map[string]sqlc.RequestTelemetryAnalyticsByRouteDeploymentRow, len(got))
	for _, row := range got {
		byRouteDeployment[row.Route+"/"+row.DeploymentID] = row
	}
	if len(got) != 4 {
		t.Fatalf("got %d route/deployment rows (%+v), want checkout's top 2 + other and health's one deployment", len(got), got)
	}
	v1 := byRouteDeployment["GET /checkout/"+deploymentIDs["v1"]]
	if v1.Requests != 3 || v1.GuestCpuMeasuredRequests != 3 || v1.GuestCpuAvgMs != 20 {
		t.Fatalf("v1 route aggregate = %+v, want 3 requests, 3 measurements, 20ms weighted mean", v1)
	}
	v2 := byRouteDeployment["GET /checkout/"+deploymentIDs["v2"]]
	if v2.Requests != 4 || v2.GuestCpuMeasuredRequests != 4 || v2.GuestCpuAvgMs != 50 {
		t.Fatalf("v2 route aggregate = %+v, want 4 requests, 4 measurements, 50ms mean", v2)
	}
	other := byRouteDeployment["GET /checkout/__other__"]
	if other.Requests != 3 || other.GuestCpuMeasuredRequests != 0 {
		t.Fatalf("other route/deployment aggregate = %+v, want three requests without merged CPU data", other)
	}

	topOnly, err := store.RequestTelemetryAnalyticsByRouteDeployment(ctx, sqlc.RequestTelemetryAnalyticsByRouteDeploymentParams{
		AppID:           pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
		AccountID:       pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
		ReceivedAt:      pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedAt_2:    pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
		DeploymentLimit: 5,
		RouteLimit:      1,
	})
	if err != nil || len(topOnly) != 1 || topOnly[0].Route != "GET /health" {
		t.Fatalf("top route limit = %+v, err=%v; want only highest-volume /health", topOnly, err)
	}
}

// TestPgStoreRequestTelemetry_RoundTrip exercises the per-request
// INSERT path and the per-app LIST path. The list is scoped by
// (account_id, app_id, time window) per sqlc; the test inserts a
// row, then asserts the list returns it with the same route +
// status + latency_ms.
func TestPgStoreRequestTelemetry_RoundTrip(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	acct := uuid.NewString()
	app := uuid.NewString()
	dep := uuid.NewString()
	now := time.Now().UTC()

	if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
		AccountID:    pgtype.UUID{Bytes: parseUUID(t, acct), Valid: true},
		AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
		Route:        "GET /foo",
		Method:       "GET",
		Status:       200,
		LatencyMs:    42,
		ColdBoot:     false,
		TraceID:      pgtype.Text{},
		ReceivedAt:   pgtype.Timestamptz{Time: now, Valid: true},
		Count:        1,
		UaFamily:     "__unknown__",
		ReferrerHost: "__none__",
		Country:      "__unknown__",
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	rows, err := store.ListRequestTelemetryByApp(ctx, sqlc.ListRequestTelemetryByAppParams{
		AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true},
		Limit:        50,
		Route:        "GET /foo",
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("List: got %d rows, want 1", len(rows))
	}
	if rows[0].Route != "GET /foo" {
		t.Errorf("List.Route = %q, want %q", rows[0].Route, "GET /foo")
	}
	if rows[0].Count != 1 {
		t.Errorf("List.Count = %d, want 1", rows[0].Count)
	}
	if rows[0].Method != "GET" {
		t.Errorf("List.Method = %q, want GET", rows[0].Method)
	}
	if rows[0].Status != 200 {
		t.Errorf("List.Status = %d, want 200", rows[0].Status)
	}
}

func TestPgStoreRequestTelemetry_LookupAcceptsPublicRequestIDAndRowID(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	accountID := uuid.NewString()
	appA := uuid.NewString()
	appB := uuid.NewString()
	deploymentID := uuid.NewString()
	publicRequestID := "0123456789abcdef0123456789abcdef"
	now := time.Now().UTC()
	for index, appID := range []string{appA, appB} {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        "GET /lookup",
			Method:       "GET",
			Status:       200,
			LatencyMs:    int32(10 + index),
			TraceID:      pgtype.Text{String: publicRequestID, Valid: true},
			ReceivedAt:   pgtype.Timestamptz{Time: now.Add(time.Duration(index) * time.Second), Valid: true},
			Count:        1,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}); err != nil {
			t.Fatalf("insert app %d: %v", index, err)
		}
	}

	windowStart := pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}
	windowEnd := pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true}
	byPublicID, err := store.GetRequestTelemetryByAppAndIdentifier(ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
		AppID:         pgtype.UUID{Bytes: parseUUID(t, appA), Valid: true},
		Identifier:    publicRequestID,
		ReceivedFrom:  windowStart,
		ReceivedUntil: windowEnd,
	})
	if err != nil {
		t.Fatalf("lookup by public request id: %v", err)
	}
	if byPublicID.LatencyMs != 10 {
		t.Fatalf("public request lookup crossed app boundary: %+v", byPublicID)
	}

	rowID := uuid.UUID(byPublicID.ID.Bytes).String()
	byRowID, err := store.GetRequestTelemetryByAppAndIdentifier(ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
		AppID:         pgtype.UUID{Bytes: parseUUID(t, appA), Valid: true},
		Identifier:    rowID,
		ReceivedFrom:  windowStart,
		ReceivedUntil: windowEnd,
	})
	if err != nil || uuid.UUID(byRowID.ID.Bytes).String() != rowID {
		t.Fatalf("lookup by telemetry row id = %+v, %v", byRowID, err)
	}

	_, err = store.GetRequestTelemetryByAppAndIdentifier(ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
		AppID:         pgtype.UUID{Bytes: parseUUID(t, appB), Valid: true},
		Identifier:    rowID,
		ReceivedFrom:  windowStart,
		ReceivedUntil: windowEnd,
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-app row id lookup error = %v, want pgx.ErrNoRows", err)
	}
}

// TestPgStoreRequestTelemetry_PerDeployment pins the per-deployment
// drilldown path. Same fixture as RoundTrip, different read
// surface — the per-deployment list scopes by (app_id,
// deployment_id, time window).
func TestPgStoreRequestTelemetry_PerDeployment(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	app := uuid.NewString()
	dep := uuid.NewString()
	now := time.Now().UTC()

	if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
		AccountID:    pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
		AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
		Route:        "POST /bar",
		Method:       "POST",
		Status:       201,
		LatencyMs:    100,
		ColdBoot:     true,
		TraceID:      pgtype.Text{String: "0123456789abcdef0123456789abcdef", Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now, Valid: true},
		Count:        1,
		UaFamily:     "__unknown__",
		ReferrerHost: "__none__",
		Country:      "__unknown__",
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	rows, err := store.RequestTelemetryByDeployment(ctx, sqlc.RequestTelemetryByDeploymentParams{
		AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true},
		Limit:        50,
	})
	if err != nil {
		t.Fatalf("PerDeployment: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("PerDeployment: got %d rows, want 1", len(rows))
	}
	if rows[0].Route != "POST /bar" {
		t.Errorf("PerDeployment.Route = %q, want %q", rows[0].Route, "POST /bar")
	}
	if rows[0].Count != 1 {
		t.Errorf("PerDeployment.Count = %d, want 1", rows[0].Count)
	}
}

func TestPgStoreReleaseCompareTraceSamplesIncludesMinuteBoundary(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	account, app, deployment := uuid.New(), uuid.New(), uuid.New()
	accountID := pgtype.UUID{Bytes: account, Valid: true}
	appID := pgtype.UUID{Bytes: app, Valid: true}
	deploymentID := pgtype.UUID{Bytes: deployment, Valid: true}
	minute := time.Now().UTC().Truncate(time.Minute)
	traceAtBoundary := "00000000000000000000000000000001"
	traceAfterBoundary := "00000000000000000000000000000002"
	for _, row := range []struct {
		trace string
		at    time.Time
		count int32
		spans bool
	}{
		{traceAtBoundary, minute, 1, true},
		{traceAfterBoundary, minute.Add(time.Microsecond), 1, false},
		{"00000000000000000000000000000003", minute, 1, false},
		{"00000000000000000000000000000004", minute, 2, true},
	} {
		err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: accountID, AppID: appID, DeploymentID: deploymentID,
			Route: "GET /checkout", Method: "GET", Status: 200, LatencyMs: 2000, Count: row.count,
			ReceivedAt: pgtype.Timestamptz{Time: row.at, Valid: true}, TraceID: pgtype.Text{String: row.trace, Valid: true},
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		})
		if err != nil {
			t.Fatalf("insert telemetry: %v", err)
		}
		if row.spans {
			if err := store.UpdateSpansSummary(ctx, state.SpansSummaryTarget{TraceID: row.trace, AccountID: account},
				[]byte(`[{"span_id":"ingress","duration_nanos":2000000000}]`), 20); err != nil {
				t.Fatalf("write span summary: %v", err)
			}
		}
	}
	rows, err := store.ListReleaseCompareTraceSamples(ctx, sqlc.ListReleaseCompareTraceSamplesParams{
		AccountID: accountID, AppID: appID, DeploymentID: deploymentID, Route: "GET /checkout",
		WindowStart:  pgtype.Timestamptz{Time: minute, Valid: true},
		WindowEnd:    pgtype.Timestamptz{Time: minute.Add(time.Minute), Valid: true},
		MinLatencyMs: 1000, SampleLimit: 20,
	})
	if err != nil || len(rows) != 2 || rows[0].TraceID.String != traceAfterBoundary || rows[1].TraceID.String != traceAtBoundary {
		t.Fatalf("unexpected trace sample rows: %+v, %v", rows, err)
	}
}

// TestPgStoreRequestTelemetry_BaselineP95 pins the regression-
// detector's per-route p95 baseline path. Three rows with
// different latencies → the baseline query returns ONE row
// per route with the p95 (which for 3 samples with this seed
// is the 3rd highest = max).
func TestPgStoreRequestTelemetry_BaselineP95(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	app := uuid.NewString()
	dep := uuid.NewString()
	now := time.Now().UTC()

	for i, lat := range []int32{10, 50, 200} {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
			Route:        "GET /p95",
			Method:       "GET",
			Status:       200,
			LatencyMs:    lat,
			ColdBoot:     false,
			TraceID:      pgtype.Text{},
			ReceivedAt:   pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:        1,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}

	rows, err := store.RequestTelemetryBaselineP95ByRoute(ctx, sqlc.RequestTelemetryBaselineP95ByRouteParams{
		AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true},
	})
	if err != nil {
		t.Fatalf("BaselineP95: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("BaselineP95: got %d rows, want 1", len(rows))
	}
	if rows[0].Route != "GET /p95" {
		t.Errorf("BaselineP95.Route = %q, want %q", rows[0].Route, "GET /p95")
	}
	// percentile_cont(0.95) is a continuous interpolation between the
	// two surrounding sorted samples. For 3 samples (10, 50, 200):
	//   ordinal position = 0.95 * (3-1) = 1.9
	//   row 1.9 falls between index 1 (value 50) and index 2 (value 200)
	//   fractional offset = 0.9
	//   p95 = 50 + 0.9*(200-50) = 50 + 135 = 185
	// Cast to int rounds toward zero. Postgres returns 185 — the
	// expected, correct value for percentile_cont at 0.95 over 3
	// samples. Pinning this exact value catches a future change that
	// silently swaps percentile_cont → percentile_disc (which would
	// return 200 = the nearest-rank sample) or percentile_cont → a
	// different quantile (e.g. 0.99 would skew the regression baseline
	// higher). The regression detector's math depends on this exact
	// 185; if it drifts, the canary baseline drifts too.
	if rows[0].ServerErrors != 0 {
		t.Errorf("BaselineP95.ServerErrors = %d for successful requests", rows[0].ServerErrors)
	}
	if rows[0].P95Ms != 185 {
		t.Errorf("BaselineP95.P95Ms = %d, want 185 (percentile_cont(0.95) over [10,50,200] = 50 + 0.9*(200-50))", rows[0].P95Ms)
	}
}

// TestPgStoreRequestTelemetry_BaselineP95WeightsCollapsedRows verifies that
// the regression baseline expands the gateway publisher's `count` weight.
// The expanded distribution still reports the fast latency at p95. The
// 5xx and slow-request numerators use the same weighted rows and eligibility filters.
func TestPgStoreRequestTelemetry_BaselineP95WeightsCollapsedRows(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	app := uuid.NewString()
	dep := uuid.NewString()
	now := time.Now().UTC()
	rows := []struct {
		latency  int32
		count    int32
		status   int32
		coldBoot bool
	}{
		{latency: 10, count: 100, status: 200},
		{latency: 1_000, count: 3, status: 503},
		{latency: 10, count: 6, status: 599, coldBoot: true},
		{latency: 1_001, count: 1, status: 599, coldBoot: true},
	}
	for i, row := range rows {
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
			Route:        "GET /weighted",
			Method:       "GET",
			Status:       row.status,
			LatencyMs:    row.latency,
			ColdBoot:     row.coldBoot,
			TraceID:      pgtype.Text{},
			ReceivedAt:   pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:        row.count,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}

	for _, tc := range []struct {
		warmOnly bool
		requests int64
		errors   int64
		slow     int64
	}{
		{warmOnly: false, requests: 110, errors: 10, slow: 4},
		{warmOnly: true, requests: 103, errors: 3, slow: 3},
	} {
		got, err := store.RequestTelemetryBaselineP95ByRoute(ctx, sqlc.RequestTelemetryBaselineP95ByRouteParams{
			AppID:                  pgtype.UUID{Bytes: parseUUID(t, app), Valid: true},
			DeploymentID:           pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true},
			ReceivedAt:             pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
			ReceivedAt_2:           pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true},
			Column5:                tc.warmOnly,
			SlowRequestThresholdMs: 1_000,
		})
		if err != nil || len(got) != 1 {
			t.Fatalf("BaselineP95: rows = %+v, error = %v", got, err)
		}
		if got[0].N != tc.requests || got[0].ServerErrors != tc.errors || got[0].SlowRequests != tc.slow || got[0].P95Ms != 10 {
			t.Errorf("warm only %v: row = %+v, want %d requests, %d errors, %d slow requests, 10 ms p95", tc.warmOnly, got[0], tc.requests, tc.errors, tc.slow)
		}
	}
}

// TestPgStoreDebugRegressions_ReadsEmptyAndNonEmpty pins the customer
// debugger's regression read path against a real migrated Postgres schema.
// Empty is a successful result (not a capacity error), and a persisted row is
// returned with the same route and factor that the API maps to its wire DTO.
func TestPgStoreDebugRegressions_ReadsEmptyAndNonEmpty(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	app := uuid.NewString()
	dep := uuid.NewString()
	appID := pgtype.UUID{Bytes: parseUUID(t, app), Valid: true}
	depID := pgtype.UUID{Bytes: parseUUID(t, dep), Valid: true}
	window := pgtype.Interval{Microseconds: int64(24 * time.Hour / time.Microsecond), Valid: true}

	rows, err := store.ListActiveRegressionsByApp(ctx, sqlc.ListActiveRegressionsByAppParams{
		AppID: appID, Column2: window,
	})
	if err != nil {
		t.Fatalf("empty ListActiveRegressionsByApp: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("empty ListActiveRegressionsByApp: got %d rows, want 0", len(rows))
	}
	if err := store.CheckDebugRegressionReadiness(ctx); err != nil {
		t.Fatalf("CheckDebugRegressionReadiness on empty table: %v", err)
	}

	factor := pgtype.Numeric{}
	if err := factor.Scan("1.50"); err != nil {
		t.Fatalf("scan regression factor: %v", err)
	}
	zero := pgtype.Numeric{}
	if err := zero.Scan("0"); err != nil {
		t.Fatalf("scan zero rate: %v", err)
	}
	if err := store.UpsertRegressionObservation(ctx, sqlc.UpsertRegressionObservationParams{
		AppID: appID, DeploymentID: depID, Route: "GET /debug",
		P95Ms: 300, P95BaseMs: 200, AffectedCount: 4,
		RegressionFactor: factor,
		Kind:             "latency", ErrorRatePct: zero, ErrorRateBasePct: zero,
	}); err != nil {
		t.Fatalf("UpsertRegressionObservation: %v", err)
	}

	rows, err = store.ListActiveRegressionsByApp(ctx, sqlc.ListActiveRegressionsByAppParams{
		AppID: appID, Column2: window,
	})
	if err != nil {
		t.Fatalf("non-empty ListActiveRegressionsByApp: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("non-empty ListActiveRegressionsByApp: got %d rows, want 1", len(rows))
	}
	if rows[0].DeploymentID != depID || rows[0].Route != "GET /debug" || rows[0].P95Ms != 300 || rows[0].P95BaseMs != 200 || rows[0].AffectedCount != 4 {
		t.Fatalf("regression row = %+v, want deployment=%s route=GET /debug p95=300/200 affected=4", rows[0], dep)
	}
	if got, err := rows[0].RegressionFactor.Float64Value(); err != nil || got.Float64 != 1.5 {
		t.Fatalf("regression factor = %+v (err=%v), want 1.5", got, err)
	}
}

// TestPgStoreDebugRegressions_ReadinessFailsWhenTableMissing keeps a missing
// relation diagnosable. The repair migration is responsible for restoring it;
// the probe must not turn that schema failure into a misleading capacity
// signal at request time.
func TestPgStoreDebugRegressions_ReadinessFailsWhenTableMissing(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	if _, err := pool.Exec(ctx, `drop table debug_regression_observations`); err != nil {
		t.Fatalf("drop debug regression table: %v", err)
	}
	err := store.CheckDebugRegressionReadiness(ctx)
	if err == nil {
		t.Fatal("CheckDebugRegressionReadiness after dropping table: got nil, want error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42P01" {
		t.Fatalf("readiness error = %T %v, want undefined-table SQLSTATE 42P01", err, err)
	}
}

// TestPgStoreRequestTelemetry_CHECKRejection pins the
// route-CHECK + method-CHECK enforcement. The Store layer is a
// thin delegate; the database is the enforcement boundary, so
// a bogus verb must surface as a pgconn.PgError with SQLSTATE
// 23514 (CHECK violation).
func TestPgStoreRequestTelemetry_CHECKRejection(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)

	err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
		AccountID:    pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
		AppID:        pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: parseUUID(t, uuid.NewString()), Valid: true},
		Route:        "GET /foo",
		Method:       "BOGUS",
		Status:       200,
		LatencyMs:    1,
		ColdBoot:     false,
		TraceID:      pgtype.Text{},
		ReceivedAt:   pgtype.Timestamptz{Time: time.Now(), Valid: true},
		Count:        1,
		UaFamily:     "__unknown__",
		ReferrerHost: "__none__",
		Country:      "__unknown__",
	})
	if err == nil {
		t.Fatal("Insert with bogus method: expected CHECK violation, got nil")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != "23514" {
		t.Errorf("SQLSTATE = %q, want 23514 (CHECK violation)", pgErr.Code)
	}
	// Defence-in-depth: the constraint name should mention 'method'
	// (the closed-enum CHECK at migration 00427 line 103).
	if !strings.Contains(pgErr.ConstraintName, "method") {
		t.Errorf("constraint name = %q, expected substring 'method'", pgErr.ConstraintName)
	}
}

func TestPgStoreRequestTelemetry_CircuitBreakerSummaryIncludesColdBootP95(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, deploymentID := seedLiveDeploy(t, store, ctx)
	now := time.Now().UTC()
	instance, err := store.CreateInstance(ctx, appID, deploymentID, string(state.StateRunning), 128, resolveDefaultLocal(t, ctx, store), "")
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	if err := store.AppendUsage(ctx, accountID, appID, instance.ID, now.Truncate(time.Minute), 0, 12, 500_000, 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("AppendUsage: %v", err)
	}
	// Long-lived sessions (ADR-20261028110044 amendment 7) count as requests
	// and 5xx but their durations stay out of both percentiles.
	rows := []struct {
		status    int32
		latency   int32
		coldBoot  bool
		longLived bool
		count     int32
		method    string
	}{
		{status: 200, latency: 10, count: 9},
		{status: 500, latency: 100, coldBoot: true, count: 2},
		{status: 200, latency: 200, coldBoot: true, count: 2},
		{status: 200, latency: 300, count: 1},
		{status: 200, latency: 60_000, longLived: true, count: 3},
		{status: 503, latency: 90_000, coldBoot: true, longLived: true, count: 1},
		// Prod hunt r113: a 501 to a probe method is a method the app never
		// implemented, a request but not a server error; a 501 to GET counts.
		{status: 501, latency: 300, count: 1, method: "HEAD"},
		{status: 501, latency: 300, count: 1},
	}
	for i, sample := range rows {
		method := sample.method
		if method == "" {
			method = "GET"
		}
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        "GET /breaker-summary",
			Method:       method,
			Status:       sample.status,
			LatencyMs:    sample.latency,
			ColdBoot:     sample.coldBoot,
			LongLived:    sample.longLived,
			ReceivedAt:   pgtype.Timestamptz{Time: now.Add(time.Duration(i) * time.Second), Valid: true},
			Count:        sample.count,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}); err != nil {
			t.Fatalf("Insert sample %d: %v", i, err)
		}
	}

	requests, serverErrors, p95, coldBootRequests, coldBootP95, cpuUsec, cpuRequests, err := store.RequestTelemetryCircuitBreakerSummary(
		ctx, appID, deploymentID, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatalf("RequestTelemetryCircuitBreakerSummary: %v", err)
	}
	if requests != 20 || serverErrors != 4 || p95 != 300 {
		t.Errorf("overall summary = requests:%d errors:%d p95:%g, want 20/4/300", requests, serverErrors, p95)
	}
	if coldBootRequests != 5 || coldBootP95 != 200 {
		t.Errorf("cold-boot summary = requests:%d p95:%g, want 5/200", coldBootRequests, coldBootP95)
	}
	if cpuUsec != 500_000 || cpuRequests != 12 {
		t.Errorf("CPU/request summary = cpu_usec:%d requests:%d, want 500000/12", cpuUsec, cpuRequests)
	}
}

// Hunt 32 H32-33: the post-release watch confirms a whole-app p95 regression
// over only the method+route pairs both releases served. A slow route only the
// release served, a route only the predecessor served, and long-lived
// sessions stay out of both percentiles.
func TestPgStoreRequestTelemetry_SharedRouteLatency(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, releaseID := seedLiveDeploy(t, store, ctx)
	baseline, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: appID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:shared-route-baseline", Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	now := time.Now().UTC()
	insert := func(deploymentID, method, route string, latency, count int32, longLived bool, at time.Time) {
		t.Helper()
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        route, Method: method, Status: 200, LatencyMs: latency, LongLived: longLived,
			ReceivedAt: pgtype.Timestamptz{Time: at, Valid: true}, Count: count,
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		}); err != nil {
			t.Fatalf("InsertRequestTelemetry %s %s: %v", method, route, err)
		}
	}
	baselineAt := now.Add(-30 * time.Minute)
	insert(baseline.ID, "GET", "/", 40, 380, false, baselineAt)
	insert(baseline.ID, "GET", "/healthz", 30, 20, false, baselineAt)
	insert(baseline.ID, "GET", "/legacy", 900, 50, false, baselineAt)
	insert(releaseID, "GET", "/", 45, 30, false, now)
	insert(releaseID, "GET", "/healthz", 35, 1, false, now)
	insert(releaseID, "GET", "/egress", 3000, 3, false, now)
	insert(releaseID, "POST", "/", 5000, 2, false, now)
	insert(releaseID, "GET", "/", 120_000, 4, true, now)

	got, err := store.RequestTelemetrySharedRouteLatency(ctx, appID, releaseID, now.Add(-time.Minute), now.Add(time.Minute),
		baseline.ID, baselineAt.Add(-time.Minute), baselineAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("RequestTelemetrySharedRouteLatency: %v", err)
	}
	want := state.SharedRouteLatency{ReleaseRequests: 31, ReleaseP95LatencyMS: 45, BaselineRequests: 400, BaselineP95LatencyMS: 40}
	if got != want {
		t.Fatalf("shared-route latency = %+v, want %+v", got, want)
	}

	empty, err := store.RequestTelemetrySharedRouteLatency(ctx, appID, releaseID, now.Add(time.Hour), now.Add(2*time.Hour),
		baseline.ID, baselineAt.Add(-time.Minute), baselineAt.Add(time.Minute))
	if err != nil || empty != (state.SharedRouteLatency{}) {
		t.Fatalf("window without release traffic = %+v, %v; want zero", empty, err)
	}
}

// parseUUID converts a UUID string into the 16-byte form pgtype.UUID
// expects. Centralised here so the test surface stays focused on
// the API contract instead of byte-fiddling.
func parseUUID(t *testing.T, s string) [16]byte {
	t.Helper()
	u, err := uuid.Parse(s)
	if err != nil {
		t.Fatalf("parseUUID(%q): %v", s, err)
	}
	var b [16]byte
	copy(b[:], u[:])
	return b
}

// adr: 127 — a detector pass resolves only what it could judge: an
// observation of a superseded deployment, or of a route the current
// deployment served in the window. A route that went quiet stays open; on
// prod an unfixed 15x slowdown resolved minutes after it was found, once its
// traffic aged out of the window.
func TestPgStoreResolveRegressionsNotSeenOnlyJudgedRoutes(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	appID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	current := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	superseded := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	factor, zero := pgtype.Numeric{}, pgtype.Numeric{}
	if err := factor.Scan("2.00"); err != nil {
		t.Fatal(err)
	}
	if err := zero.Scan("0"); err != nil {
		t.Fatal(err)
	}
	for _, obs := range []struct {
		dep   pgtype.UUID
		route string
	}{{current, "GET /quiet"}, {current, "GET /measured"}, {superseded, "GET /quiet"}} {
		if err := store.UpsertRegressionObservation(ctx, sqlc.UpsertRegressionObservationParams{
			AppID: appID, DeploymentID: obs.dep, Route: obs.route, P95Ms: 400, P95BaseMs: 200, AffectedCount: 150,
			RegressionFactor: factor, Kind: "latency", ErrorRatePct: zero, ErrorRateBasePct: zero,
		}); err != nil {
			t.Fatalf("UpsertRegressionObservation: %v", err)
		}
	}
	resolved, err := store.ResolveRegressionObservationsNotSeenSince(ctx, sqlc.ResolveRegressionObservationsNotSeenSinceParams{
		AppID: appID, LastDetectedAt: pgtype.Timestamptz{Time: time.Now().Add(time.Minute), Valid: true},
		CurrentDeploymentID: current, MeasuredRoutes: []string{"GET /measured"},
	})
	if err != nil {
		t.Fatalf("ResolveRegressionObservationsNotSeenSince: %v", err)
	}
	got := map[string]bool{}
	for _, row := range resolved {
		got[row.DeploymentID.String()+" "+row.Route] = true
	}
	want := map[string]bool{current.String() + " GET /measured": true, superseded.String() + " GET /quiet": true}
	if len(got) != len(want) {
		t.Fatalf("resolved %v, want %v (the current deployment's quiet route stays open)", got, want)
	}
	for key := range want {
		if !got[key] {
			t.Fatalf("resolved %v, want %v", got, want)
		}
	}
}

// Hunt 34 H34-17: the automatic 5xx rollbacks leave out a release's 5xx on
// method+route+status triples its predecessor also returned in the baseline
// window. A new status, method or route, or a predecessor failure outside the
// window, still counts.
func TestPgStoreRequestTelemetry_KnownServerErrors(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, releaseID := seedLiveDeploy(t, store, ctx)
	baseline, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: appID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:known-5xx-baseline", Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	now := time.Now().UTC()
	insert := func(deploymentID, method, route string, status, count int32, at time.Time) {
		t.Helper()
		if err := store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: parseUUID(t, accountID), Valid: true},
			AppID:        pgtype.UUID{Bytes: parseUUID(t, appID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: parseUUID(t, deploymentID), Valid: true},
			Route:        route, Method: method, Status: status, LatencyMs: 10,
			ReceivedAt: pgtype.Timestamptz{Time: at, Valid: true}, Count: count,
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		}); err != nil {
			t.Fatalf("InsertRequestTelemetry %s %s %d: %v", method, route, status, err)
		}
	}
	baselineAt := now.Add(-2 * time.Hour)
	insert(baseline.ID, "GET", "/boom", 500, 3, baselineAt)
	insert(baseline.ID, "GET", "/status", 503, 1, baselineAt)
	insert(baseline.ID, "GET", "/", 200, 100, baselineAt)
	insert(baseline.ID, "GET", "/old", 500, 9, now.Add(-48*time.Hour))
	insert(releaseID, "GET", "/boom", 500, 5, now)
	insert(releaseID, "GET", "/status", 503, 2, now)
	insert(releaseID, "GET", "/status", 502, 4, now)
	insert(releaseID, "POST", "/boom", 500, 7, now)
	insert(releaseID, "GET", "/new", 500, 6, now)
	insert(releaseID, "GET", "/old", 500, 1, now)
	insert(releaseID, "GET", "/", 200, 40, now)

	got, err := store.RequestTelemetryKnownServerErrors(ctx, appID, releaseID, now.Add(-time.Minute), now.Add(time.Minute),
		baseline.ID, now.Add(-24*time.Hour), now.Add(time.Minute))
	if err != nil {
		t.Fatalf("RequestTelemetryKnownServerErrors: %v", err)
	}
	if got != 7 {
		t.Fatalf("known server errors = %d, want 7 (GET /boom 500 and GET /status 503)", got)
	}
}
