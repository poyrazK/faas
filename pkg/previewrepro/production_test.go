package previewrepro

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type repairSourceTransport func(*http.Request) (*http.Response, error)

func (f repairSourceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRegressionRepairKeepsSourceAfterSampleExpires(t *testing.T) {
	const incidentID = "regression-28fd40ce-cf60-4941-a954-c006676dc249"
	const release = "3c904152-df25-4cd2-b251-4d6c7a16c6a2"
	app := api.AppResponse{ID: "app-id", Slug: "catalog", Type: "app"}
	start := time.Now().UTC().Add(-time.Hour)
	detail := api.IncidentDetail{
		Incident: api.Incident{ID: incidentID, Source: api.IncidentSourceRegression, App: app.Slug, DeploymentID: release, Status: api.IncidentStatusResolved},
		Regression: &api.RegressionIncident{
			AppID: app.ID, DeploymentID: release, BaselineDeploymentID: "4c00a47a-363b-42cd-aad9-9e78b2fa9499", Route: "GET /catalog",
			WindowStart: start, WindowEnd: start.Add(time.Minute),
			Sample: &api.RegressionIncidentSample{
				TelemetryID: "3c4afc77-8f0e-4a3f-84fe-0b8fec826d33", ReceivedAt: start.Add(time.Second), HTTPStatus: 503,
			},
		},
	}
	deployment := api.DeploymentResponse{ID: release, AppID: app.ID, Kind: "github", Scope: api.DefaultEnvScope,
		CommitSHA: strings.Repeat("a", 40), SourceRoot: "services/catalog", Status: "superseded"}
	deployment.SourceURL = "github://octo/catalog@" + deployment.CommitSHA
	client := api.NewClient("https://gregale.example", "")
	client.HTTPClient().Transport = repairSourceTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/deployments/"+release {
			t.Fatalf("unexpected source lookup: %s %s", r.Method, r.URL)
		}
		body, err := json.Marshal(deployment)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, err
	})
	repair, err := ForRegressionIncident(t.Context(), client, app, incidentID, detail)
	if err != nil || repair.IncidentID != incidentID || repair.DeploymentID != release || repair.Repository != "octo/catalog" ||
		repair.CommitSHA != deployment.CommitSHA || repair.SourceRoot != "services/catalog" || repair.Path != "/catalog" || repair.RecordedHTTPStatus != 503 {
		t.Fatalf("repair lost the recorded failing release: %+v (%v)", repair, err)
	}
	deployment.AppID = "other-app"
	if _, err := ForRegressionIncident(t.Context(), client, app, incidentID, detail); err == nil {
		t.Fatal("repair accepted a deployment owned by another app")
	}
	detail.Regression.Sample = nil
	if _, err := ForRegressionIncident(t.Context(), nil, app, incidentID, detail); err == nil {
		t.Fatal("repair accepted a regression without a recorded failed sample")
	}
}
