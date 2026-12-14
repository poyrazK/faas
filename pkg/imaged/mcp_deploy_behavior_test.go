package imaged

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentMCPBehaviorGate(t *testing.T) {
	spec, _, err := mcphosting.LoadDeployBehavior("/mcp", []byte(`{"version":1,"cases":[{"name":"finds three","kind":"tool","target":"search","expected_result":{"structuredContent":{"count":3}}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	stage, err := json.Marshal(state.StageState{MCPDeployBehavior: &spec})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, tools, result, code string
		calls                     int
	}{
		{"correct result", "[" + readOnlySearchTool + "]", `{"content":[],"structuredContent":{"count":3}}`, "", 1},
		{"wrong result", "[" + readOnlySearchTool + "]", `{"content":[{"type":"text","text":"DO_NOT_REPORT_RESULT"}],"structuredContent":{"count":2}}`, mcphosting.CaseResultMismatch, 1},
		{"write hint", "[" + searchTool + "]", "", mcphosting.CaseToolNotReadOnly, 0},
		{"missing tool", `[]`, "", mcphosting.CaseToolNotFound, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw := &mcpCandidate{tools: tc.tools, callResult: tc.result}
			server := httptest.NewServer(gw.handler("candidate"))
			defer server.Close()
			gate := ToolContractGate{Verifier: apihostingreceipt.Verifier{BaseURL: server.URL, RequestTimeout: time.Second, RetryInterval: 5 * time.Millisecond,
				Authorize: func(context.Context, string, string, time.Time) error { return nil }}}
			got, err := ApplyMCPDeployBehavior(t.Context(), gate, state.App{Slug: "search"}, state.Deployment{ID: "candidate", StageState: stage}, apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified})
			if err != nil {
				t.Fatal(err)
			}
			report := got.MCPDeployBehavior
			if report == nil || report.ChecksSHA256 != spec.SHA256 || len(report.Results) != 1 || report.Results[0].Code != tc.code || report.Results[0].Name != "finds three" || report.Results[0].Target != "search" {
				t.Fatalf("bad receipt: %+v", report)
			}
			if len(gw.toolCalls) != tc.calls || (got.Status == apihostingreceipt.SmokeVerified) != (tc.code == "") {
				t.Fatalf("status %s, calls %v", got.Status, gw.toolCalls)
			}
			if strings.Contains(got.Error, "DO_NOT_REPORT_RESULT") {
				t.Fatal("server result leaked")
			}
		})
	}
}
