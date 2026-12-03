package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStartupProbeFailureDeploymentDetail(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "startup-check")
	store := *e.Store()
	ctx := context.Background()
	const detail = "snapshot prime failed: sched: prime: cold boot: app_startup_timeout: startup_phase=handler_healthcheck: guest i-1 answered 9 readiness probes at /readyz without a 2xx response (last status 503) before 24s; initial probe status 503"
	dep, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: appID, Kind: state.DeploymentKindImage, Status: state.DeploySnapshotting,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDeploymentFailedEx(ctx, dep.ID, api.CodeAppStartupTimeout, detail, "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	response := e.Do(t, http.MethodGet, "/v1/deployments/"+dep.ID, nil, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body)
	}
	var got api.DeploymentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := api.StartupProbeFailure{Method: "GET", Path: "/readyz", HTTPStatus: 503}
	if got.StartupProbeFailure == nil || *got.StartupProbeFailure != want || got.Error != detail {
		t.Fatalf("unexpected diagnostic: %+v, error: %q", got.StartupProbeFailure, got.Error)
	}
}
