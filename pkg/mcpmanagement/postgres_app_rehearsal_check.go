package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresAppRehearsalCheckTool = "gregale_check_postgres_app_rehearsal"

type postgresAppRehearsalCheckArgs struct {
	App         string `json:"app" jsonschema:"App slug bound to the source database"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Consented source database name or ID"`
	MaxAge      string `json:"max_age" jsonschema:"Maximum age of the successful HTTP check, for example 24h or 7d"`
}

func (m *management) checkPostgresAppRehearsal(ctx context.Context, args postgresAppRehearsalCheckArgs) (any, error) {
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	check, err := m.client.GetPostgresAppRehearsalCheck(ctx, target.App, target.Scope, target.DatabaseID, maxAge)
	if err != nil {
		return nil, err
	}
	if check.AppID != target.AppID || check.ProjectID != target.ProjectID || check.EnvironmentID != target.EnvironmentID {
		return nil, invalid("app_access_denied", "the rehearsal evidence belongs to a different app or environment")
	}
	return &guardedRead{value: check, check: func(ctx context.Context) error {
		current, err := m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, target.DatabaseID, true)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while checking rehearsal evidence")
		}
		return nil
	}}, nil
}
