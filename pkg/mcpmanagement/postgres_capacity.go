package mcpmanagement

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresCapacityTool = "gregale_preview_postgres_capacity"

func limitPostgresCapacityResponse(findings *postgresdiagnosis.CapacityFindings) {
	if data, err := json.Marshal(findings); err != nil || len(data) > maxResultBytes/2 {
		*findings = postgresdiagnosis.CapacityFindings{Status: "unknown", Code: "postgres_capacity_response_limit",
			Detail: "The database findings exceed the review's response limit.", NextAction: "preview_capacity_for_each_database"}
	}
}

type postgresCapacityArgs struct {
	App            string `json:"app" jsonschema:"App slug the database is bound to"`
	Project        string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment    string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database       string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	ExtraInstances int64  `json:"extra_instances" jsonschema:"Positive count of peak extra instances, including any additional rollout overlap"`
	PoolMax        int64  `json:"pool_max" jsonschema:"Maximum connections per additional instance (1–1000)"`
}

func registerPostgresCapacity(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, postgresCapacityTool, "Preview extra PostgreSQL connection demand for a database bound to the consented app and environment. Compares explicit extra instances times pool maximum with the current database-wide budget. Returns the calculation and snapshot expiry. Read-only; leaves the database asleep.", m.previewPostgresCapacity)
	}
}

func (m *management) previewPostgresCapacity(ctx context.Context, args postgresCapacityArgs) (any, error) {
	scenario, err := postgresdiagnosis.NewCapacityScenario(args.ExtraInstances, args.PoolMax)
	if err != nil {
		return nil, err
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	plan, err := postgresdiagnosis.ReadCapacityPlan(ctx, m.client, target, scenario)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: plan, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed during the capacity preview")
		}
		return nil
	}}, nil
}
