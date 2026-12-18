package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRestoreDrillsTool = "gregale_list_postgres_restore_drills"
const postgresRestoreDrillCheckTool = "gregale_check_postgres_restore_drill"
const postgresRestoreDrillPlanTool = "gregale_plan_postgres_restore_drill"
const postgresRestoreDrillScheduleTool = "gregale_get_postgres_restore_drill_schedule"

const postgresRecoveryStatusTool = "gregale_get_postgres_recovery_status"

type postgresRecoveryStatusArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
	MaxAge      string `json:"max_age,omitempty" jsonschema:"Maximum age of a passing restore check, such as 24h or 7d (default 7d)"`
}

type postgresRestoreDrillScheduleArgs struct {
	App         string `json:"app" jsonschema:"App slug the database is bound to"`
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database    string `json:"database" jsonschema:"Database name or ID from gregale_list_databases"`
}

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
		register(s, m, environmentBackupCoverageTool, "Review the last backup policy evaluation for each consented protected environment. Includes overdue and unmonitored environments, evaluation timestamps, counts for visible rows, and exact read-only follow-up arguments. Follow next_cursor even on empty pages. Requires PostgreSQL and project environment read access.", m.listEnvironmentPostgresBackupCoverage)
		register(s, m, environmentBackupAlertsTool, "List recorded active PostgreSQL backup alerts across the selected organization or personal account, rechecked against current evidence and environment consent. Results include the earliest expiry, available per-database completion forecasts, and exact read-only follow-ups. Follow next_cursor across pages, including empty ones. A false coverage_complete means some candidates could not be evaluated or returned within consent. Requires PostgreSQL and project environment read access.", m.listEnvironmentPostgresBackupAlerts)
		register(s, m, environmentBackupCheckTool, "Check current portable backup readiness for an entire destination environment, optionally with an explicit maximum capture age. Returns one verdict per database, affected bindings, and the first expiry for a complete passing check. When multiple passing backups risk expiring before the next refresh, proactive_batch_follow_up can point to an early batch preview. Partial environment consent returns an incomplete verdict. Read-only; requires postgres:read and native PostgreSQL operations preview.", m.checkEnvironmentPostgresBackups)
		register(s, m, environmentBackupSchedulePreviewTool, "Preview a new daily UTC start for an existing PostgreSQL backup schedule in one named environment. Compare the proposed start and a projection based on current schedule history with the archive's freshness deadline. Requires PostgreSQL and project environment read access and consent for the destination workloads. Read-only.", m.previewEnvironmentPostgresBackupSchedule)
		register(s, m, projectBackupScheduleImpactTool, "Compare a proposed daily UTC PostgreSQL backup start across protected environments in one project. Reports the least known completion headroom, per-environment risk, and whether the selected scope was fully evaluated. Named environment consent limits the scope. Requires project environment and PostgreSQL read access. Read-only.", m.previewProjectPostgresBackupSchedule)
		register(s, m, projectBackupScheduleRecommendationsTool, "Rank daily UTC backup starts in a window across protected environments in one project. Pass environment_ids to limit the comparison to exact consented environments. Recommends a time only with complete evidence and sufficient completion headroom. Read-only.", m.recommendProjectPostgresBackupSchedule)
		register(s, m, projectBackupScheduleHistoryTool, "List applied reviewed PostgreSQL backup schedule changes for one database, newest first. Each visible item includes its revision state, first backup headroom verdict, and exact check arguments. For evidence, call gregale_check_project_postgres_backup_schedule_first_run with project, plan_id, and the item database_id as database. Follow next_cursor even on empty pages. Coverage is incomplete when consent hides entries. Requires PostgreSQL and project environment read access.", m.listProjectPostgresBackupScheduleHistory)
		register(s, m, projectBackupScheduleIssuesTool, "List first-backup issues for current reviewed PostgreSQL schedule revisions in one project. Includes failed delivery or verification, missed headroom, unavailable evidence, and pending runs past their reviewed deadline. Pass diagnose=true to include pinned pending diagnostics and terminal follow-ups in the page. Pass promotion_plan_id from a backup-refused promotion to diagnose issues for its exact destination and recorded blockers and get recovery actions. This requires access to the promotion apply tool. Overdue items include issue_code first_run_overdue, deadline_at, observed_at, and limiting_environment_id. Follow next_cursor even on empty pages. Coverage is incomplete when consent hides issues. For exact evidence use gregale_check_project_postgres_backup_schedule_first_run with project, plan_id, and the item database_id as database. Requires PostgreSQL and project environment read access.", m.listProjectPostgresBackupScheduleIssues)
		register(s, m, projectBackupScheduleFirstRunTool, "Read the first backup for an exact reviewed schedule plan. Reports the headroom gate verdict for the pinned revision and UTC start. Poll while headroom_gate is pending. Pending diagnostics include the recorded reason, phase timing, last progress, retry time when available, and an exact next read. Terminal results include measured headroom, notification receipts, and a follow-up when available. Requires PostgreSQL and project environment read access and consent for each reviewed environment and workload.", m.checkProjectPostgresBackupScheduleFirstRun)
		register(s, m, projectBackupScheduleRecoveryStatusTool, "Read the approved recovery linked to an exact reviewed PostgreSQL schedule plan. Give project, database and plan_id to get the recorded operation, verification result and current promotion backup check links. Pass check_promotion=true to recheck the saved backup policies for the reviewed environments and read all current database blockers. Supply promotion_plan_id to also get retry guidance for the original promotion refused by the backup gate. This requires access to apply that promotion. Requires PostgreSQL and project environment read access and consent for the reviewed environments and workloads.", m.getProjectPostgresBackupScheduleRecovery)
		if m.hasCapability(api.ScopeManagedPostgresManage) && m.hasCapability(api.ScopeStorageManage) {
			register(s, m, projectBackupScheduleRecoveryTool, "Preview a retryable delivery failure for an exact project, database, and reviewed schedule plan. Returns a blocker or a digest and exact approval arguments for a human to start the existing backup refresh. Requires PostgreSQL management, storage access, and consent for the reviewed environments, workloads, and destination app. Read-only.", m.previewProjectPostgresBackupScheduleRecovery)
			// Creating the review plan persists a record even before CLI approval.
			if m.opts.AllowWrites {
				registerTool(s, m, projectBackupScheduleChangePlanTool, "Prepare an expiring project PostgreSQL schedule plan for human review. Records the selected start, existing private bucket, and affected environments without changing the schedule. Use the plan ID with the CLI apply command after review. Requires PostgreSQL management and storage access and checks workload and bucket app consent.", false, m.planProjectPostgresBackupScheduleChange)
			}
		}
		register(s, m, postgresBackupCheckTool, "Check that the latest portable backup delivery has a passing receipt and its original archive capture meets a maximum age such as 24h. Uses the same read-only verdict as the CLI. Requires postgres:read, a consented database binding, and native PostgreSQL operations preview.", m.checkPostgresBackup)
		register(s, m, postgresBackupVerificationTool, "Read portable backup delivery and verification receipts for a database bound to a consented app and environment. Includes cleanup and whether the latest delivery was verified. Requires postgres:read and native PostgreSQL operations preview.", m.getPostgresBackupVerificationStatus)
		register(s, m, postgresRestoreDrillsTool, "Read restore drill history for a database bound to a consented app and environment. Includes unsuccessful attempts, pending cleanup and whether each run matches the current source data identity. Requires postgres:read. Reads metadata only.", m.listPostgresRestoreDrills)
		register(s, m, postgresRestoreDrillCheckTool, "Evaluate the restore drill freshness gate for a database bound to a consented app and environment. Give a maximum age such as 7d. Returns the same verdict as the CLI with the relevant run IDs, restore point and cleanup step. Requires postgres:read. Reads recorded metadata only.", m.checkPostgresRestoreDrill)
		register(s, m, postgresRestoreDrillPlanTool, "Plan a restore drill for a database bound to a consented app and environment. Returns reported restore bounds, current branch capacity, and command arguments when ready. Requires postgres:read. Reads metadata and leaves the database idle.", m.planPostgresRestoreDrill)
		register(s, m, postgresRestoreDrillScheduleTool, "Read restore drill schedule, branch billing, retry blockers and passing evidence for a database bound to a consented app and environment. Requires postgres:read. Reads recorded metadata only.", m.getPostgresRestoreDrillSchedule)
		register(s, m, listPostgresRecoveryTool, "List PostgreSQL recovery for a selected project environment or one of its consented apps. Each database appears once with its bindings, last passing check, latest drill ID, and exact read-only follow-up. Incomplete evidence returns unknown. Requires postgres:read.", m.listPostgresRecovery)
		register(s, m, postgresRecoveryStatusTool, "Read recovery status for one database bound to a consented app and environment. Returns recorded drill evidence, schedule blockers, alert delivery and an exact read-only follow-up when needed. Requires postgres:read.", m.getPostgresRecoveryStatus)

	}
}

func (m *management) getPostgresRecoveryStatus(ctx context.Context, args postgresRecoveryStatusArgs) (any, error) {
	maxAge := api.ManagedPostgresRecoveryDefaultMaxAge
	if args.MaxAge != "" {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	status, err := m.client.GetManagedPostgresRecoveryStatus(ctx, target.Organization, target.DatabaseID, maxAge)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: status, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while reading recovery status")
		}
		return nil
	}}, nil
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

func (m *management) getPostgresRestoreDrillSchedule(ctx context.Context, args postgresRestoreDrillScheduleArgs) (any, error) {
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	schedule, err := m.client.GetManagedPostgresRestoreDrillSchedule(ctx, target.Organization, target.DatabaseID)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: schedule, check: func(ctx context.Context) error {
		current, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while reading the restore drill schedule")
		}
		return nil
	}}, nil
}
