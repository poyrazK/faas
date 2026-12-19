package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const diagnosePostgresTool = "gregale_diagnose_postgres"

type postgresDiagnosisArgs struct {
	App         string `json:"app" jsonschema:"App slug"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	BindingKey  string `json:"binding_key,omitempty" jsonschema:"Runtime environment key; defaults to DATABASE_URL"`
}

func registerPostgresDiagnosis(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, diagnosePostgresTool, "Diagnose a Postgres binding, database health, restore readiness, latest restore lineage verification and latest release in one consented app environment. Reports the recovery verdict and read-only follow-up, latest drill attempt and successful check, missing bindings, serving releases and optional verification commands. The binding key defaults to DATABASE_URL. Metadata only.", m.diagnosePostgres)
	}
}

func (m *management) diagnosePostgres(ctx context.Context, args postgresDiagnosisArgs) (any, error) {
	key := args.BindingKey
	if key == "" {
		key = "DATABASE_URL"
	}
	if api.ValidateEnvKey(key) != nil {
		return nil, invalid("invalid_argument", "binding_key must be a valid environment key")
	}
	report := postgresdiagnosis.Report{
		App: args.App, RuntimeKey: key, Scope: normalizedScope(args.Environment),
		Organization: m.client.ProjectOrganization(), Bindings: []postgresdiagnosis.Binding{},
	}
	pageArgs := resourcePageArgs{App: args.App, Project: args.Project, Environment: args.Environment, Limit: 100}
	var target api.AppResourceInventoryItem
	var complete bool
	for range maxDatabasePages {
		got, err := m.resourceInventory(ctx, pageArgs, "databases")
		if err != nil {
			return nil, err
		}
		page := got.(api.AppResourceInventoryResponse)
		if pageArgs.Offset == 0 {
			report.AppID, report.ProjectID, report.EnvironmentID = page.AppID, page.ProjectID, page.EnvironmentID
		} else if page.AppID != report.AppID || page.ProjectID != report.ProjectID || page.EnvironmentID != report.EnvironmentID {
			return nil, invalid("invalid_response", "the app or environment changed while reading bindings")
		}
		for _, item := range page.Items {
			binding := item.Binding
			if binding.EnvironmentKey != key || binding.State == "deleted" {
				continue
			}
			target = item
			report.Bindings = append(report.Bindings, postgresdiagnosis.Binding{
				ID: binding.ID, EnvironmentKey: binding.EnvironmentKey, Access: binding.Access,
				State: binding.State, RotationPending: binding.RotationPending,
			})
		}
		if !page.HasMore {
			complete = true
			break
		}
		pageArgs.Offset = *page.NextOffset
	}
	bindingCheck := report.CheckBinding()
	databaseCheck := postgresdiagnosis.Check{Name: "database", Status: postgresdiagnosis.NotApplicable, Code: "database_not_selected", Detail: "No unique database was selected by this binding key."}
	if !complete {
		bindingCheck = postgresdiagnosis.Check{Name: "runtime_binding", Status: postgresdiagnosis.Unknown, Code: "bindings_unavailable", Detail: "The binding inventory exceeded the diagnosis read limit.", NextAction: "review_bindings"}
	}
	if complete && len(report.Bindings) == 1 {
		// The inventory is identity-checked against app and environment consent.
		// Read details only for that resolved database.
		report.Database = postgresdiagnosis.Database{ID: target.ID, Name: target.Name, State: target.State}
		var db api.ManagedPostgresDatabase
		var err error
		if report.Organization != "" {
			db, err = m.client.GetOrgManagedPostgresDatabase(ctx, report.Organization, target.ID)
		} else {
			db, err = m.client.GetManagedPostgresDatabase(ctx, target.ID)
		}
		if err != nil || db.ID != target.ID || db.Name != target.Name {
			databaseCheck = postgresdiagnosis.Check{Name: "database", Status: postgresdiagnosis.Unknown, Code: "database_metadata_unavailable", Detail: "Could not confirm the selected database metadata.", NextAction: "review_database"}
		} else {
			report.SetDatabase(db)
			databaseCheck = postgresdiagnosis.CheckDatabase(db)
		}
	}
	releaseCheck := report.CheckRelease(ctx, m.client, args.Environment != "")
	report.SetChecks(databaseCheck, bindingCheck, releaseCheck)
	if report.RestoreReadiness == nil {
		return report, nil
	}
	report.ReadRecovery(ctx, m.client)
	targetIdentity := postgresdiagnosis.IncidentTarget{
		App: report.App, AppID: report.AppID, Scope: report.Scope,
		ProjectID: report.ProjectID, EnvironmentID: report.EnvironmentID,
		Organization: report.Organization, DatabaseID: report.Database.ID,
	}
	return &guardedRead{value: report, check: func(ctx context.Context) error {
		current, err := m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, targetIdentity.DatabaseID, true)
		if err != nil {
			return err
		}
		if current != targetIdentity {
			return invalid("app_access_denied", "the app, environment or database binding changed while diagnosing Postgres")
		}
		return nil
	}}, nil
}
