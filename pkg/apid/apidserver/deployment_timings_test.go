package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentDetailAndSummaryTimings(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "timings-app")
	base := time.Now().UTC().Add(-time.Minute)
	stages, err := json.Marshal(state.StageState{
		HostingVerification: &state.HostingVerificationProgress{StartedAt: base, CompletedAt: new(base.Add(time.Second))},
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := (*e.Store()).CreateDeployment(t.Context(), state.Deployment{
		AppID: appID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
		CreatedAt: base, BuildID: "missing-build", StageState: stages,
	})
	if err != nil {
		t.Fatal(err)
	}
	var summary api.DeploymentSummaryResponse
	var detail api.DeploymentResponse
	for path, out := range map[string]any{
		"/v1/apps/timings-app/deployments/" + d.ID + "/summary": &summary,
		"/v1/deployments/" + d.ID:                               &detail,
	} {
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), out) != nil {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	for _, resp := range []api.DeploymentResponse{summary.Deployment, detail} {
		timings := resp.Timings
		if timings == nil || timings.HostingVerificationMS == nil || *timings.HostingVerificationMS != 1000 ||
			timings.BuildQueueMS != nil || timings.TimeToReadyMS != nil {
			t.Errorf("expected only hosting verification for %s", resp.ID)
		}
	}
}
