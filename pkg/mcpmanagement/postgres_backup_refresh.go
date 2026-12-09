package mcpmanagement

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	planPostgresBackupRefreshTool  = "gregale_plan_postgres_backup_refresh"
	applyPostgresBackupRefreshTool = "gregale_apply_postgres_backup_refresh"
	getPostgresBackupRefreshTool   = "gregale_get_postgres_backup_refresh"
)

type postgresBackupRefreshRunArgs struct {
	postgresRestoreDrillScheduleArgs
	OperationID string `json:"operation_id" jsonschema:"Exact operation UUID returned by the refresh plan"`
}

type postgresBackupRefreshApplyArgs struct {
	postgresBackupRefreshRunArgs
	PlanDigest string `json:"plan_digest" jsonschema:"Exact plan digest returned by the refresh plan"`
}

type postgresBackupRefreshPlan struct {
	api.ManagedPostgresBackupRefreshPlan
	OperationID string `json:"operation_id"`
}

func registerPostgresBackupRefresh(s *mcp.Server, m *management) {
	if !m.hasCapability(api.ScopeManagedPostgresRead) {
		return
	}
	register(s, m, getPostgresBackupRefreshTool, "Read one backup refresh for a consented PostgreSQL binding. A passing receipt confirms archive delivery, a temporary restore, a SQL check, and cleanup.", m.getPostgresBackupRefresh)
	if !m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage) {
		return
	}
	register(s, m, planPostgresBackupRefreshTool, "Review the database's exact private destination and daily schedule. A refresh exports a fresh archive, delivers it to that bucket, verifies that archive in a temporary database, and cleans up. The daily schedule keeps its slot. Storage and verification usage applies. Returns an operation ID and digest for human approval.", m.planPostgresBackupRefresh)
	// Hosted credentials are subject to the native human-approval gate.
	if m.opts.AllowWrites && m.remote() {
		registerTool(s, m, applyPostgresBackupRefreshTool, "Request human approval to deliver and verify the reviewed PostgreSQL backup. Use the operation ID and digest from the plan with the same consented app, environment, and database. After approval or an uncertain reply, retry the same request or read gregale_get_postgres_backup_refresh.", false, m.applyPostgresBackupRefresh)
	}
}

func (m *management) planPostgresBackupRefresh(ctx context.Context, args postgresRestoreDrillScheduleArgs) (any, error) {
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	plan, err := m.client.PlanManagedPostgresBackupRefresh(ctx, target.Organization, target.DatabaseID)
	if err != nil {
		return nil, err
	}
	if !m.appIDAllowed(plan.BucketAppID) {
		return nil, invalid("app_access_denied", "the backup destination app is outside consent")
	}
	return &guardedRead{value: postgresBackupRefreshPlan{ManagedPostgresBackupRefreshPlan: plan, OperationID: uuid.NewString()}, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err == nil && current != target {
			return invalid("app_access_denied", "the database binding changed during backup refresh planning")
		}
		return err
	}}, nil
}

func (m *management) applyPostgresBackupRefresh(ctx context.Context, args postgresBackupRefreshApplyArgs) (any, error) {
	if !m.opts.AllowWrites || !m.remote() || !m.hasCapability(api.ScopeManagedPostgresRead) || !m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage) {
		return nil, invalid("write_access_denied", "backup refresh requires a writable hosted connection with PostgreSQL and storage management")
	}
	app, env, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, true)
	if err != nil {
		return nil, err
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	if target.AppID != app.ID || target.EnvironmentID != env.ID || target.ProjectID != env.ProjectID {
		return nil, invalid("app_access_denied", "the database binding changed while authorizing backup refresh")
	}
	_, err = m.client.GetManagedPostgresBackupRefresh(ctx, target.Organization, target.DatabaseID, args.OperationID)
	if err != nil {
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Status != http.StatusNotFound {
			return nil, err
		}
		plan, err := m.client.PlanManagedPostgresBackupRefresh(ctx, target.Organization, target.DatabaseID)
		if err != nil {
			return nil, err
		}
		if !m.appIDAllowed(plan.BucketAppID) {
			return nil, invalid("app_access_denied", "the backup destination app is outside consent")
		}
	}
	current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	if current != target {
		return nil, invalid("app_access_denied", "the database binding changed while reviewing the backup destination")
	}
	return m.client.StartManagedPostgresBackupRefresh(ctx, target.Organization, target.DatabaseID, args.OperationID,
		api.StartManagedPostgresBackupRefreshRequest{PlanDigest: args.PlanDigest})
}

func (m *management) getPostgresBackupRefresh(ctx context.Context, args postgresBackupRefreshRunArgs) (any, error) {
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	run, err := m.client.GetManagedPostgresBackupRefresh(ctx, target.Organization, target.DatabaseID, args.OperationID)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: run, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err == nil && current != target {
			return invalid("app_access_denied", "the database binding changed while reading the backup refresh")
		}
		return err
	}}, nil
}
