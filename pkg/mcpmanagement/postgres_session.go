package mcpmanagement

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresSessionTool = "gregale_get_postgres_session"

type postgresSessionArgs struct {
	App          string     `json:"app" jsonschema:"App slug the database is bound to"`
	Project      string     `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment  string     `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database     string     `json:"database" jsonschema:"Canonical database UUID from the incident report"`
	PID          int32      `json:"pid" jsonschema:"Positive PostgreSQL process ID"`
	BackendStart *time.Time `json:"backend_start,omitempty" jsonschema:"Expected RFC3339 backend start time from the incident sample"`
}

func (m *management) getPostgresSession(ctx context.Context, args postgresSessionArgs) (any, error) {
	if m.opts.AllowedApps != nil {
		return nil, invalid("app_access_denied", "session inspection requires account-wide PostgreSQL read access")
	}
	id, err := uuid.Parse(args.Database)
	if err != nil || id == uuid.Nil || id.String() != args.Database || args.PID <= 0 ||
		(args.BackendStart != nil && args.BackendStart.IsZero()) {
		return nil, invalid("invalid_argument", "session inspection requires a database UUID, a positive PID and a valid backend start when provided")
	}
	boundTarget := func(ctx context.Context) (postgresdiagnosis.IncidentTarget, error) {
		return m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database, true)
	}
	selected, err := boundTarget(ctx)
	if err != nil {
		return nil, err
	}
	result, err := m.client.LookupManagedPostgresSession(ctx, selected.Organization, selected.DatabaseID, args.PID, args.BackendStart)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		current, err := boundTarget(ctx)
		if err != nil {
			return err
		}
		if current != selected {
			return invalid("app_access_denied", "the app, environment or database binding changed during session inspection")
		}
		return nil
	}}, nil
}
