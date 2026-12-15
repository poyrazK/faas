package mcpmanagement

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	recheckProductionReleaseTool = "gregale_recheck_production_release"
	getProductionReplayTool      = "gregale_get_production_replay"
)

type productionReplayArgs struct {
	App                string         `json:"app" jsonschema:"App with diagnostic consent"`
	PromotionAttemptID string         `json:"promotion_attempt_id" jsonschema:"Failed production promotion that identifies the original GET"`
	DeploymentID       string         `json:"deployment_id" jsonschema:"Exact deployment ID from the incident bundle replay action"`
	ReplayID           string         `json:"replay_id,omitempty" jsonschema:"Optional new lowercase UUID. Reuse it with the same fixture to recover an interrupted start."`
	Fixture            map[string]any `json:"fixture,omitempty" jsonschema:"Synthetic JSON fixture passed only to the isolated runtime. Defaults to an empty object."`
}

type productionReplayReadArgs struct {
	App                string `json:"app" jsonschema:"App with diagnostic consent"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original failed production promotion"`
	ReplayID           string `json:"replay_id" jsonschema:"Replay UUID returned when the check was started"`
}

func registerProductionReplays(s *mcp.Server, m *management) {
	register(s, m, getProductionReplayTool, "Read the status and exact response of an isolated production replay by ID.", m.getProductionReplay)
	if m.opts.AllowWrites {
		registerTool(s, m, recheckProductionReleaseTool, "Start a GET replay against the exact retained release in an expiring isolated sandbox. Supply synthetic test fixture data. Returns a replay ID and a status lookup.", false, m.recheckProductionRelease)
	}
}

func (m *management) recheckProductionRelease(ctx context.Context, args productionReplayArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) || !api.ValidDeploymentResponseCheckID(args.DeploymentID) {
		return nil, invalid("invalid_argument", "pass the promotion attempt and exact deployment ID from the incident bundle")
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	id := args.ReplayID
	if id == "" {
		id = uuid.NewString()
	} else if parsed, err := uuid.Parse(id); err != nil || parsed == uuid.Nil || parsed.String() != id {
		return nil, invalid("invalid_argument", "replay_id must be a lowercase UUID")
	}
	if args.Fixture == nil {
		args.Fixture = map[string]any{}
	}
	fixture, err := json.Marshal(args.Fixture)
	if err != nil || len(fixture) > api.APISandboxSeedMaxBytes {
		return nil, invalid("invalid_argument", "fixture must be a JSON object of up to 8192 bytes")
	}
	result, err := m.client.StartProductionReplay(ctx, args.App, args.PromotionAttemptID, id,
		api.ProductionReplayRequest{DeploymentID: args.DeploymentID, Fixture: fixture})
	if err != nil {
		return nil, err
	}
	out := struct {
		api.ProductionReplay
		Lookup savedPlanReference `json:"lookup"`
	}{result, savedPlanReference{Tool: getProductionReplayTool, Arguments: productionReplayReadArgs{
		App: args.App, PromotionAttemptID: args.PromotionAttemptID, ReplayID: id,
	}}}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, args.App, app.ID)
	}}, nil
}

func (m *management) getProductionReplay(ctx context.Context, args productionReplayReadArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) || !api.ValidDeploymentResponseCheckID(args.ReplayID) {
		return nil, invalid("invalid_argument", "pass the original promotion attempt and replay UUID")
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	result, err := m.client.GetProductionReplay(ctx, args.App, args.PromotionAttemptID, args.ReplayID)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, args.App, app.ID)
	}}, nil
}
