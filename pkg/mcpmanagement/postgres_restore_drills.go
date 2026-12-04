package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRestoreDrillsTool = "gregale_list_postgres_restore_drills"
const postgresRestoreDrillCheckTool = "gregale_check_postgres_restore_drill"
const postgresRestoreDrillPlanTool = "gregale_plan_postgres_restore_drill"

type postgresRestoreDrillsArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	Limit       int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100, default 20"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous page for this database"`
}

type postgresRestoreDrillCheckArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	MaxAge      string `json:"max_age" jsonschema:"Maximum age of the latest drill's successful SQL check, such as 24h or 7d"`
}

type postgresRestoreDrillPlanArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	PointInTime string `json:"point_in_time,omitempty" jsonschema:"Optional RFC3339 restore point to validate"`
	ExpectTable string `json:"expect_table,omitempty" jsonschema:"Optional unquoted schema.table to check when the drill runs"`
}

func registerPostgresRestoreDrills(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, postgresRestoreDrillsTool, "Read restore drill history for a database bound to a consented app and environment. Includes unsuccessful attempts, pending cleanup and whether each run matches the current source data identity. Requires postgres:read. Reads metadata only.", m.listPostgresRestoreDrills)
		register(s, m, postgresRestoreDrillCheckTool, "Evaluate the restore drill freshness gate for a database bound to a consented app and environment. Give a maximum age such as 7d. Returns the same verdict as the CLI with the relevant run IDs, restore point and cleanup step. Requires postgres:read. Reads recorded metadata only.", m.checkPostgresRestoreDrill)
		register(s, m, postgresRestoreDrillPlanTool, "Plan a restore drill for a database bound to a consented app and environment. Returns reported restore bounds, current branch capacity, and command arguments when ready. Requires postgres:read. Reads metadata and leaves the database idle.", m.planPostgresRestoreDrill)
	}
}

func (m *management) planPostgresRestoreDrill(ctx context.Context, args postgresRestoreDrillPlanArgs) (any, error) {
	req, err := api.ParseManagedPostgresRestoreDrillPlanRequest(args.PointInTime, args.ExpectTable)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	plan, err := m.client.PlanManagedPostgresRestoreDrill(ctx, target.Organization, target.DatabaseID, req)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: plan, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while planning the restore drill")
		}
		return nil
	}}, nil
}

func (m *management) checkPostgresRestoreDrill(ctx context.Context, args postgresRestoreDrillCheckArgs) (any, error) {
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	check, err := m.client.GetManagedPostgresRestoreDrillCheck(ctx, target.Organization, target.DatabaseID, maxAge)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: check, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while checking restore drill freshness")
		}
		return nil
	}}, nil
}

func (m *management) listPostgresRestoreDrills(ctx context.Context, args postgresRestoreDrillsArgs) (any, error) {
	limit := args.Limit
	if limit == 0 {
		limit = api.ManagedPostgresRestoreDrillDefaultLimit
	}
	if limit < 1 || limit > api.ManagedPostgresRestoreDrillMaxLimit || len(args.Cursor) > 36 {
		return nil, invalid("invalid_argument", "use a limit from 1 to 100 and a next_cursor from the selected database")
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	page, err := m.client.ListManagedPostgresRestoreDrills(ctx, target.Organization, target.DatabaseID, limit, args.Cursor)
	if err != nil {
		return nil, err
	}
	if page.SourceDatabaseID != target.DatabaseID || page.Items == nil || len(page.Items) > limit ||
		page.NextCursor != "" && (len(page.Items) != limit || page.NextCursor != page.Items[len(page.Items)-1].RunID || page.NextCursor == args.Cursor) {
		return nil, invalid("invalid_response", "invalid page of restore drill history")
	}
	for _, run := range page.Items {
		if run.SourceDatabaseID != target.DatabaseID {
			return nil, invalid("invalid_response", "restore drill belongs to another database")
		}
	}
	return &guardedRead{value: page, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while reading restore drill history")
		}
		return nil
	}}, nil
}
