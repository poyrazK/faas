package imaged

// adr: 20261129075023 — the deploy gate runs the listing's behavior checks
// against every production candidate: a failed check needs a behavior
// override, and only read-only tools are called.

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

const readOnlySearchTool = `{"name":"search","inputSchema":{"type":"object","properties":{"q":{"type":"string"}}},"annotations":{"readOnlyHint":true}}`

func TestApplyMCPToolContractBehavior(t *testing.T) {
	const checks = `{"version":1,"cases":[{"name":"finds three","kind":"tool","target":"search","arguments":{"q":"x"},"expected_result":{"structuredContent":{"count":3}}}]}`
	for _, tc := range []struct {
		name           string
		served         string
		callResult     string
		overrides      []string
		wantStatus     string
		wantCode       string
		wantFailed     int
		wantResultCode string
		wantOverridden bool
		wantCalls      int
		wantOpen       int
	}{
		{name: "passing check ships", served: "[" + readOnlySearchTool + "]",
			callResult: `{"content":[{"type":"text","text":"3"}],"structuredContent":{"count":3,"took_ms":4}}`,
			wantStatus: apihostingreceipt.SmokeVerified, wantCalls: 1},
		{name: "changed result blocks", served: "[" + readOnlySearchTool + "]",
			callResult: `{"content":[{"type":"text","text":"2"}],"structuredContent":{"count":2}}`,
			wantStatus: apihostingreceipt.SmokeFailed, wantCode: apihostingreceipt.SmokeErrorMCPBehaviorFailed, wantFailed: 1,
			wantResultCode: mcphosting.CaseResultMismatch, wantCalls: 1},
		{name: "behavior override admits it", served: "[" + readOnlySearchTool + "]",
			callResult: `{"content":[],"structuredContent":{"count":2}}`, overrides: []string{state.MCPContractOverrideKindBehavior},
			wantStatus: apihostingreceipt.SmokeVerified, wantFailed: 1, wantResultCode: mcphosting.CaseResultMismatch, wantOverridden: true, wantCalls: 1},
		{name: "other kinds do not admit it", served: "[" + readOnlySearchTool + "]",
			callResult: `{"content":[],"structuredContent":{"count":2}}`,
			overrides:  []string{state.MCPContractOverrideKindContract, state.MCPContractOverrideKindToolScan},
			wantStatus: apihostingreceipt.SmokeFailed, wantCode: apihostingreceipt.SmokeErrorMCPBehaviorFailed, wantFailed: 1,
			wantResultCode: mcphosting.CaseResultMismatch, wantCalls: 1, wantOpen: 2},
		{name: "tool that dropped readOnlyHint is not called", served: "[" + searchTool + "]",
			callResult: `{"content":[],"structuredContent":{"count":3}}`,
			wantStatus: apihostingreceipt.SmokeFailed, wantCode: apihostingreceipt.SmokeErrorMCPBehaviorFailed, wantFailed: 1,
			wantResultCode: mcphosting.CaseToolNotReadOnly},
		{name: "tool error fails the check", served: "[" + readOnlySearchTool + "]",
			callResult: `{"content":[{"type":"text","text":"down"}],"isError":true}`,
			wantStatus: apihostingreceipt.SmokeFailed, wantCode: apihostingreceipt.SmokeErrorMCPBehaviorFailed, wantFailed: 1,
			wantResultCode: mcphosting.CaseToolError, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			store := state.NewMemStore()
			account, err := store.CreateAccount(ctx, "behavior@example.test", "pro")
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "search", RAMMB: 256, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			candidate, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:candidate", Scope: state.DefaultEnvScope})
			if err != nil {
				t.Fatal(err)
			}
			contract, sum := promisedContract(t, "["+readOnlySearchTool+"]")
			_, canonical, checksSHA, err := mcphosting.LoadBehaviorChecks([]byte(checks))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.PutMCPListing(ctx, state.MCPListing{AccountID: account.ID, AppID: app.ID, Title: "Search",
				Endpoint: "https://search.gregale.app/mcp", Tools: []state.MCPListingTool{}, Contract: contract, ContractSHA256: sum,
				BehaviorChecks: canonical, BehaviorChecksSHA256: checksSHA}); err != nil {
				t.Fatal(err)
			}
			for _, kind := range tc.overrides {
				if _, err := store.CreateMCPContractOverride(ctx, state.MCPContractOverride{AppID: app.ID, AccountID: account.ID, Kind: kind,
					Reason: "planned", CreatedBy: "user:" + account.ID, ExpiresAt: time.Now().Add(time.Hour), DeploymentID: candidate.ID}, 5); err != nil {
					t.Fatal(err)
				}
			}
			gw := &mcpCandidate{tools: tc.served, callResult: tc.callResult}
			server := httptest.NewServer(gw.handler(candidate.ID))
			defer server.Close()
			gate := ToolContractGate{
				Verifier: apihostingreceipt.Verifier{BaseURL: server.URL, RequestTimeout: time.Second, RetryInterval: 5 * time.Millisecond,
					Authorize: func(context.Context, string, string, time.Time) error { return nil }},
				Store: store, Secrets: probeSecrets{}, NodeName: "node-1",
			}
			smoke, err := ApplyMCPToolContract(ctx, gate, app, candidate, apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz"})
			if err != nil {
				t.Fatal(err)
			}
			if smoke.Status != tc.wantStatus || smoke.ErrorCode != tc.wantCode {
				t.Fatalf("smoke = %s/%s (%s), want %s/%s", smoke.Status, smoke.ErrorCode, smoke.Error, tc.wantStatus, tc.wantCode)
			}
			if tc.wantCode == apihostingreceipt.SmokeErrorMCPBehaviorFailed && !strings.Contains(smoke.Error, "finds three: "+tc.wantResultCode) {
				t.Fatalf("behavior refusal does not name the check: %q", smoke.Error)
			}
			behavior := smoke.MCPContract.Behavior
			if behavior == nil || behavior.Failed != tc.wantFailed || behavior.ChecksSHA256 != checksSHA || behavior.Overridden != tc.wantOverridden ||
				len(behavior.Results) != 1 || behavior.Results[0].Code != tc.wantResultCode {
				t.Fatalf("receipt behavior = %+v", behavior)
			}
			if tc.wantResultCode == mcphosting.CaseResultMismatch && behavior.Results[0].Path != "$.structuredContent.count" {
				t.Fatalf("mismatch path = %q", behavior.Results[0].Path)
			}
			if len(gw.toolCalls) != tc.wantCalls {
				t.Fatalf("tool calls = %v, want %d", gw.toolCalls, tc.wantCalls)
			}
			checks, _ := store.ListMCPContractChecks(ctx, account.ID, app.ID, 10)
			if len(checks) != 1 || checks[0].BehaviorFailed != tc.wantFailed || (checks[0].BehaviorOverrideID != "") != tc.wantOverridden ||
				len(checks[0].Behavior) == 0 {
				t.Fatalf("checks = %+v", checks)
			}
			if open, _ := store.ListOpenMCPContractOverrides(ctx, account.ID, app.ID); len(open) != tc.wantOpen {
				t.Fatalf("open overrides = %+v, want %d", open, tc.wantOpen)
			}
		})
	}
}

// A listing without behavior checks runs none and records no run.
func TestApplyMCPToolContractWithoutBehaviorChecks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	store := state.NewMemStore()
	account, _ := store.CreateAccount(ctx, "nochecks@example.test", "pro")
	app, _ := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "search", RAMMB: 256, IdleTimeoutS: 60})
	candidate, _ := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:c", Scope: state.DefaultEnvScope})
	contract, sum := promisedContract(t, "["+readOnlySearchTool+"]")
	if _, err := store.PutMCPListing(ctx, state.MCPListing{AccountID: account.ID, AppID: app.ID, Title: "Search",
		Endpoint: "https://search.gregale.app/mcp", Tools: []state.MCPListingTool{}, Contract: contract, ContractSHA256: sum}); err != nil {
		t.Fatal(err)
	}
	gw := &mcpCandidate{tools: "[" + readOnlySearchTool + "]"}
	server := httptest.NewServer(gw.handler(candidate.ID))
	defer server.Close()
	gate := ToolContractGate{Verifier: apihostingreceipt.Verifier{BaseURL: server.URL, RequestTimeout: time.Second, RetryInterval: 5 * time.Millisecond,
		Authorize: func(context.Context, string, string, time.Time) error { return nil }}, Store: store, Secrets: probeSecrets{}, NodeName: "node-1"}
	smoke, err := ApplyMCPToolContract(ctx, gate, app, candidate, apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz"})
	if err != nil || smoke.Status != apihostingreceipt.SmokeVerified || smoke.MCPContract.Behavior != nil || len(gw.toolCalls) != 0 {
		t.Fatalf("smoke = %+v err = %v calls = %v", smoke, err, gw.toolCalls)
	}
}
