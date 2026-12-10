package state

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

func TestMCPDeployBehaviorPromotionNeedsExactPlatformReceipt(t *testing.T) {
	hash := strings.Repeat("a", 64)
	stages, err := json.Marshal(StageState{MCPDeployBehavior: &api.MCPDeployBehaviorSpec{Endpoint: "/mcp", SHA256: hash, Fixtures: json.RawMessage(`{"input":"DO_NOT_REPORT_FIXTURE"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	d := Deployment{ID: "candidate", AppID: "app", StageState: stages, TrafficPercent: 0}
	if strings.Contains(string(d.PublicStageState()), "DO_NOT_REPORT_FIXTURE") {
		t.Fatal("fixture leaked into stage response")
	}
	for _, tc := range []struct {
		name, id, digest, status string
		failed                   int
		want                     bool
	}{
		{"no evidence", "", "", "", 0, false},
		{"wrong deployment", "other", hash, apihostingreceipt.SmokeVerified, 0, false},
		{"wrong suite", "candidate", strings.Repeat("b", 64), apihostingreceipt.SmokeVerified, 0, false},
		{"failed", "candidate", hash, apihostingreceipt.SmokeFailed, 1, false},
		{"passed", "candidate", hash, apihostingreceipt.SmokeVerified, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := d
			if tc.id != "" {
				candidate.APIHostingReceipt, err = apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion, DeploymentID: tc.id, AppID: "app", Profile: frameworkprofile.Profile{Version: "1"}, Smoke: apihostingreceipt.SmokeResult{Status: tc.status, MCPDeployBehavior: &apihostingreceipt.MCPBehaviorReport{ChecksSHA256: tc.digest, Passed: 1 - tc.failed, Failed: tc.failed, Results: []apihostingreceipt.MCPBehaviorResult{{Name: "case", Status: "passed"}}}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			err := candidate.checkMCPDeployBehaviorTraffic(100)
			if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrMCPDeployBehaviorRequired) {
				t.Fatalf("promotion returned %v", err)
			}
			if err := candidate.checkMCPDeployBehaviorTraffic(0); err != nil {
				t.Fatalf("zero traffic was blocked: %v", err)
			}
		})
	}
}
