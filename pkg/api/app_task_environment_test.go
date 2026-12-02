package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r89: `app exec` gained --environment; the request names it and
// refuses combinations that already pick a deployment.
func TestCreateAppTaskRequestEnvironment(t *testing.T) {
	resolved, problem := api.CreateAppTaskRequest{Command: []string{"true"}, Environment: " staging "}.Resolve()
	if problem != nil || resolved.Environment != "staging" {
		t.Fatalf("Resolve = %+v, %v; want environment staging", resolved, problem)
	}
	for _, req := range []api.CreateAppTaskRequest{
		{Command: []string{"true"}, Environment: "Not Valid!"},
		{Command: []string{"true"}, Environment: "staging", SmokeDeploymentID: "0b9f6a52-1d1f-4a7b-9b1e-2f1d3c4b5a69"},
	} {
		if _, problem := req.Resolve(); problem == nil {
			t.Errorf("Resolve(%+v) accepted; want a refusal", req)
		}
	}
}
