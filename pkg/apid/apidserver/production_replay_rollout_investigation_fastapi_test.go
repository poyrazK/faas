//go:build !no_pg

package apidserver

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayRolloutInvestigationFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayRolloutInvestigation)
}

type rolloutInvestigationFixture struct {
	server                *server
	disconnect, reconnect func()
}

func (f *rolloutInvestigationFixture) requireCount(ctx context.Context, t *testing.T, pool *pgxpool.Pool, appID string, expected int) {
	t.Helper()
	var investigations, hooks int
	err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM comparison_rollout_investigations WHERE app_id=$1),
		(SELECT count(*) FROM app_webhooks WHERE app_id=$1)`, appID).Scan(&investigations, &hooks)
	if err != nil || investigations != expected || hooks != 0 {
		t.Fatalf("app had %d investigations and %d webhook receivers, expected %d and 0 (%v)", investigations, hooks, expected, err)
	}
}

func (f *rolloutInvestigationFixture) completeAfterRestart(ctx context.Context, t *testing.T, fixture productionDiagnosisFixture, pool *pgxpool.Pool, release previewrepro.ProductionFixRelease) *api.ProductionRolloutInvestigation {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f.requireCount(ctx, t, pool, fixture.app.ID, 1)
	options := api.ProductionRolloutHistoryOptions{AttemptID: release.PromotionAttemptID}
	pending, err := fixture.admin.ListProductionRolloutOutcomes(ctx, fixture.app.Slug, options)
	must(err)
	if len(pending.Items) != 1 {
		t.Fatal("the failed exact GET did not create a history entry")
	}
	row := pending.Items[0]
	if row.Investigation == nil || row.Investigation.ID == "" || row.Investigation.Status != "pending" {
		t.Fatalf("expected one pending investigation for the failed attempt, got %+v", row.Investigation)
	}
	if row.Verification == nil || row.Verification.HTTPStatus != http.StatusInternalServerError ||
		row.Verification.ObservedDeploymentID != release.DeploymentID || !api.ValidPromotionServingRequestID(row.Verification.RequestID) {
		t.Fatalf("the fixture did not record an exact HTTP 500 with a request ID: %+v", row.Verification)
	}
	now := time.Now().UTC()
	request, err := f.server.getDebugRequestTelemetry(ctx, fixture.app.AccountID, fixture.app.ID, row.Verification.RequestID,
		now.Add(-time.Hour), now.Add(debugRequestJournalSkew), now)
	must(err)
	// A runtime log and a trace are linked to the real FastAPI request.
	_, err = pool.Exec(ctx, `UPDATE request_telemetry SET spans_summary=$4
		WHERE app_id=$1 AND id=$2 AND received_at=$3`, fixture.app.ID, request.ID, request.ReceivedAt,
		`[{"span_id":"0123456789abcdef","name":"catalog lookup","kind":"server","duration_nanos":1000000,"status":"error"}]`)
	must(err)
	for _, id := range []string{release.DeploymentID, row.PredecessorDeploymentID} {
		_, err := fixture.store.InsertLogEvent(ctx, state.LogEvent{
			AccountID: fixture.app.AccountID, AppID: fixture.app.ID, DeploymentID: id,
			OccurredAt: request.ReceivedAt.Time, Source: state.LogEventSourceRuntime, TraceID: request.TraceID.String,
			Level: "error", Message: "fixture catalog error",
		})
		must(err)
	}

	// Leave a lease unacknowledged as it would be on a worker exit. A
	// replacement cannot claim it until it expires.
	lost, err := fixture.store.ClaimComparisonRolloutInvestigations(ctx, 1)
	must(err)
	if len(lost) != 1 || lost[0].AppID != fixture.app.ID || lost[0].AttemptID != release.PromotionAttemptID {
		t.Fatalf("unexpected first claim: %+v", lost)
	}
	restarted := &server{store: fixture.store, log: f.server.log}
	restarted.runRolloutInvestigationPass(ctx, fixture.store)
	updated, err := pool.Exec(ctx, `UPDATE comparison_rollout_investigations SET collect_after=clock_timestamp() - interval '1 second'
		WHERE app_id=$1 AND attempt_id=$2 AND completed_at IS NULL`, fixture.app.ID, release.PromotionAttemptID)
	must(err)
	if updated.RowsAffected() != 1 {
		t.Fatal("a replacement worker completed the investigation while another lease was active")
	}
	restarted.runRolloutInvestigationPass(ctx, fixture.store)
	restarted.runRolloutInvestigationPass(ctx, fixture.store)
	accepted, err := fixture.store.CompleteComparisonRolloutInvestigation(ctx, lost[0], api.RolloutInvestigationEvidence{})
	must(err)
	if accepted {
		t.Fatal("the original lease could still overwrite the investigation")
	}
	f.requireCount(ctx, t, pool, fixture.app.ID, 1)

	history, err := fixture.admin.ListProductionRolloutOutcomes(ctx, fixture.app.Slug, options)
	must(err)
	if len(history.Items) != 1 || history.Items[0].Investigation == nil {
		t.Fatal("the restarted worker lost the investigation record")
	}
	got := history.Items[0].Investigation
	if got.ID != row.Investigation.ID || got.Status != "complete" || got.CompletedAt == nil ||
		got.LastPassing == nil || got.LastPassing.DeploymentID != row.PredecessorDeploymentID || got.LastPassing.HTTPStatus != http.StatusOK ||
		got.LastPassing.DiffPath != "/v1/deployments/"+release.DeploymentID+"/diff?against="+row.PredecessorDeploymentID ||
		got.Telemetry == nil || got.Telemetry.Status != "available" || got.Telemetry.LogCount != 1 || got.Telemetry.SpanCount != 1 ||
		!strings.Contains(got.Telemetry.EvidencePath, row.Verification.RequestID) || got.Telemetry.ExpiresAt == nil ||
		!strings.Contains(got.Telemetry.DashboardPath, row.Verification.RequestID) {
		t.Fatalf("restarted worker did not collect exact release and request evidence: %+v (passing %+v, telemetry %+v)", got, got.LastPassing, got.Telemetry)
	}
	t.Logf("With no webhook receiver and MCP disconnected, a restarted worker completed investigation %s once for exact FastAPI HTTP 500 from %s. It retained the predecessor HTTP 200, one trace span, and only the failed deployment's log.", got.ID, release.DeploymentID)
	return got
}

func (f *rolloutInvestigationFixture) requireRetained(ctx context.Context, t *testing.T, fixture productionDiagnosisFixture, outcome *comparisonRolloutOutcomeFixture,
	release previewrepro.ProductionFixRelease, serving string, expected *api.ProductionRolloutInvestigation) {
	t.Helper()
	cli := runRolloutHistoryCLI(t, fixture, "--attempt", release.PromotionAttemptID)
	var mcp mcpRolloutHistory
	fixture.call("gregale_list_rollout_outcomes", map[string]any{"app": fixture.app.Slug, "attempt_id": release.PromotionAttemptID}, &mcp)
	if len(cli.Items) != 1 || len(mcp.Items) != 1 || !reflect.DeepEqual(cli.Items[0].Investigation, expected) ||
		!reflect.DeepEqual(mcp.Items[0].Investigation, expected) || mcp.Items[0].RollbackPlan != nil {
		t.Fatalf("reopening the failed rollout lost its investigation or exposed stale rollback: %+v %+v", cli, mcp)
	}
	entry := cli.Items[0]
	panel := requireHistoryPanel(ctx, t, outcome.browser, entry.AttemptPath, entry, serving)
	for _, value := range []string{expected.ID, expected.LastPassing.DeploymentID, expected.LastPassing.DiffPath, "Inspect the failed request", "1 log line and 1 trace span"} {
		if !strings.Contains(panel, value) {
			t.Fatalf("dashboard investigation omitted %q: %s", value, panel)
		}
	}

	// The retained observation is still available after the debugger's window.
	projectRolloutInvestigationLinks(&entry, fixture.app.Slug, expected.Telemetry.ExpiresAt.Add(time.Second))
	if entry.Investigation.ID != expected.ID || entry.Investigation.Status != "partial" || entry.Investigation.Telemetry.Status != "expired" ||
		entry.Investigation.Telemetry.EvidencePath != "" || entry.Investigation.Telemetry.DashboardPath != "" ||
		entry.Verification.HTTPStatus != http.StatusInternalServerError || entry.Verification.ObservedDeploymentID != release.DeploymentID {
		t.Fatalf("expired telemetry lost retained proof or still advertised debugger links: %+v", entry.Investigation)
	}
	t.Logf("After %s replaced the failed candidate, the dashboard, CLI, and hosted MCP reopened investigation %s with historical proof and no rollback action.", serving, expected.ID)
}
