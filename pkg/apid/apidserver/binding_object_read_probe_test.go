package apidserver

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

func TestBindingPromotionDeadlineIncludesRestoredProbeExpiry(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Minute)
	report := api.BindingCheckReport{
		ObjectStorageRequirements: map[string]string{
			"ASSETS": "restored:" + strings.Repeat("a", 64) + ":" + strconv.FormatInt(expiry.Unix(), 10),
		},
	}
	deadline, finding := bindingPromotionDeadline(report, api.AppBindingInventory{}, 10*time.Minute)
	if !deadline.Equal(expiry) || finding.Code != "restored_object_policy_expired" {
		t.Fatalf("deadline=%v finding=%+v", deadline, finding)
	}
}

func TestRestoredObjectTaskRequiresPinnedReadableBinding(t *testing.T) {
	e := setup(t, api.PlanPro)
	enableAppTaskAPIForTest(&e)
	app, deployment := seedAppTaskDeployment(t, e, "restored-object")
	readyObjectStorageVerificationBinding(t, e, app, "default", "read")
	digest := sha256.Sum256([]byte("restored object"))
	spec := objectreadprobe.Spec{
		Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev", Region: "us-east-1",
		Bucket: "assets", Key: "restored/report", SHA256: base64.StdEncoding.EncodeToString(digest[:]),
	}
	request := api.CreateAppTaskRequest{Command: spec.Args(), SmokeDeploymentID: deployment.ID, MaxOutputBytes: 4096}
	task := createAppTaskForTest(t, e, app.Slug, request)
	if task.DeploymentID != deployment.ID || task.DeploymentScope != "default" {
		t.Fatalf("unexpected task target: %+v", task)
	}
	path := "/v1/apps/" + app.Slug + "/tasks"
	request.SmokeDeploymentID = ""
	response := e.do(t, http.MethodPost, path, request, nil)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unpinned request status=%d body=%s", response.Code, response.Body.String())
	}
	request.SmokeDeploymentID = deployment.ID
	spec.Prefix = "OTHER"
	request.Command = spec.Args()
	response = e.do(t, http.MethodPost, path, request, nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("unmanaged binding status=%d body=%s", response.Code, response.Body.String())
	}
}
