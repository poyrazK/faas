package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type appHealthRequestStore struct {
	Store state.Store
	read  func(sqlc.ListRequestTelemetryByAppParams) []sqlc.ListRequestTelemetryByAppRow
}

func (s appHealthRequestStore) ListRequestTelemetryByApp(_ context.Context, p sqlc.ListRequestTelemetryByAppParams) ([]sqlc.ListRequestTelemetryByAppRow, error) {
	return s.read(p), nil
}

func TestAppHealthRequestEvidenceUsesServingScopeAndDebuggerAccess(t *testing.T) {
	const appID = "418862a3-cda4-48bf-aa4d-33178951996f"
	const servingID = "e6e612ec-a6cb-4c0e-887c-fac10eac9e56"
	const failureID = "71058018-7620-483c-8883-728ca4e68781"
	now := time.Now().UTC()
	calls := 0
	aggregateOnly := false
	store := appHealthRequestStore{read: func(p sqlc.ListRequestTelemetryByAppParams) []sqlc.ListRequestTelemetryByAppRow {
		calls++
		if uuidFromPg(p.AppID) != appID || p.DeploymentID != servingID ||
			!p.ReceivedAt.Time.Equal(now.Add(-api.AppHealthMetricsWindow)) || !p.ReceivedAt_2.Time.Equal(now) ||
			p.MinStatus != 500 || !p.ExactOnly || p.Limit <= 0 {
			t.Fatalf("request evidence escaped the health scope or window: %+v", p)
		}
		deployment := stringToPgUUID(servingID)
		rows := []sqlc.ListRequestTelemetryByAppRow{
			{ID: stringToPgUUID(appID), DeploymentID: deployment, Status: 503, Count: 4, ReceivedAt: pgtype.Timestamptz{Time: now.Add(-time.Second), Valid: true}},
		}
		if !aggregateOnly {
			rows = append(rows, sqlc.ListRequestTelemetryByAppRow{
				ID: stringToPgUUID(failureID), DeploymentID: deployment, Status: 503, Count: 1,
				ReceivedAt: pgtype.Timestamptz{Time: now.Add(-2 * time.Second), Valid: true},
			})
		}
		return rows
	}}
	s := &server{store: statetest.NewStore(store)}
	app := state.App{ID: appID}
	acct := state.Account{Plan: api.PlanPro}
	request := httptest.NewRequest(http.MethodGet, "/v1/apps/shop/health?environment=staging", nil)
	health := api.AppHealthResponse{Scope: "staging", MetricsAsOf: now.Format(time.RFC3339Nano), ServingDeploymentIDs: []string{servingID}}
	if got := s.appHealthRequestEvidence(request, acct, app, health); got == nil || got.RequestID != failureID || got.DeploymentID != servingID || got.Kind != api.AppHealthInspectRequest {
		t.Fatalf("wrong exact handoff: %+v", got)
	}
	aggregateOnly = true
	if got := s.appHealthRequestEvidence(request, acct, app, health); got != nil {
		t.Fatalf("aggregate-only evidence produced an exact handoff: %+v", got)
	}
	pending := request.WithContext(middleware.WithMFAPending(request.Context(), true))
	if got := s.appHealthRequestEvidence(pending, acct, app, health); got != nil {
		t.Fatalf("MFA-pending caller received a request selector: %+v", got)
	}
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	s.capGate = capgate.New(catalog, nil)
	if got := s.appHealthRequestEvidence(request, acct, app, health); got != nil {
		t.Fatalf("caller without the debugger preview received a request selector: %+v", got)
	}
	if calls != 2 {
		t.Fatalf("request telemetry read %d times", calls)
	}
}
