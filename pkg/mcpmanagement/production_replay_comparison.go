package mcpmanagement

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const (
	compareProductionReplaysTool = "gregale_compare_production_replays"
	getProductionComparisonTool  = "gregale_get_production_replay_comparison"
	getComparisonRepairTool      = "gregale_get_production_comparison_repair"
)

type productionReplayComparisonReadArgs struct {
	App                string `json:"app" jsonschema:"App with diagnostic consent"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original failed production promotion"`
	ComparisonID       string `json:"comparison_id" jsonschema:"Comparison UUID returned when the comparison was started"`
}

type productionReplayComparisonArgs struct {
	App                  string         `json:"app" jsonschema:"App with diagnostic consent"`
	PromotionAttemptID   string         `json:"promotion_attempt_id" jsonschema:"Failed production promotion that identifies the original GET"`
	BaselineDeploymentID string         `json:"baseline_deployment_id" jsonschema:"Exact last passing deployment ID from the incident bundle"`
	DeploymentID         string         `json:"deployment_id" jsonschema:"Exact deployment with the missing check from the incident bundle"`
	ComparisonID         string         `json:"comparison_id,omitempty" jsonschema:"Optional lowercase UUID. Reuse it with the same pair and fixture after an interrupted start."`
	Fixture              map[string]any `json:"fixture,omitempty" jsonschema:"Synthetic JSON fixture for both private runtimes. Defaults to an empty object."`
}

type productionComparisonRepairArgs struct {
	App          string `json:"app" jsonschema:"App with diagnostic consent"`
	ComparisonID string `json:"comparison_id" jsonschema:"Completed production replay comparison UUID"`
}

type productionReplayComparisonToolResult struct {
	api.ProductionReplayComparison
	Lookup *savedPlanReference `json:"lookup,omitempty"`
	Repair *savedPlanReference `json:"repair,omitempty"`
}

func registerProductionReplayComparisons(s *mcp.Server, m *management) {
	register(s, m, getProductionComparisonTool, "Read the two exact release receipts and blockers for an isolated GET comparison.", m.getProductionReplayComparison)
	register(s, m, getComparisonRepairTool, "Resolve a reproduced regression to its exact source revision and a command to start local repair.", m.getProductionComparisonRepair)
	register(s, m, getComparisonDraftTool, "Recover the reviewed comparison draft and read exact private preview verification status.", m.getProductionComparisonDraft)
	register(s, m, activeProductionRolloutTool, "Read an app's active production canary from a saved preview or production replay comparison. Includes the exact original GET evidence, current traffic, last outcome, and available advance, abort, or rollback review.", m.getActiveProductionRollout)
	register(s, m, listProductionRolloutOutcomesTool, "List retained production canaries started from saved preview or production replay comparisons. Filter by status or select an exact promotion attempt, and continue with next_before. Includes the original GET evidence, investigation when present, and current production traffic.", m.listProductionRolloutOutcomes)
	register(s, m, getPromotionRepairTool, "Read or resume a production repair by its original promotion attempt. Returns the exact failing GitHub release, local repair command, saved draft review, and exact private preview verification when available. Requires app diagnostic consent.", m.getPromotionRepair)
	register(s, m, getRepairPatchTool, "Recover a hosted repair patch validation run and its exact Git tree proof.", m.getRepairPatch)
	if m.opts.AllowWrites {
		registerTool(s, m, proposeRepairPatchTool, "Propose and verify a FastAPI handler repair from the recorded passing release. Returns a saved run ID and a lookup to resume.", false, m.proposeRepairPatch)
		registerTool(s, m, startRepairPatchTool, "Validate a Git diff in an isolated FastAPI sandbox. Returns a run ID to resume, including after disconnect.", false, m.startRepairPatch)
		registerTool(s, m, revalidateRepairPatchTool, "Revalidate an unpublished GitHub-generated repair against the current production base. Repeat for the same attempt and base to reopen the saved run. Draft publication requires a fresh approval.", false, m.revalidateRepairPatch)
		registerTool(s, m, reviewRepairPatchTool, "Review the exact diff and tested tree of a hosted repair run. Omit the pushed branch and commit to let Gregale create them after approval.", false, m.reviewRepairPatch)
		registerTool(s, m, subscribeRolloutOutcomesTool, "Subscribe an existing signed app webhook to recorded production rollout outcomes. The receiver stays subscribed across MCP reconnects. Requires app diagnostic consent and webhook management permission. Use an existing webhook ID.", false, m.subscribeRolloutOutcomes)
		register(s, m, planCanaryAdvanceTool, "Review exactly one stage of an active balanced comparison canary. Includes the predecessor, original GET proof and recorded health.", m.planCanaryAdvance)
		registerTool(s, m, applyCanaryAdvanceTool, "Advance an approved comparison canary by one reviewed stage. Reapply the same plan or read the comparison draft to recover a committed receipt.", false, m.applyCanaryAdvance)
		register(s, m, planCanaryAbortTool, "Review abort of an active balanced comparison canary. Pins its stage, traffic and predecessor, and returns a plan ID. Follow comparison status after apply.", m.planCanaryAbort)
		registerTool(s, m, applyCanaryAbortTool, "Apply an approved comparison canary abort. Restores the exact predecessor to 100% if the reviewed traffic still matches. Reuse the plan ID after an interrupted response, or read the draft by comparison ID.", false, m.applyCanaryAbort)
		registerTool(s, m, verifyComparisonPreviewTool, "Check the reviewed preview deployment in a private sandbox with the comparison's saved synthetic fixture.", false, m.verifyProductionComparisonPreview)
		registerTool(s, m, compareProductionReplaysTool, "Replay the same recorded GET using the same synthetic fixture on the last passing and suspect artifacts in private sandboxes. Returns a comparison ID and a status lookup.", false, m.compareProductionReplays)
	}
}

func (m *management) compareProductionReplays(ctx context.Context, a productionReplayComparisonArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(a.PromotionAttemptID) || !api.ValidDeploymentResponseCheckID(a.BaselineDeploymentID) ||
		!api.ValidDeploymentResponseCheckID(a.DeploymentID) {
		return nil, invalid("invalid_argument", "pass the exact pair and promotion attempt from the incident bundle")
	}
	id := a.ComparisonID
	if id == "" {
		id = uuid.NewString()
	} else if parsed, err := uuid.Parse(id); err != nil || parsed == uuid.Nil || parsed.String() != id {
		return nil, invalid("invalid_argument", "comparison_id must be a lowercase UUID")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	fixture, err := productionReplayComparisonFixture(ctx, a.Fixture)
	if err != nil {
		return nil, err
	}
	result, err := m.client.StartProductionReplayComparison(ctx, a.App, a.PromotionAttemptID, id, api.ProductionReplayComparisonRequest{
		BaselineDeploymentID:    a.BaselineDeploymentID,
		ProductionReplayRequest: api.ProductionReplayRequest{DeploymentID: a.DeploymentID, Fixture: fixture},
	})
	if err != nil {
		return nil, err
	}
	out := m.productionReplayComparisonResult(ctx, result)
	out.Lookup = &savedPlanReference{Tool: getProductionComparisonTool, Arguments: productionReplayComparisonReadArgs{
		App: a.App, PromotionAttemptID: a.PromotionAttemptID, ComparisonID: id,
	}}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, a.App, app.ID)
	}}, nil
}

func productionReplayComparisonFixture(ctx context.Context, value map[string]any) (json.RawMessage, error) {
	if value == nil {
		return json.RawMessage("{}"), nil
	}
	var fixture json.RawMessage
	var err error
	if call, ok := ctx.Value(toolRequestKey{}).(*mcp.CallToolRequest); ok && call.Params != nil {
		// The MCP schema validates the object. Use the original bytes so
		// its intermediate decoding cannot round numbers in the fixture.
		var input struct {
			Fixture json.RawMessage `json:"fixture"`
		}
		err = json.Unmarshal(call.Params.Arguments, &input)
		fixture = input.Fixture
	} else {
		fixture, err = json.Marshal(value)
	}
	if err != nil || len(fixture) == 0 || len(fixture) > api.APISandboxSeedMaxBytes {
		return nil, invalid("invalid_argument", "fixture must be a JSON object of up to 8192 bytes")
	}
	return fixture, nil
}

func (m *management) getProductionReplayComparison(ctx context.Context, a productionReplayComparisonReadArgs) (any, error) {
	if parsed, err := uuid.Parse(a.ComparisonID); !api.ValidDeploymentAttemptID(a.PromotionAttemptID) ||
		err != nil || parsed == uuid.Nil || parsed.String() != a.ComparisonID {
		return nil, invalid("invalid_argument", "pass the original promotion attempt and lowercase comparison UUID")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	result, err := m.client.GetProductionReplayComparison(ctx, a.App, a.PromotionAttemptID, a.ComparisonID)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: m.productionReplayComparisonResult(ctx, result), check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, a.App, app.ID)
	}}, nil
}

func (m *management) productionReplayComparisonResult(ctx context.Context, result api.ProductionReplayComparison) productionReplayComparisonToolResult {
	out := productionReplayComparisonToolResult{ProductionReplayComparison: result}
	if result.ReproducesRegression() && m.toolListedForContext(ctx, getComparisonRepairTool) {
		out.Repair = &savedPlanReference{Tool: getComparisonRepairTool, Arguments: productionComparisonRepairArgs{
			App: result.App, ComparisonID: result.ID,
		}}
	}
	return out
}

func (m *management) getProductionComparisonRepair(ctx context.Context, a productionComparisonRepairArgs) (any, error) {
	if !api.ValidProductionReplayComparisonID(a.ComparisonID) {
		return nil, invalid("invalid_argument", "pass a lowercase production replay comparison UUID")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	repair, _, err := previewrepro.ForReplayComparison(ctx, m.client, app, a.ComparisonID, false)
	if err != nil {
		return nil, err
	}
	out := struct {
		*previewrepro.ProductionRepairHandoff
		Draft *savedPlanReference `json:"draft,omitempty"`
	}{ProductionRepairHandoff: repair.Handoff()}
	if m.toolListedForContext(ctx, getComparisonDraftTool) {
		out.Draft = &savedPlanReference{Tool: getComparisonDraftTool, Arguments: a}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, a.App, app.ID)
	}}, nil
}
