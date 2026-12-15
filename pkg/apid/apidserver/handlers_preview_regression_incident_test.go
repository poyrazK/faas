//go:build !no_pg

package apidserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestProductionRegressionIncidentFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewRegressionIncident)
}

func TestProductionRegressionRepairFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewRegressionRepair)
}

func TestProductionRegressionRollbackFastAPI(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		cli, stale bool
	}{
		{"cli_resume", true, false},
		{"hosted_mcp_resume", false, false},
		{"cli_stale_approval", true, true},
		{"hosted_mcp_stale_approval", false, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			testPreviewProductionHandoffFastAPI(t, scenario.cli, scenario.stale, previewRegressionRollback)
		})
	}
}

type productionRegressionFixture struct {
	server              *server
	store               *state.PgStore
	pool                *pgxpool.Pool
	app                 state.App
	baseline, candidate string
	probe               *atomic.Pointer[productionDraftProbe]
	admin, agent        *api.Client
	runCLI              func(...string) ([]byte, string, error)
	call                func(string, map[string]any, any)
	reconnect           func()
	stageNewer          func() state.Deployment
	onIncident          func(string)
	workload            string
}

func testProductionRegressionIncident(t *testing.T, f productionRegressionFixture) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var webhookID string
	must(f.pool.QueryRow(ctx, `
		insert into app_webhooks (app_id, account_id, target_url, secret_sealed, event_filter, enabled)
		values ($1, $2, 'https://fixture.example/regression', $3, $4, true)
		returning id::text`,
		f.app.ID, f.app.AccountID, []byte("local-fixture-secret"),
		[]string{string(state.AppWebhookEventDebugRegressionDetected), string(state.AppWebhookEventDebugRegressionResolved)}).Scan(&webhookID))

	workload := f.workload
	var marker string
	if workload != "" {
		t.Setenv("CATALOG_PRODUCTION_TEST", "0")
	} else {
		workload = t.TempDir()
		marker = filepath.Join(workload, "fail")
		must(os.WriteFile(filepath.Join(workload, "main.py"), []byte(`
from pathlib import Path
from fastapi import FastAPI, HTTPException

app = FastAPI()

@app.get("/catalog")
def catalog():
    if Path("fail").exists():
        raise HTTPException(status_code=500, detail="Catalog fixture failed")
    return {"catalog": "ready"}
`), 0600))
	}
	runtime := startPreviewRepairRuntime(ctx, t, workload)
	f.probe.Store(&productionDraftProbe{AppID: f.app.ID, DeploymentID: f.candidate, Runtime: runtime})
	const route = "GET /catalog"
	sampleTraffic := func(deployment string, statuses []int) string {
		t.Helper()
		inserts := make([]state.RequestTelemetryInsert, 0, len(statuses))
		var exactTrace string
		for _, status := range statuses {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, runtime+"/catalog", nil)
			must(err)
			resp, err := http.DefaultClient.Do(req)
			must(err)
			must(resp.Body.Close())
			if resp.StatusCode != status {
				t.Fatalf("FastAPI /catalog returned %d, want %d", resp.StatusCode, status)
			}
			exactTrace = wire.NewRequestID()
			inserts = append(inserts, state.RequestTelemetryInsert{
				EventID: uuid.NewString(),
				Params: sqlc.InsertRequestTelemetryParams{
					AccountID: stringToPgUUID(f.app.AccountID), AppID: stringToPgUUID(f.app.ID), DeploymentID: stringToPgUUID(deployment),
					ReceivedAt: state.NewPgtypeTime(time.Now().UTC()),
					Route:      route, Method: http.MethodGet, Status: int32(resp.StatusCode), LatencyMs: 10, Count: 1,
					TraceID: pgtype.Text{String: exactTrace, Valid: true}, UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
				},
			})
		}
		must(f.store.InsertRequestTelemetryBatchWithLogEvents(ctx, inserts))
		return exactTrace
	}
	statuses := func(n, code int) []int {
		out := make([]int, n)
		for i := range out {
			out[i] = code
		}
		return out
	}
	sampleTraffic(f.baseline, statuses(60, 200))
	attempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = f.admin.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), f.candidate, 100, f.baseline)
	must(err)
	proof, err := f.agent.VerifyDeploymentPromotion(ctx, f.app.Slug, attempt, api.PromotionServingVerificationRequest{})
	must(err)
	if proof.HTTPStatus != 200 || !proof.VerifiesExpectedDeployment() || proof.ObservedDeploymentID != f.candidate {
		t.Fatalf("expected a healthy promotion before the regression: %+v", proof)
	}
	sampleTraffic(f.candidate, statuses(40, 200))
	if f.workload != "" {
		t.Setenv("CATALOG_PRODUCTION_TEST", "1")
		runtime = startPreviewRepairRuntime(ctx, t, workload)
		f.probe.Store(&productionDraftProbe{AppID: f.app.ID, DeploymentID: f.candidate, Runtime: runtime})
	} else {
		must(os.WriteFile(marker, nil, 0600))
	}
	trace := sampleTraffic(f.candidate, statuses(20, 500))
	var sampleID string
	must(f.pool.QueryRow(ctx, "select id::text from request_telemetry where app_id = $1 and trace_id = $2", f.app.ID, trace).Scan(&sampleID))
	detect := func() { must(f.server.runRegressionForApp(ctx, f.server.log, stringToPgUUID(f.app.ID))) }
	detect()
	detect()
	deliveries, err := f.store.ClaimDueAppWebhookDeliveries(ctx, 5, time.Now().UTC())
	must(err)
	if len(deliveries) != 1 || deliveries[0].WebhookID != webhookID || deliveries[0].Event != state.AppWebhookEventDebugRegressionDetected {
		t.Fatalf("expected one detection delivery after two passes: %+v", deliveries)
	}
	first := deliveries[0]
	var event struct {
		ID   string `json:"incident_id"`
		Kind string `json:"kind"`
	}
	must(json.Unmarshal(first.Payload, &event))
	if _, valid := api.RegressionIncidentKey(event.ID); !valid || event.Kind != "errors" || bytes.Contains(first.Payload, []byte(sampleID)) {
		t.Fatalf("webhook did not link one incident through metadata only: %s", first.Payload)
	}
	if f.onIncident != nil {
		t.Logf("Incident %s detected 5xx from %s on %s after a healthy promotion.", event.ID, f.candidate, route)
		f.onIncident(event.ID)
		return
	}
	must(f.store.MarkAppWebhookDeliveryDead(ctx, first.ID, first.Attempt, first.NextAttemptAt, "fixture receiver unavailable"))
	_, err = f.admin.RetryAppWebhookDelivery(ctx, f.app.Slug, webhookID, first.ID)
	must(err)
	replayed, err := f.store.ClaimDueAppWebhookDeliveries(ctx, 5, time.Now().UTC())
	must(err)
	var count int
	must(f.pool.QueryRow(ctx, "select count(*) from debug_regression_incidents where app_id=$1", f.app.ID).Scan(&count))
	if len(replayed) != 1 || replayed[0].ID != first.ID || !bytes.Equal(replayed[0].Payload, first.Payload) || count != 1 {
		t.Fatalf("replaying the notification changed the incident: %+v, incident count %d", replayed, count)
	}
	must(f.store.MarkAppWebhookDeliverySucceeded(ctx, replayed[0].ID, 200, replayed[0].Attempt, replayed[0].NextAttemptAt, time.Now().UTC()))

	newer := f.stageNewer()
	_, err = f.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, f.candidate)
	must(err)
	must(os.Remove(marker))
	sampleTraffic(newer.ID, statuses(60, 200))
	_, err = f.store.ApplyRegressionAction(ctx, sqlc.ApplyRegressionActionParams{
		AppID: stringToPgUUID(f.app.ID), DeploymentID: stringToPgUUID(f.candidate), Route: route, State: "resolved",
	})
	must(err)
	detect()
	resolved, err := f.store.ClaimDueAppWebhookDeliveries(ctx, 5, time.Now().UTC())
	must(err)
	if len(resolved) != 1 || resolved[0].Event != state.AppWebhookEventDebugRegressionResolved {
		t.Fatalf("expected one resolution delivery: %+v", resolved)
	}
	var resolvedEvent struct {
		ID string `json:"incident_id"`
	}
	must(json.Unmarshal(resolved[0].Payload, &resolvedEvent))
	if resolvedEvent.ID != event.ID {
		t.Fatalf("resolution changed the incident ID: %s", resolved[0].Payload)
	}
	f.reconnect()
	var detail api.IncidentDetail
	raw, stderr, err := f.runCLI("alert", "incident", "get", event.ID)
	if err != nil {
		t.Fatalf("fresh CLI did not reopen the webhook incident: %s %s (%v)", raw, stderr, err)
	}
	must(json.Unmarshal(raw, &detail))
	snapshot := detail.Regression
	if detail.Incident.ID != event.ID || detail.Incident.Status != api.IncidentStatusResolved || detail.Incident.ResolvedAt == nil ||
		snapshot == nil || snapshot.AppID != f.app.ID || snapshot.DeploymentID != f.candidate ||
		snapshot.BaselineDeploymentID != f.baseline || snapshot.Route != route || snapshot.ErrorRatePct != 33.33 ||
		snapshot.BaselineErrorRatePct != 0 || snapshot.ErrorCount != 20 || snapshot.RequestCount != 60 ||
		snapshot.Sample == nil || !snapshot.Sample.Retained || snapshot.Sample.TelemetryID != sampleID || snapshot.Sample.HTTPStatus != 500 {
		t.Fatalf("CLI lost the original 5xx regression evidence: %s", raw)
	}
	type section struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	type bundle struct {
		Incident   api.Incident            `json:"incident"`
		Regression *api.RegressionIncident `json:"regression_incident"`
		Evidence   section                 `json:"evidence"`
		Comparison section                 `json:"comparison"`
		Partial    bool                    `json:"partial"`
	}
	readBundle := func() bundle {
		var out bundle
		f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, "incident_id": event.ID}, &out)
		return out
	}
	view := readBundle()
	var request struct {
		Request struct {
			ID         string `json:"id"`
			Deployment string `json:"deployment_id"`
			Status     int    `json:"status"`
		} `json:"request"`
	}
	var comparison struct {
		Source string `json:"source_deployment_id"`
		Target string `json:"target_deployment_id"`
		Route  string `json:"route_filter"`
	}
	must(json.Unmarshal(view.Evidence.Result, &request))
	must(json.Unmarshal(view.Comparison.Result, &comparison))
	if view.Incident.ID != event.ID || view.Regression == nil || view.Regression.Sample == nil ||
		view.Evidence.Status != "ok" || view.Comparison.Status != "ok" || view.Partial ||
		request.Request.ID != sampleID || request.Request.Deployment != f.candidate || request.Request.Status != 500 ||
		comparison.Source != f.baseline || comparison.Target != f.candidate || comparison.Route != route {
		t.Fatalf("fresh hosted MCP opened the wrong evidence: %+v %+v", view, request)
	}
	_, err = f.pool.Exec(ctx, "delete from request_telemetry where app_id = $1 and id = $2", f.app.ID, sampleID)
	must(err)
	expired := readBundle()
	if expired.Regression == nil || expired.Regression.Sample == nil || expired.Regression.Sample.TelemetryID != sampleID ||
		expired.Regression.Sample.Retained || expired.Evidence.Status != "error" || !expired.Partial || expired.Comparison.Status != "ok" {
		t.Fatalf("expired evidence was replaced or lost the historical comparison: %+v", expired)
	}
	t.Logf("A healthy promotion later regressed on %s from 0%% to %.2f%% 5xx. Replaying delivery %s kept %s. Fresh CLI and MCP recovered exact failed request %s from %s after %s took traffic.", route,
		snapshot.ErrorRatePct, first.ID, event.ID, sampleID, f.candidate, newer.ID)
}
