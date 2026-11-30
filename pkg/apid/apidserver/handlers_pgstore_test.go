//go:build !no_pg

package apidserver

// Handler-level Postgres coverage for the production persistence seam.
// MemStore remains useful for fast unit tests, but these cases deliberately
// construct the real PgStore so SQL constraints, transactions, and query
// projections are exercised through the same HTTP handlers customers use.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

type pgHandlerEnv struct {
	h     http.Handler
	s     *server
	store state.Store
	pool  *pgxpool.Pool
	key   string
	acct  state.Account
}

func setupPGHandler(t *testing.T, plan api.Plan) pgHandlerEnv {
	t.Helper()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	store := state.NewPgStore(pool)
	acct, err := store.CreateAccount(context.Background(), "pg-handler-"+uuid.NewString()+"@example.com", plan)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	if _, err := store.CreateAPIKey(context.Background(), acct.ID, hash, "pg-handler", api.ScopesAdminOnly); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	ops := wire.NewOpsMetrics("apid_pg_handler_test")
	srv := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", noopNotifier{}).
		WithOpsMetrics(context.Background(), ops)
	return pgHandlerEnv{h: srv.handler(), s: srv, store: store, pool: pool, key: plain, acct: acct}
}

func (e pgHandlerEnv) do(t *testing.T, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		r = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Authorization", "Bearer "+e.key)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e pgHandlerEnv) addAdminSession(t *testing.T, req *http.Request) {
	t.Helper()
	enrollOperatorForTest(req.Context(), t, e.store, e.acct.ID)
	sid := uuid.NewString()
	if _, err := e.store.CreateSession(req.Context(), sid, e.acct.ID, "192.0.2.10", "pg-handler-test"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, err := e.s.sessions.IssueWithSessionAndBindingHashAndStepUp(sid, e.acct.ID, "", time.Now(), false)
	if err != nil {
		t.Fatalf("IssueWithSessionAndBindingHashAndStepUp: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
}

func (e pgHandlerEnv) doAdminWithKey(t *testing.T, method, path string, body any, idempotencyKey string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		r = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, r)
	e.addAdminSession(t, req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func seedPGApp(t *testing.T, e pgHandlerEnv, slug string) state.App {
	t.Helper()
	app, err := e.store.CreateApp(context.Background(), state.App{
		AccountID:      e.acct.ID,
		Slug:           slug,
		Type:           state.AppTypeApp,
		Status:         state.AppActive,
		RequireAuthn:   e.acct.Plan.RequireAuthnDefault(),
		PublicAuthMode: e.acct.Plan.PublicAuthModeDefault(),
	})
	if err != nil {
		t.Fatalf("CreateApp(%q): %v", slug, err)
	}
	return app
}

// spec: §4.4, §11 — quota enforcement must hold at the SQL boundary when
// concurrent requests race through the create-app handler.
func TestPGHandler_CreateAppConcurrentQuota(t *testing.T) {
	e := setupPGHandler(t, api.PlanFree)
	const n = 6
	var (
		created atomic.Int32
		quota   atomic.Int32
		other   atomic.Int32
		wg      sync.WaitGroup
	)
	start := make(chan struct{})
	wg.Add(n)
	for i := 0; i < n; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-start
			rec := e.do(t, http.MethodPost, "/v1/apps", map[string]string{"slug": fmt.Sprintf("pg-quota-%d", i)}, map[string]string{"Content-Type": "application/json"})
			switch rec.Code {
			case http.StatusCreated:
				created.Add(1)
			case http.StatusForbidden:
				var problem api.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &problem); err == nil && problem.Code == api.CodePlanLimitApps {
					quota.Add(1)
					return
				}
				other.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if created.Load() != 1 || quota.Load() != n-1 || other.Load() != 0 {
		t.Fatalf("quota race results: created=%d quota403=%d other=%d; want 1/%d/0", created.Load(), quota.Load(), other.Load(), n-1)
	}
	count, err := e.store.CountDeployedApps(context.Background(), e.acct.ID)
	if err != nil {
		t.Fatalf("CountDeployedApps: %v", err)
	}
	if count != 1 {
		t.Fatalf("stored app count = %d, want 1", count)
	}
}

// spec: §7.2, §11 — usage responses must be assembled from the account's
// persisted app and usage projection, not an in-memory substitute.
func TestPGHandler_AppUsageReadsPgStore(t *testing.T) {
	e := setupPGHandler(t, api.PlanHobby)
	seedPGApp(t, e, "pg-usage")
	rec := e.do(t, http.MethodGet, "/v1/apps/pg-usage/usage", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out api.AppUsageSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Slug != "pg-usage" || out.Source != "usage_minutes" {
		t.Fatalf("usage response = %+v, want pg-backed empty usage for pg-usage", out)
	}
	if out.GBHours != 0 || out.MBSeconds != 0 || out.OverageGBHours != 0 {
		t.Fatalf("empty usage response = %+v, want zero usage", out)
	}
}

// TestPGHandler_DebuggerRequestAndRegressionReadPaths exercises the complete
// customer debugger loop against the real HTTP handler and PgStore: request
// list/get, an empty regression result, evidence without enrichment, then a
// non-empty regression result and matching evidence after an upsert.
func TestPGHandler_DebuggerRequestAndRegressionReadPaths(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	app := seedPGApp(t, e, "pg-debugger")
	deploymentID := uuid.New()
	now := time.Now().UTC().Truncate(time.Millisecond)
	traceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	if err := e.store.InsertRequestTelemetry(context.Background(), sqlc.InsertRequestTelemetryParams{
		AccountID:    pgtype.UUID{Bytes: uuid.MustParse(e.acct.ID), Valid: true},
		AppID:        pgtype.UUID{Bytes: uuid.MustParse(app.ID), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: deploymentID, Valid: true},
		Route:        "GET /debug",
		Method:       "GET",
		Status:       200,
		LatencyMs:    87,
		// Keep this row cold so the export regression test verifies that
		// the default export path does not accidentally filter cold boots.
		ColdBoot:     true,
		TraceID:      pgtype.Text{String: traceID, Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: now, Valid: true},
		Count:        1,
		UaFamily:     "__unknown__",
		ReferrerHost: "__none__",
		Country:      "__unknown__",
	}); err != nil {
		t.Fatalf("InsertRequestTelemetry: %v", err)
	}
	journalStore := e.store.(state.RequestIDJournalStore)
	publicRequestID := "client-visible-request-id"
	if err := journalStore.RecordRequestIDJournal(context.Background(), state.RequestIDJournalEntry{
		ID: uuid.NewString(), AccountID: e.acct.ID, AppID: app.ID, RequestID: publicRequestID,
		TraceID: traceID, ReceivedAt: now, ExpiresAt: now.Add(7 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("RecordRequestIDJournal: %v", err)
	}
	indexOnlyRequestID := "request-without-detailed-row"
	if err := journalStore.RecordRequestIDJournal(context.Background(), state.RequestIDJournalEntry{
		ID: uuid.NewString(), AccountID: e.acct.ID, AppID: app.ID, RequestID: indexOnlyRequestID,
		ReceivedAt: now, ExpiresAt: now.Add(7 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("RecordRequestIDJournal index-only: %v", err)
	}

	listRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests?since=24h", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("debug request list status = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listed api.DebugTelemetryListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode debug request list: %v", err)
	}
	if len(listed.Requests) != 1 {
		t.Fatalf("debug request list = %+v, want one row", listed)
	}
	reqID := listed.Requests[0].ID

	exportRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/export?since=24h&format=ndjson", nil, nil)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("debug request export status = %d: %s", exportRec.Code, exportRec.Body.String())
	}
	if !strings.Contains(exportRec.Body.String(), deploymentID.String()) || !strings.Contains(exportRec.Body.String(), `"route":"GET /debug"`) {
		t.Fatalf("debug request export = %q, want cold-boot telemetry row", exportRec.Body.String())
	}

	coverageRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/coverage?since=24h", nil, nil)
	if coverageRec.Code != http.StatusOK {
		t.Fatalf("debug coverage status = %d: %s", coverageRec.Code, coverageRec.Body.String())
	}
	var coverage api.DebugCoverageResponse
	if err := json.Unmarshal(coverageRec.Body.Bytes(), &coverage); err != nil {
		t.Fatalf("decode debug coverage: %v", err)
	}
	if coverage.AppID != app.ID || coverage.RepresentedRequests != 1 || coverage.TelemetryRows != 1 {
		t.Fatalf("debug coverage = %+v, want one represented request and one row", coverage)
	}
	if coverage.TraceLinked.Rows != 1 || coverage.TraceLinked.Requests != 1 || coverage.TraceLinked.RatePct != 100 || coverage.SpanEvidence.Requests != 0 || coverage.WakeEvidence.Requests != 0 || coverage.GuestEvidence.Requests != 0 {
		t.Fatalf("debug coverage optional signals = %+v, want the fixture's one trace link and no other optional signals", coverage)
	}

	getRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/"+reqID, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("debug request get status = %d: %s", getRec.Code, getRec.Body.String())
	}
	var got api.DebugTelemetryRequestItem
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode debug request get: %v", err)
	}
	if got.ID != reqID || got.Route != "GET /debug" || got.LatencyMS != 87 {
		t.Fatalf("debug request get = %+v, want id=%s route=GET /debug latency=87", got, reqID)
	}
	publicGetRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/"+publicRequestID, nil, nil)
	if publicGetRec.Code != http.StatusOK {
		t.Fatalf("public request-ID lookup status = %d: %s", publicGetRec.Code, publicGetRec.Body.String())
	}
	var publicGot api.DebugTelemetryRequestItem
	if err := json.Unmarshal(publicGetRec.Body.Bytes(), &publicGot); err != nil {
		t.Fatalf("decode public request-ID lookup: %v", err)
	}
	if publicGot.RequestID != publicRequestID || publicGot.ID != reqID || publicGot.TraceID == nil || *publicGot.TraceID != traceID {
		t.Fatalf("public request-ID lookup = %+v, want request=%q row=%q trace=%q", publicGot, publicRequestID, reqID, traceID)
	}
	indexOnlyRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/"+indexOnlyRequestID, nil, nil)
	if indexOnlyRec.Code != http.StatusOK {
		t.Fatalf("index-only request-ID lookup status = %d: %s", indexOnlyRec.Code, indexOnlyRec.Body.String())
	}
	var indexOnly api.DebugTelemetryRequestItem
	if err := json.Unmarshal(indexOnlyRec.Body.Bytes(), &indexOnly); err != nil {
		t.Fatalf("decode index-only lookup: %v", err)
	}
	if indexOnly.RequestID != indexOnlyRequestID || indexOnly.EvidenceStatus != "request_id_only" || indexOnly.ReceivedAt == "" {
		t.Fatalf("index-only lookup = %+v, want retained ID and explicit missing-detail status", indexOnly)
	}

	regRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/regressions?since=24h", nil, nil)
	if regRec.Code != http.StatusOK {
		t.Fatalf("empty debug regressions status = %d: %s", regRec.Code, regRec.Body.String())
	}
	var empty api.DebugRegressionsResponse
	if err := json.Unmarshal(regRec.Body.Bytes(), &empty); err != nil {
		t.Fatalf("decode empty debug regressions: %v", err)
	}
	if len(empty.Regressions) != 0 {
		t.Fatalf("empty debug regressions = %+v, want zero rows", empty.Regressions)
	}

	evidenceRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/"+reqID+"/evidence", nil, nil)
	if evidenceRec.Code != http.StatusOK {
		t.Fatalf("debug evidence without regression status = %d: %s", evidenceRec.Code, evidenceRec.Body.String())
	}
	var evidence api.DebugRequestEvidenceResponse
	if err := json.Unmarshal(evidenceRec.Body.Bytes(), &evidence); err != nil {
		t.Fatalf("decode debug evidence: %v", err)
	}
	if evidence.Request.ID != reqID || evidence.Regression != nil || evidence.Explanation.Status != "unobserved" {
		t.Fatalf("debug evidence without regression = %+v, want request + nil regression + unobserved", evidence)
	}

	factor := pgtype.Numeric{}
	if err := factor.Scan("1.50"); err != nil {
		t.Fatalf("scan regression factor: %v", err)
	}
	zero := pgtype.Numeric{}
	if err := zero.Scan("0"); err != nil {
		t.Fatalf("scan zero rate: %v", err)
	}
	if err := e.store.UpsertRegressionObservation(context.Background(), sqlc.UpsertRegressionObservationParams{
		AppID:        pgtype.UUID{Bytes: uuid.MustParse(app.ID), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: deploymentID, Valid: true},
		Route:        "GET /debug", P95Ms: 300, P95BaseMs: 200, AffectedCount: 4,
		RegressionFactor: factor,
		Kind:             "latency", ErrorRatePct: zero, ErrorRateBasePct: zero,
	}); err != nil {
		t.Fatalf("UpsertRegressionObservation: %v", err)
	}

	regRec = e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/regressions?since=24h", nil, nil)
	if regRec.Code != http.StatusOK {
		t.Fatalf("non-empty debug regressions status = %d: %s", regRec.Code, regRec.Body.String())
	}
	var nonEmpty api.DebugRegressionsResponse
	if err := json.Unmarshal(regRec.Body.Bytes(), &nonEmpty); err != nil {
		t.Fatalf("decode non-empty debug regressions: %v", err)
	}
	if len(nonEmpty.Regressions) != 1 || nonEmpty.Regressions[0].Route != "GET /debug" || nonEmpty.Regressions[0].Factor != "1.50" {
		t.Fatalf("non-empty debug regressions = %+v, want GET /debug at 1.50x", nonEmpty.Regressions)
	}

	evidenceRec = e.do(t, http.MethodGet, "/v1/apps/pg-debugger/debug/requests/"+reqID+"/evidence", nil, nil)
	if evidenceRec.Code != http.StatusOK {
		t.Fatalf("debug evidence with regression status = %d: %s", evidenceRec.Code, evidenceRec.Body.String())
	}
	if err := json.Unmarshal(evidenceRec.Body.Bytes(), &evidence); err != nil {
		t.Fatalf("decode debug evidence with regression: %v", err)
	}
	if evidence.Regression == nil || evidence.Regression.Route != "GET /debug" || evidence.Explanation.Status != "regression_detected" {
		t.Fatalf("debug evidence with regression = %+v, want matching regression_detected explanation", evidence)
	}
}

func TestPGHandler_DebugRegressionWebhooksAreTransitionBased(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	ctx := context.Background()
	app := seedPGApp(t, e, "pg-regression-webhooks")
	deploymentID := uuid.New()

	createHook := func(target string, filter []string) string {
		t.Helper()
		var id string
		err := e.pool.QueryRow(ctx, `
			insert into app_webhooks
				(app_id, account_id, target_url, secret_sealed, event_filter, enabled)
			values ($1, $2, $3, $4, $5, true)
			returning id
		`, app.ID, e.acct.ID, target, []byte("sealed-test-secret"), filter).Scan(&id)
		if err != nil {
			t.Fatalf("insert app webhook %s: %v", target, err)
		}
		return id
	}
	regressionEventsHook := createHook("https://all-regressions.example/hook", []string{
		string(state.AppWebhookEventDebugRegressionDetected),
		string(state.AppWebhookEventDebugRegressionResolved),
	})
	detectedOnlyHook := createHook("https://detected-regressions.example/hook", []string{
		string(state.AppWebhookEventDebugRegressionDetected),
	})

	factor := pgtype.Numeric{}
	if err := factor.Scan("1.50"); err != nil {
		t.Fatal(err)
	}
	zero := pgtype.Numeric{}
	if err := zero.Scan("0"); err != nil {
		t.Fatal(err)
	}
	observation := sqlc.UpsertRegressionObservationParams{
		AppID:        pgtype.UUID{Bytes: uuid.MustParse(app.ID), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: deploymentID, Valid: true},
		Route:        "POST /checkout", P95Ms: 183, P95BaseMs: 122, AffectedCount: 823,
		RegressionFactor: factor,
		Kind:             "latency", ErrorRatePct: zero, ErrorRateBasePct: zero,
	}
	upsert := func() {
		t.Helper()
		if err := e.store.UpsertRegressionObservation(ctx, observation); err != nil {
			t.Fatalf("UpsertRegressionObservation: %v", err)
		}
	}
	upsert() // detected
	upsert() // refresh only; must not enqueue another detected event

	if _, err := e.pool.Exec(ctx, `
		update debug_regression_observations
		   set last_detected_at = now() - interval '2 hours'
		 where app_id = $1 and deployment_id = $2 and route = $3
	`, app.ID, deploymentID, observation.Route); err != nil {
		t.Fatalf("age regression observation: %v", err)
	}
	resolved, err := e.store.ResolveStaleRegressionObservations(ctx, pgtype.Interval{
		Microseconds: int64(time.Hour / time.Microsecond), Valid: true,
	})
	if err != nil {
		t.Fatalf("ResolveStaleRegressionObservations: %v", err)
	}
	foundResolved := false
	for _, row := range resolved {
		if uuidFromPg(row.AppID) == app.ID && row.Route == observation.Route {
			foundResolved = true
		}
	}
	if !foundResolved {
		t.Fatalf("stale resolver did not return app regression: %+v", resolved)
	}
	resolvedAgain, err := e.store.ResolveStaleRegressionObservations(ctx, pgtype.Interval{
		Microseconds: int64(time.Hour / time.Microsecond), Valid: true,
	})
	if err != nil || len(resolvedAgain) != 0 {
		t.Fatalf("repeat stale resolve = %v, %v; want no second transition", resolvedAgain, err)
	}
	upsert() // re-detection after recovery is a new lifecycle transition

	check := func(hookID string, want map[string]int) {
		t.Helper()
		rows, err := e.pool.Query(ctx, `
			select event, payload
			  from app_webhook_deliveries
		 where webhook_id = $1
		 order by created_at, id
		`, hookID)
		if err != nil {
			t.Fatalf("list deliveries for %s: %v", hookID, err)
		}
		defer rows.Close()
		got := make(map[string]int)
		for rows.Next() {
			var event string
			var payload []byte
			if err := rows.Scan(&event, &payload); err != nil {
				t.Fatalf("scan webhook delivery: %v", err)
			}
			got[event]++
			if event != string(state.AppWebhookEventDebugRegressionDetected) && event != string(state.AppWebhookEventDebugRegressionResolved) {
				t.Errorf("unexpected webhook event %q", event)
			}
			var body map[string]any
			if err := json.Unmarshal(payload, &body); err != nil {
				t.Fatalf("decode webhook payload: %v", err)
			}
			transitionID, hasTransitionID := body["transition_id"].(string)
			if body["app_id"] != app.ID || body["deployment_id"] != deploymentID.String() || body["route"] != observation.Route || !hasTransitionID || transitionID == "" {
				t.Errorf("regression webhook payload missing lifecycle identity: %v", body)
			}
			for _, privateField := range []string{"user", "user_id", "source_ip", "trace", "span", "request_body"} {
				if _, exists := body[privateField]; exists {
					t.Errorf("regression webhook payload includes private field %q", privateField)
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate webhook deliveries: %v", err)
		}
		for event, count := range want {
			if got[event] != count {
				t.Errorf("%s deliveries for %s = %d, want %d (all=%v)", event, hookID, got[event], count, got)
			}
		}
	}
	check(regressionEventsHook, map[string]int{
		string(state.AppWebhookEventDebugRegressionDetected): 2,
		string(state.AppWebhookEventDebugRegressionResolved): 1,
	})
	check(detectedOnlyHook, map[string]int{
		string(state.AppWebhookEventDebugRegressionDetected): 2,
		string(state.AppWebhookEventDebugRegressionResolved): 0,
	})
}

func TestPGHandler_DebuggerRequestListCursorWalkIsStable(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	app := seedPGApp(t, e, "pg-debugger-cursor")
	deploymentID := uuid.New()
	receivedAt := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < 3; i++ {
		if err := e.store.InsertRequestTelemetry(context.Background(), sqlc.InsertRequestTelemetryParams{
			AccountID:    pgtype.UUID{Bytes: uuid.MustParse(e.acct.ID), Valid: true},
			AppID:        pgtype.UUID{Bytes: uuid.MustParse(app.ID), Valid: true},
			DeploymentID: pgtype.UUID{Bytes: deploymentID, Valid: true},
			Route:        "GET /cursor",
			Method:       "GET",
			Status:       200,
			LatencyMs:    int32(10 + i),
			ReceivedAt:   pgtype.Timestamptz{Time: receivedAt, Valid: true},
			Count:        1,
			UaFamily:     "__unknown__",
			ReferrerHost: "__none__",
			Country:      "__unknown__",
		}); err != nil {
			t.Fatalf("InsertRequestTelemetry(%d): %v", i, err)
		}
	}

	seen := make(map[string]bool)
	next := ""
	for page := 0; page < 3; page++ {
		path := "/v1/apps/pg-debugger-cursor/debug/requests?since=24h&route=GET+%2Fcursor&limit=1"
		if next != "" {
			path += "&cursor=" + next
		}
		rec := e.do(t, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("cursor page %d status = %d: %s", page+1, rec.Code, rec.Body.String())
		}
		var listed api.DebugTelemetryListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
			t.Fatalf("decode cursor page %d: %v", page+1, err)
		}
		if listed.WindowStart == "" || listed.WindowEnd == "" {
			t.Fatalf("cursor page %d missing pinned window: %+v", page+1, listed)
		}
		if len(listed.Requests) != 1 {
			t.Fatalf("cursor page %d rows = %d, want 1", page+1, len(listed.Requests))
		}
		id := listed.Requests[0].ID
		if seen[id] {
			t.Fatalf("cursor page %d repeated request %s", page+1, id)
		}
		seen[id] = true
		if page < 2 {
			if listed.Complete || listed.NextCursor == "" {
				t.Fatalf("cursor page %d metadata = %+v, want another page", page+1, listed)
			}
			next = listed.NextCursor
		} else if !listed.Complete || listed.NextCursor != "" {
			t.Fatalf("final cursor page metadata = %+v, want complete without cursor", listed)
		}
	}
}

func TestPGHandler_DebuggerSelectedWindowMatchesAnalytics(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	app := seedPGApp(t, e, "pg-debugger-selected-window")
	from := time.Now().UTC().Truncate(5 * time.Minute).Add(-15 * time.Minute)
	until := from.Add(10 * time.Minute)
	const route = "POST /checkout"
	for _, sample := range []struct {
		at     time.Time
		method string
		status int32
	}{
		{from.Add(-time.Minute), "POST", 500},
		{from, "POST", 500},
		{from.Add(2 * time.Minute), "GET", 500},
		{from.Add(3 * time.Minute), "POST", 200},
		{until, "POST", 503},
	} {
		if err := e.store.InsertRequestTelemetry(t.Context(), sqlc.InsertRequestTelemetryParams{
			AccountID: stringToPgUUID(e.acct.ID), AppID: stringToPgUUID(app.ID),
			DeploymentID: pgtype.UUID{Bytes: uuid.New(), Valid: true},
			Route:        route, Method: sample.method, Status: sample.status, LatencyMs: 120,
			ReceivedAt: pgtype.Timestamptz{Time: sample.at, Valid: true}, Count: 1,
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		}); err != nil {
			t.Fatal(err)
		}
	}
	prefix := "/v1/apps/" + app.Slug
	values := url.Values{"from": {from.Format(time.RFC3339)}, "until": {until.Format(time.RFC3339)}, "route": {route}, "method": {"POST"}, "min_status": {"400"}, "limit": {"1"}}
	rec := e.do(t, http.MethodGet, prefix+"/debug/requests?"+values.Encode(), nil, nil)
	var listed api.DebugTelemetryListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("debugger status = %d: %s", rec.Code, rec.Body)
	}
	if !listed.Complete || len(listed.Requests) != 1 ||
		listed.Requests[0].Status != 500 || listed.Requests[0].ReceivedAt != from.Format(time.RFC3339) ||
		listed.Filters.Method != "POST" || listed.Filters.MinStatus != 400 {
		t.Fatalf("debugger rows or filters did not match selected window: %+v", listed)
	}

	values.Set("since", values.Get("from"))
	values.Del("from")
	values.Del("min_status")
	values.Del("limit")
	values.Set("bucket", "5m")
	rec = e.do(t, http.MethodGet, prefix+"/analytics/timeseries?"+values.Encode(), nil, nil)
	var series api.RequestAnalyticsTimeseriesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &series); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("analytics status = %d: %s", rec.Code, rec.Body)
	}
	if series.Bucket != "5m" || len(series.Points) != 2 ||
		series.Points[0].Requests != 2 || series.Points[0].ErrorRequests != 1 ||
		series.Points[0].P95MS != 120 || series.Points[1].Requests != 0 {
		t.Fatalf("wrong five-minute series: %+v", series)
	}
	if total := series.WindowTotals; total == nil || total.Requests != 2 || total.ErrorRequests != 1 || total.ErrorRatePct != 50 || total.P95MS != 120 {
		t.Fatalf("wrong exact-route totals: %+v", total)
	}
}

func TestPGHandler_DebuggerEvidenceDegradesWhenRegressionReadFails(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	app := seedPGApp(t, e, "pg-debugger-degraded")
	if err := e.store.InsertRequestTelemetry(context.Background(), sqlc.InsertRequestTelemetryParams{
		AccountID:    pgtype.UUID{Bytes: uuid.MustParse(e.acct.ID), Valid: true},
		AppID:        pgtype.UUID{Bytes: uuid.MustParse(app.ID), Valid: true},
		DeploymentID: pgtype.UUID{Bytes: uuid.New(), Valid: true},
		Route:        "GET /degraded",
		Method:       "GET",
		Status:       500,
		LatencyMs:    42,
		ColdBoot:     false,
		// request_telemetry.trace_id follows the W3C 32-character lowercase
		// hexadecimal format; the request row ID is not a valid trace ID.
		TraceID:      pgtype.Text{String: "0123456789abcdef0123456789abcdef", Valid: true},
		ReceivedAt:   pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		Count:        1,
		UaFamily:     "__unknown__",
		ReferrerHost: "__none__",
		Country:      "__unknown__",
	}); err != nil {
		t.Fatalf("InsertRequestTelemetry: %v", err)
	}
	listRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger-degraded/debug/requests?since=24h", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("debug request list status = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listed api.DebugTelemetryListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil || len(listed.Requests) != 1 {
		t.Fatalf("decode debug request list = %+v (err=%v)", listed, err)
	}

	if _, err := e.pool.Exec(context.Background(), `drop table debug_regression_observations`); err != nil {
		t.Fatalf("drop regression table: %v", err)
	}
	reqID := listed.Requests[0].ID
	evidenceRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger-degraded/debug/requests/"+reqID+"/evidence", nil, nil)
	if evidenceRec.Code != http.StatusOK {
		t.Fatalf("degraded debug evidence status = %d: %s", evidenceRec.Code, evidenceRec.Body.String())
	}
	var evidence api.DebugRequestEvidenceResponse
	if err := json.Unmarshal(evidenceRec.Body.Bytes(), &evidence); err != nil {
		t.Fatalf("decode degraded debug evidence: %v", err)
	}
	if evidence.Request.ID != reqID || evidence.Regression != nil || evidence.Explanation.Status != "regression_unavailable" {
		t.Fatalf("degraded debug evidence = %+v, want request + nil regression + regression_unavailable", evidence)
	}

	regRec := e.do(t, http.MethodGet, "/v1/apps/pg-debugger-degraded/debug/regressions?since=24h", nil, nil)
	if regRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded debug regressions status = %d: %s", regRec.Code, regRec.Body.String())
	}
	var problem api.Problem
	if err := json.Unmarshal(regRec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode degraded debug regressions problem: %v", err)
	}
	if problem.Code != api.CodeDebugRegressionUnavailable {
		t.Fatalf("degraded debug regressions code = %q, want %q", problem.Code, api.CodeDebugRegressionUnavailable)
	}
}

// spec: §7.1, §11 — deployment history is read through the production store
// and keeps the SQL ordering/cursor contract at the handler boundary.
func TestPGHandler_DeploymentHistoryPaginates(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	app := seedPGApp(t, e, "pg-history")
	base := time.Now().UTC().Truncate(time.Second).Add(-3 * time.Minute)
	for i := 0; i < 3; i++ {
		if _, err := e.store.CreateDeployment(context.Background(), state.Deployment{
			AppID:       app.ID,
			ImageDigest: fmt.Sprintf("sha256:%064d", i+1),
			Kind:        state.DeploymentKindImage,
			Status:      state.DeployBuilding,
			CreatedAt:   base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("CreateDeployment(%d): %v", i, err)
		}
	}
	page1 := e.do(t, http.MethodGet, "/v1/apps/pg-history/deployments?limit=2", nil, nil)
	if page1.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d: %s", page1.Code, page1.Body.String())
	}
	var first api.DeploymentListResponse
	if err := json.Unmarshal(page1.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode page 1: %v", err)
	}
	if len(first.Items) != 2 || first.NextBefore == "" || first.Items[0].CreatedAt <= first.Items[1].CreatedAt {
		t.Fatalf("page 1 = %+v, want two newest rows and a cursor", first)
	}
	page2 := e.do(t, http.MethodGet, "/v1/apps/pg-history/deployments?limit=2&before="+first.NextBefore, nil, nil)
	if page2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d: %s", page2.Code, page2.Body.String())
	}
	var second api.DeploymentListResponse
	if err := json.Unmarshal(page2.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode page 2: %v", err)
	}
	if len(second.Items) != 1 || second.NextBefore != "" {
		t.Fatalf("page 2 = %+v, want final row without a cursor", second)
	}
}

// spec: §11 — operator credit issuance must commit its credit, ledger, and
// idempotency rows through PgStore while replaying the same request safely.
func TestPGHandler_AdminCreditIdempotency(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	e.s.WithAdminAllowlist(e.acct.Email)
	e.s.WithBillingProvider(&consumeRefundProvider{})
	target, err := e.store.CreateAccount(context.Background(), "pg-credit-target-"+uuid.NewString()+"@example.com", api.PlanHobby)
	if err != nil {
		t.Fatalf("CreateAccount target: %v", err)
	}
	path := "/v1/admin/accounts/" + target.ID + "/credits"
	body := map[string]any{"cents": 500, "reason": "pg handler test"}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"cents":500,"reason":"pg handler test"}`))
	e.addAdminSession(t, req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "pg-credit-idempotency")
	first := httptest.NewRecorder()
	e.h.ServeHTTP(first, req)
	if first.Code != http.StatusCreated {
		t.Fatalf("first credit status = %d: %s", first.Code, first.Body.String())
	}
	var firstOut api.AccountCreditResponse
	if err := json.Unmarshal(first.Body.Bytes(), &firstOut); err != nil {
		t.Fatalf("decode first credit: %v", err)
	}
	second := e.doAdminWithKey(t, http.MethodPost, path, body, "pg-credit-idempotency")
	if second.Code != http.StatusCreated {
		t.Fatalf("replay status = %d: %s", second.Code, second.Body.String())
	}
	var secondOut api.AccountCreditResponse
	if err := json.Unmarshal(second.Body.Bytes(), &secondOut); err != nil {
		t.Fatalf("decode replay: %v", err)
	}
	if firstOut.ID != secondOut.ID {
		t.Fatalf("replay id = %q, first id = %q", secondOut.ID, firstOut.ID)
	}
	rows, err := e.store.ListAccountCredits(context.Background(), target.ID, false)
	if err != nil {
		t.Fatalf("ListAccountCredits: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("credit rows = %d, want 1", len(rows))
	}
}

// spec: §6.2, §11 — compute-node operator routes must round-trip lifecycle
// state through the same PgStore used by schedd and vmmd.
func TestPGHandler_ComputeNodeRoundTrip(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	e.s.WithAdminAllowlist(e.acct.Email)
	body := map[string]any{
		"name":                 "pg-box-east",
		"target_url":           "tcp://100.64.0.1:50051",
		"vpcpus":               8,
		"mem_mb":               8192,
		"max_concurrency":      16,
		"admission_ceiling_mb": 4096,
	}
	created := e.do(t, http.MethodPost, "/v1/compute-nodes", body, map[string]string{"Content-Type": "application/json"})
	if created.Code != http.StatusOK {
		t.Fatalf("upsert status = %d: %s", created.Code, created.Body.String())
	}
	var out computeNodeResponse
	if err := json.Unmarshal(created.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode upsert: %v", err)
	}
	if out.Name != "pg-box-east" || out.ID == "" || !out.Active {
		t.Fatalf("upsert response = %+v", out)
	}
	listed := e.do(t, http.MethodGet, "/v1/compute-nodes", nil, nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", listed.Code, listed.Body.String())
	}
	var nodes []computeNodeResponse
	if err := json.Unmarshal(listed.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	for _, node := range nodes {
		if node.Name == "pg-box-east" {
			return
		}
	}
	t.Fatalf("upserted PgStore node missing from list: %+v", nodes)
}

// Programmatic signup/login minted its key with nil scopes. api_keys.scopes
// is NOT NULL with a cardinality CHECK, so on Postgres every `gregale
// signup` and JSON login failed with 500 "could not create api key"
// (MemStore accepted the nil slice, which hid it).
func TestPGProgrammaticSignupMintsUsableKey(t *testing.T) {
	e := setupPGHandler(t, api.PlanFree)
	email := "pg-signup-" + uuid.NewString()[:8] + "@example.com"
	rec := v1AuthJSONRequest(t, e.h, "/v1/auth/signup", `{"email":"`+email+`","password":"pg-signup-password-123!"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("signup = %d: %s", rec.Code, rec.Body.String())
	}
	var resp api.ProgrammaticAuthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.APIKey.Plaintext == "" {
		t.Fatalf("signup response %s: %v", rec.Body.String(), err)
	}
	if code := bearerStatus(e.h, resp.APIKey.Plaintext); code != http.StatusOK {
		t.Fatalf("signup key GET /v1/account = %d, want 200", code)
	}
	if rec := v1AuthJSONRequest(t, e.h, "/v1/auth/login", `{"email":"`+email+`","password":"pg-signup-password-123!"}`); rec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
}

// The app_errors retention cron observed `no_accounts` every 24h and never
// deleted anything, so every 4xx/5xx row (with its headers sample) was kept
// forever. purgeAll must drop rows past the retention horizon and keep
// fresh ones.
func TestPGAppErrorsPurgeEnforcesRetention(t *testing.T) {
	e := setupPGHandler(t, api.PlanFree)
	ctx := context.Background()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "purge-" + uuid.NewString()[:8], Status: state.AppActive, RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	accountID, appID := uuid.MustParse(e.acct.ID), uuid.MustParse(app.ID)
	seed := func(fingerprint string, at time.Time) {
		t.Helper()
		if _, err := e.store.IncrementAppError(ctx, sqlc.IncrementAppErrorParams{
			ID: state.NewPgtypeUUID(uuid.New()), AccountID: state.NewPgtypeUUID(accountID), AppID: state.NewPgtypeUUID(appID),
			Fingerprint: fingerprint, Route: "/x", HttpStatus: 500, ErrorClass: "unhandled", FirstSeenAt: state.NewPgtypeTime(at),
		}); err != nil {
			t.Fatalf("IncrementAppError: %v", err)
		}
		if err := e.store.InsertAppErrorRequest(ctx, sqlc.InsertAppErrorRequestParams{
			ID: state.NewPgtypeUUID(uuid.New()), AccountID: state.NewPgtypeUUID(accountID), AppID: state.NewPgtypeUUID(appID),
			Fingerprint: fingerprint, RequestID: state.NewPgtypeUUID(uuid.New()), ReceivedAt: state.NewPgtypeTime(at),
			Route: "/x", HttpStatus: 500, ErrorClass: "unhandled", HeadersSample: []byte("{}"), Redactions: []string{},
		}); err != nil {
			t.Fatalf("InsertAppErrorRequest: %v", err)
		}
	}
	old := time.Now().Add(-200 * 24 * time.Hour)
	seed(strings.Repeat("a", 64), old)
	seed(strings.Repeat("b", 64), time.Now())
	if _, err := e.pool.Exec(ctx, `update app_errors set last_seen_at = $2 where account_id = $1 and fingerprint = $3`,
		e.acct.ID, old, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	newAppErrorsPurger(e.store, nil, nil, discardLogger(), true).purgeAll(ctx)

	var requests, groups int
	if err := e.pool.QueryRow(ctx, `select count(*) from app_error_requests where account_id = $1`, e.acct.ID).Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `select count(*) from app_errors where account_id = $1`, e.acct.ID).Scan(&groups); err != nil {
		t.Fatal(err)
	}
	if requests != 1 || groups != 1 {
		t.Fatalf("after purge: %d request rows, %d groups; want only the fresh 1 and 1", requests, groups)
	}
}

// Production-us hunt #9: the gateway sends an empty headers sample for every
// occurrence after a fingerprint's first. apid inserted "" into the jsonb
// column, Postgres rejected it, and the occurrence lost its drill-down row
// and its Issues event (apid_app_errors_recorded_total{outcome="db_error"}
// 479 vs ok 7; an issue showed 2 events for 433 504s).
func TestPGAppErrorsReceiverStoresRepeatOccurrenceWithoutHeaders(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	ctx := context.Background()
	app := seedPGApp(t, e, "errs-repeat")
	dep := issueSeedDeployment(t, e, app, 1)
	receiver := receivers.NewAppErrorsReceiver(e.store, nil, true)
	fp := strings.Repeat("d", 64)
	for i, headers := range []string{`{"Cf-Ray":"first"}`, "", ""} {
		out := receiver.HandleOne(ctx, &apidpb.IncrementAppErrorRequest{
			AccountId: e.acct.ID, AppId: app.ID, DeploymentId: dep.ID, Fingerprint: fp,
			RouteTemplate: "/x", HttpStatus: 504, ErrorClass: "unhandled",
			HeadersSampleJson: headers, ReceivedAtUnixMs: time.Now().UnixMilli(),
			RequestId: uuid.NewString(),
		})
		if out.GetOutcome() == receivers.OutcomeDBError {
			t.Fatalf("occurrence %d with headers %q: outcome db_error", i, headers)
		}
	}
	var requests, withoutHeaders int
	if err := e.pool.QueryRow(ctx, `select count(*), count(*) filter (where headers_sample is null) from app_error_requests where app_id = $1`, app.ID).Scan(&requests, &withoutHeaders); err != nil {
		t.Fatal(err)
	}
	if requests != 3 || withoutHeaders != 2 {
		t.Fatalf("app_error_requests rows = %d (%d without headers), want 3 (2)", requests, withoutHeaders)
	}
	// Issue grouping runs on the receiver's bounded background queue (#6600).
	var list api.ListIssuesResponse
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		list = issueDecode[api.ListIssuesResponse](t, e.do(t, "GET", "/v1/apps/"+app.Slug+"/issues", nil, nil), 200)
		if len(list.Items) == 1 && list.Items[0].EventCount == 3 || time.Now().After(deadline) {
			break
		}
	}
	if len(list.Items) != 1 || list.Items[0].EventCount != 3 {
		t.Fatalf("issues = %+v, want one issue with 3 events", list.Items)
	}
}

// An error with nothing to redact arrives with an empty (nil) redactions
// list; pgx sent it as NULL into a NOT NULL column, so the per-request row
// was never written and the customer's error drill-down stayed empty.
func TestPGAppErrorsReceiverStoresUnredactedRequests(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	ctx := context.Background()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "errs-" + uuid.NewString()[:8], Status: state.AppActive, RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	receiver := receivers.NewAppErrorsReceiver(e.store, nil, true)
	out := receiver.HandleOne(ctx, &apidpb.IncrementAppErrorRequest{
		AccountId: e.acct.ID, AppId: app.ID, Fingerprint: strings.Repeat("c", 64),
		RouteTemplate: "/boom", HttpStatus: 500, ErrorClass: "unhandled",
		SampleMessage: "boom", HeadersSampleJson: "{}", ReceivedAtUnixMs: time.Now().UnixMilli(),
		RequestId: uuid.NewString(),
	})
	if out.GetOutcome() != receivers.OutcomeInserted {
		t.Fatalf("outcome = %q, want %q", out.GetOutcome(), receivers.OutcomeInserted)
	}
	var requests int
	if err := e.pool.QueryRow(ctx, `select count(*) from app_error_requests where app_id = $1`, app.ID).Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("app_error_requests rows = %d, want 1", requests)
	}
}

// doSession dispatches a request as accountID's dashboard session, for routes
// that refuse API keys (transferring or deleting an organization). An empty
// accountID is e.acct.
func (e pgHandlerEnv) doSession(t *testing.T, accountID, method, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	if accountID == "" {
		accountID = e.acct.ID
	}
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	sid := uuid.NewString()
	if _, err := e.store.CreateSession(req.Context(), sid, accountID, "192.0.2.11", "session-test-ua"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, err := e.s.sessions.IssueWithSession(sid, accountID, false)
	if err != nil {
		t.Fatalf("IssueWithSession: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}
