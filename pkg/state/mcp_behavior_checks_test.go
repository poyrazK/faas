package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// checkMCPBehaviorGate walks the behavior part of the gate's store contract
// (ADR-20261129075023): the baseline carries the listing's checks; a check
// with failed behavior needs a behavior override; overrides are claimed for
// every needed kind or none; a refused check is never accepted when its
// candidate goes live.
func checkMCPBehaviorGate(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	gate := st.(state.MCPContractStore)
	checks := json.RawMessage(`{"version":1,"cases":[{"name":"finds","kind":"tool","target":"search","expected_result":{},"match":"subset"}]}`)
	if _, err := st.(state.MCPListingStore).PutMCPListing(ctx, state.MCPListing{AccountID: accountID, AppID: appID, Title: "Search",
		Endpoint: "https://search.example/mcp", Tools: []state.MCPListingTool{}, Contract: json.RawMessage(`{"tools":[{"name":"search"}]}`),
		ContractSHA256: contractSHA('a'), BehaviorChecks: checks, BehaviorChecksSHA256: contractSHA('c')}); err != nil {
		t.Fatal(err)
	}
	base, err := gate.MCPContractBaseline(ctx, appID)
	if err != nil || base.BehaviorChecksSHA256 != contractSHA('c') || len(base.BehaviorChecks) == 0 {
		t.Fatalf("baseline = %+v, %v", base, err)
	}
	deploy := func() string {
		d, err := st.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:behavior-" + uuid.NewString(), Status: state.DeployPending})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	override := func(kind, deploymentID string) state.MCPContractOverride {
		o, err := gate.CreateMCPContractOverride(ctx, state.MCPContractOverride{AppID: appID, AccountID: accountID, Kind: kind,
			Reason: "planned", CreatedBy: "user:" + accountID, ExpiresAt: time.Now().Add(time.Hour), DeploymentID: deploymentID}, 5)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	failed := state.MCPContractCheck{AppID: appID, AccountID: accountID, BaselineSHA256: contractSHA('a'), CandidateSHA256: contractSHA('a'),
		Candidate: json.RawMessage(`{"tools":[{"name":"search"}]}`), Verdict: state.MCPContractUnchanged,
		Behavior: json.RawMessage(`{"checks_sha256":"c","passed":0,"failed":1,"results":[]}`), BehaviorFailed: 1}
	needs := state.MCPContractClaims{Behavior: state.MCPContractClaimAny}

	// Refused without an override, recorded, and not accepted when live.
	failed.DeploymentID = deploy()
	recorded, err := gate.RecordMCPContractCheck(ctx, failed, needs)
	if !errors.Is(err, state.ErrMCPBehaviorOverrideRequired) || recorded.BehaviorFailed != 1 || recorded.BehaviorOverrideID != "" || len(recorded.Behavior) == 0 {
		t.Fatalf("refused = %+v, %v", recorded, err)
	}
	if err := st.MarkDeploymentLive(ctx, failed.DeploymentID); err != nil {
		t.Fatal(err)
	}
	if list, _ := gate.ListMCPContractChecks(ctx, accountID, appID, 10); len(list) != 1 || list[0].AcceptedAt != nil {
		t.Fatalf("refused check accepted: %+v", list)
	}

	// Other kinds never admit it, and a missing kind consumes none.
	failed.DeploymentID = deploy()
	scan := override(state.MCPContractOverrideKindToolScan, failed.DeploymentID)
	if _, err := gate.RecordMCPContractCheck(ctx, failed, needs); !errors.Is(err, state.ErrMCPBehaviorOverrideRequired) {
		t.Fatalf("tool_scan override admitted behavior: %v", err)
	}
	behavior := override(state.MCPContractOverrideKindBehavior, failed.DeploymentID)
	both := failed
	both.ToolScan, both.ToolScanHigh, both.ToolScanNewHigh = json.RawMessage(`{"findings":[]}`), 1, 1
	both.DeploymentID = deploy()
	onlyBehavior := override(state.MCPContractOverrideKindBehavior, both.DeploymentID)
	if _, err := gate.RecordMCPContractCheck(ctx, both, state.MCPContractClaims{ToolScan: state.MCPContractClaimBound, Behavior: state.MCPContractClaimBound}); !errors.Is(err, state.ErrMCPToolScanOverrideRequired) {
		t.Fatalf("missing tool_scan = %v", err)
	}
	open, _ := gate.ListOpenMCPContractOverrides(ctx, accountID, appID)
	if !hasOverride(open, onlyBehavior.ID) {
		t.Fatalf("behavior override consumed although the tool_scan one was missing: %+v", open)
	}

	// A behavior override admits it, is consumed, and the check is accepted.
	recorded, err = gate.RecordMCPContractCheck(ctx, failed, needs)
	if err != nil || recorded.BehaviorOverrideID != behavior.ID {
		t.Fatalf("admitted = %+v, %v", recorded, err)
	}
	if recorded.ToolScanOverrideID != "" || recorded.OverrideID != "" {
		t.Fatalf("admission claimed kinds it did not need: %+v (tool_scan override %s)", recorded, scan.ID)
	}
	open, _ = gate.ListOpenMCPContractOverrides(ctx, accountID, appID)
	if hasOverride(open, behavior.ID) {
		t.Fatalf("behavior override still open after admission: %+v", open)
	}
	if err := st.MarkDeploymentLive(ctx, failed.DeploymentID); err != nil {
		t.Fatal(err)
	}
	list, _ := gate.ListMCPContractChecks(ctx, accountID, appID, 10)
	for _, c := range list {
		if c.DeploymentID == failed.DeploymentID && c.AcceptedAt == nil {
			t.Fatalf("admitted check not accepted: %+v", c)
		}
	}
}

func hasOverride(open []state.MCPContractOverride, id string) bool {
	for _, o := range open {
		if o.ID == id {
			return true
		}
	}
	return false
}

// adr: 20261129075023
func TestMemStoreMCPBehaviorGate(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkMCPBehaviorGate(t, ctx, store, accountID, appID)
}

// adr: 20261129075023
func TestPgStoreMCPBehaviorGate(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkMCPBehaviorGate(t, ctx, store, accountID, appID)
}
