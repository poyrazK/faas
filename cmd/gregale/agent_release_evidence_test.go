package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentDeploymentWaitReportsBuildFailureCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/11111111111111111111111111111111" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "11111111111111111111111111111111", Status: "failed", Error: "build exited 1", ErrorCode: "build_failed"})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previous := jsonOutput
	jsonOutput = true
	defer func() { jsonOutput = previous }()
	stderr, restore := captureStderr(t)
	code := cmdDeploymentWait([]string{"11111111111111111111111111111111"})
	restore()
	var problem api.Problem
	if code != 1 || json.Unmarshal([]byte(stderr.String()), &problem) != nil || problem.Code != "build_failed" {
		t.Fatalf("exit=%d, problem=%s", code, stderr.String())
	}
}

func TestReleaseVerifyRejectsExplicitEmptyJSON(t *testing.T) {
	stderr, restore := captureStderr(t)
	code := cmdDeploymentCheckResponse([]string{"11111111111111111111111111111111", "--app", "alpha", "--expect-json", ""})
	restore()
	if code != 1 || !strings.Contains(stderr.String(), "expected JSON must be one valid JSON value") {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
}
