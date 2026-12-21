package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresBackupVerificationTool = "gregale_get_postgres_backup_verification_status"

func (m *management) getPostgresBackupVerificationStatus(ctx context.Context, args postgresRestoreDrillScheduleArgs) (any, error) {
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	status, err := m.client.GetManagedPostgresBackupVerificationStatus(ctx, target.Organization, target.DatabaseID)
	if err != nil {
		return nil, err
	}
	if status.DatabaseID != target.DatabaseID {
		return nil, invalid("invalid_response", "backup verification did not match the selected database")
	}
	return &guardedRead{value: status, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while reading backup verification")
		}
		return nil
	}}, nil
}

const postgresBackupCheckTool = "gregale_check_postgres_backup"

type postgresBackupCheckArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	MaxAge      string `json:"max_age" jsonschema:"Maximum age of the original archive capture, such as 24h or 7d"`
}

func (m *management) checkPostgresBackup(ctx context.Context, args postgresBackupCheckArgs) (any, error) {
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	check, err := m.client.GetManagedPostgresBackupCheck(ctx, target.Organization, target.DatabaseID, maxAge)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: check, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed during the backup check")
		}
		return nil
	}}, nil
}
