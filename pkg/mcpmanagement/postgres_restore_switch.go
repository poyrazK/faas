package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresRestoreSwitchPreviewTool = "gregale_preview_postgres_restore_switch"

type postgresRestoreSwitchPreviewArgs struct {
	App            string `json:"app" jsonschema:"App slug the database is bound to"`
	Project        string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment    string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database       string `json:"database" jsonschema:"Bound source database name or ID"`
	TargetName     string `json:"target_name" jsonschema:"New name for the restored database"`
	RehearsalRunID string `json:"rehearsal_run_id,omitempty" jsonschema:"Optional app recovery rehearsal UUID to verify for the same release and point"`
	PointInTime    string `json:"point_in_time,omitempty" jsonschema:"Exact RFC3339 time to restore. Omit with rehearsal_run_id to use the recorded restore point"`
}

func (m *management) previewPostgresRestoreSwitch(ctx context.Context, args postgresRestoreSwitchPreviewArgs) (any, error) {
	if !api.ValidManagedPostgresDatabaseName(args.TargetName) {
		return nil, invalid("invalid_argument", "target_name must be a valid managed PostgreSQL database name")
	}
	point := args.PointInTime
	if args.RehearsalRunID != "" && !api.ValidPostgresAppRehearsalID(args.RehearsalRunID) {
		return nil, invalid("invalid_argument", "rehearsal_run_id must be a lowercase rehearsal UUID")
	}
	if point != "" {
		if _, err := time.Parse(time.RFC3339Nano, point); err != nil {
			return nil, invalid("invalid_argument", "point_in_time must be a valid RFC3339 time")
		}
	} else if args.RehearsalRunID == "" {
		return nil, invalid("invalid_argument", "supply point_in_time or rehearsal_run_id")
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	if point == "" {
		// Resolve consent before reading the receipt. Preview admission still
		// checks that the original release, binding and receipt qualify.
		receipt, err := m.readBoundPostgresAppRehearsal(ctx, target, args.RehearsalRunID)
		if err != nil {
			return nil, err
		}
		point, err = postgresdiagnosis.RehearsalRestorePoint(receipt)
		if err != nil {
			return nil, invalid("invalid_response", err.Error())
		}
	}
	preview, err := m.client.PreviewDatabaseRestoreSwitch(ctx, target.App, api.CreateDatabaseSwitchRequest{
		DatabaseID: target.DatabaseID, Name: args.TargetName, PointInTime: point, Scope: target.Scope, RehearsalRunID: args.RehearsalRunID,
	})
	if err != nil {
		return nil, err
	}
	if preview.AppID != target.AppID {
		return nil, invalid("invalid_response", "restore switch preview did not match the consented app")
	}
	// This tool's binding consent covers the selected app.
	preview.OtherAppNames = nil
	return &guardedRead{value: preview, check: func(ctx context.Context) error {
		current, err := m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, target.DatabaseID, true)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while previewing the switch")
		}
		return nil
	}}, nil
}
