package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresIncidentTool = "gregale_get_postgres_incident"

type postgresIncidentArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	Since       string `json:"since,omitempty" jsonschema:"Positive duration of at most 30 days (default 30m)"`
}

func registerPostgresIncident(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, postgresIncidentTool, "Triage a database bound to a consented app and environment using serving release metadata, cached provider health, recorded wakes, connection budget and app-wide PostgreSQL span statistics. App-wide spans require separate diagnostic consent. Returns reason codes and a recommended next action. Read-only; never wakes the database.", m.getPostgresIncident)
	}
}

func (m *management) getPostgresIncident(ctx context.Context, args postgresIncidentArgs) (any, error) {
	lookback, err := postgresdiagnosis.IncidentLookback(args.Since)
	if err != nil {
		return nil, invalid("invalid_argument", "since must be a positive duration up to 30 days, such as 30m or 7d")
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	diagnosticApp, diagnosticErr := m.requestApp(ctx, args.App)
	allowDependencies := diagnosticErr == nil && diagnosticApp.ID == target.AppID
	report := postgresdiagnosis.ReadIncident(ctx, m.client, target, lookback, allowDependencies)
	return &guardedRead{value: report, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed during incident inspection")
		}
		if allowDependencies {
			app, err := m.requestApp(ctx, args.App)
			if err != nil {
				return err
			}
			if app.ID != target.AppID {
				return invalid("request_access_denied", "diagnostic app identity changed during incident inspection")
			}
		}
		return nil
	}}, nil
}

func (m *management) boundPostgresTarget(ctx context.Context, slug, project, environment, database string) (postgresdiagnosis.IncidentTarget, error) {
	app, env, err := m.appEnvironment(ctx, slug, project, environment, false)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	if app.Slug != slug || !m.appIDAllowed(app.ID) || app.ID == "" {
		return postgresdiagnosis.IncidentTarget{}, invalid("app_access_denied", "app identity is outside consent")
	}
	id, err := m.boundDatabase(ctx, slug, project, environment, database)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	return postgresdiagnosis.IncidentTarget{App: slug, AppID: app.ID, Scope: normalizedScope(environment),
		ProjectID: env.ProjectID, EnvironmentID: env.ID, Organization: m.client.ProjectOrganization(), DatabaseID: id}, nil
}
