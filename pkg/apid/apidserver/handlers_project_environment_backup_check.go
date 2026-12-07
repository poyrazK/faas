package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *server) getProjectEnvironmentBackupCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.canReadPromotionPostgres(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL read access required",
			"Read the destination's PostgreSQL backup evidence with postgres:read or admin and an authorized organization role."))
		return
	}
	query := r.URL.Query()
	follow, err := api.ParseProjectEnvironmentBackupRefreshRef(query.Get("database_id"), query.Get("refresh_id"))
	if follow == nil && (query.Has("database_id") || query.Has("refresh_id")) {
		err = api.ErrValidation("database_id and refresh_id must both be canonical UUIDs")
	}
	if err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return
	}
	var requestedAge time.Duration
	if query.Has("max_age") {
		var err error
		requestedAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(query.Get("max_age"))
		if err != nil {
			api.WriteProblem(w, api.AsProblem(err))
			return
		}
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	canPlanRefresh := s.canPlanEnvironmentBackupRefresh(r)
	options := environmentBackupReadOptions{canPlanRefresh: canPlanRefresh && s.postgresExports != nil, forecastSchedule: true}
	report, problem := s.readProjectEnvironmentBackupCheck(r.Context(), acct, project, r.PathValue("environment"), requestedAge, follow, options)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if canPlanRefresh {
		grant, _ := projectaccess.From(r.Context())
		report.BatchFollowUp = report.BackupBatchPlanningAction(grant.Org.Slug)
		report.ProactiveBatchFollowUp = report.ProactiveBackupBatchPlanningAction(grant.Org.Slug)
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *server) canPlanEnvironmentBackupRefresh(r *http.Request) bool {
	p, ok := principalFrom(r)
	if !ok || s.postgresBackupSchedules == nil || s.postgresBackupVerifications == nil ||
		!principalHasScope(p, api.ScopesManagedPostgresManageSurface) ||
		!principalHasScope(p, []string{api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage}) {
		return false
	}
	_, shared := projectaccess.From(r.Context())
	return !shared || authz.AuthorizeOrgAction(r.Context(), authz.OrgActionManagePostgres, nil) == nil
}

type environmentBackupReadOptions struct {
	canPlanRefresh        bool
	forecastSchedule      bool
	scheduleProposal      *environmentBackupScheduleProposal
	reviewedEnvironmentID string
}

func (s *server) readProjectEnvironmentBackupCheck(ctx context.Context, acct state.Account, project state.Project, slug string, requestedAge time.Duration, follow *api.ProjectEnvironmentBackupRefreshRef, options environmentBackupReadOptions) (api.ProjectEnvironmentBackupCheckResponse, *api.Problem) {
	reader, ok := s.store.(state.ProjectEnvironmentBackupSnapshotReader)
	if !ok || s.managedPostgres == nil {
		return api.ProjectEnvironmentBackupCheckResponse{}, api.ErrCapacity("The destination backup catalog is unavailable.")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		return api.ProjectEnvironmentBackupCheckResponse{}, api.ErrCapacity("The destination PostgreSQL ownership could not be established.")
	}
	grant, _ := projectaccess.From(ctx)
	report := api.ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: project.Slug, ProjectID: project.ID, Environment: slug, EvaluatedAt: time.Now().UTC(),
		Status: "incomplete", Code: "environment_backup_check_evidence_incomplete",
		Workloads: []api.ProjectEnvironmentBackupWorkload{}, Databases: []api.ProjectEnvironmentBackupDatabase{},
	}
	var age time.Duration
	var warnBefore int64
	err = reader.ReadProjectEnvironmentBackupSnapshot(ctx, acct.ID, project.ID, slug, requestedAge > 0,
		func(ctx context.Context, db sqlc.DBTX, environment state.ProjectEnvironment, apps []state.App, graph bool) error {
			if options.reviewedEnvironmentID != "" && environment.ID != options.reviewedEnvironmentID {
				return api.NewProblem(http.StatusConflict, api.BackupSchedulePromotionEnvironmentChanged,
					"Reviewed environment changed", "The current environment has a different identity from the reviewed schedule plan.")
			}
			report.EnvironmentID = environment.ID
			report.Policy = projectEnvironmentBackupPolicy(environment)
			warnBefore = environment.PromotionBackupWarnBeforeSeconds
			age = requestedAge
			report.MaxAgeSource = "explicit"
			if age == 0 {
				age = time.Duration(environment.PromotionBackupMaxAgeSeconds) * time.Second
				report.MaxAgeSource = "policy"
			}
			if age == 0 {
				if options.scheduleProposal != nil {
					return api.ErrValidation("an enabled environment backup policy is required to preview schedule timing")
				}
				if options.reviewedEnvironmentID != "" {
					return api.NewProblem(http.StatusConflict, api.BackupSchedulePromotionPolicyDisabled,
						"Backup policy disabled", "The reviewed environment has no enabled backup policy.")
				}
				return api.ErrValidation("max_age is required when the destination has no enabled backup policy")
			}
			report.MaxAgeSeconds = age.Seconds()
			workloads := make(map[string]state.App, len(apps))
			for _, app := range apps {
				workloads[app.Slug] = app
			}
			target := promotion.PostgresRecoveryTarget{
				AccountID: acct.ID, ProjectID: project.ID, OrganizationID: managedpostgres.Organization(ctx),
				OrganizationSlug: grant.Org.Slug, Environment: slug, Apps: workloads, ReleaseGraphMode: graph,
			}
			databases, err := promotion.ReadPostgresBackupChecks(ctx, db, s.managedPostgres, target, age)
			if err != nil {
				return err
			}
			report.Databases = databases
			for _, app := range apps {
				report.Workloads = append(report.Workloads, api.ProjectEnvironmentBackupWorkload{WorkloadSlug: app.Slug, AppID: app.ID})
			}
			if proposal := options.scheduleProposal; proposal != nil {
				preview, err := readEnvironmentBackupSchedulePreview(ctx, db, target.OrganizationID, report, *proposal)
				if err != nil {
					return err
				}
				proposal.preview = preview
			} else if options.reviewedEnvironmentID == "" {
				if err := readEnvironmentBackupRefreshes(ctx, db, target, &report, follow, age, time.Duration(warnBefore)*time.Second, options); err != nil {
					return err
				}
			}
			report.InventoryComplete = true
			report.Status, report.Code = "ready", "environment_backup_check_passed"
			if len(databases) == 0 {
				report.Status, report.Code = "not_applicable", "environment_backup_check_no_bindings"
			} else {
				report.EvaluatedAt = databases[0].BackupCheck.EvaluatedAt
			}
			for _, row := range databases {
				if !row.BackupCheck.Passed {
					report.Status, report.Code = "blocked", "environment_backup_check_blocked"
					break
				}
			}
			return nil
		})
	if err != nil {
		switch {
		case api.AsProblem(err) != nil:
			return report, api.AsProblem(err)
		case errors.Is(err, state.ErrNotFound):
			return report, projectEnvironmentNotFound(project.Slug, slug)
		case report.MaxAgeSeconds == 0:
			return report, api.ErrCapacity("The destination backup inventory could not be read.")
		}
		// Never return a successful or partial verdict if the snapshot failed.
		report.Status, report.Code = "incomplete", "environment_backup_check_evidence_incomplete"
		report.InventoryComplete = false
		report.Workloads = []api.ProjectEnvironmentBackupWorkload{}
		report.Databases = []api.ProjectEnvironmentBackupDatabase{}
	}
	if deadline, databaseID := report.FreshnessDeadline(age); !deadline.IsZero() {
		secondsRemaining := deadline.Sub(report.EvaluatedAt).Seconds()
		report.FreshUntil, report.SecondsRemaining, report.FirstExpiringDatabaseID = &deadline, &secondsRemaining, databaseID
	}
	if options.reviewedEnvironmentID == "" {
		report.ActiveAlert = report.BackupExpiryAlert(warnBefore, grant.Org.Slug)
	}
	report.NextSteps = report.BackupNextSteps()
	return report, nil
}

// readEnvironmentBackupRefreshes uses the already deduplicated database
// inventory and its read transaction. Foreign database and operation IDs
// never select rows outside that inventory.
func readEnvironmentBackupRefreshes(ctx context.Context, db sqlc.DBTX, target promotion.PostgresRecoveryTarget, report *api.ProjectEnvironmentBackupCheckResponse, follow *api.ProjectEnvironmentBackupRefreshRef, age, warnBefore time.Duration, options environmentBackupReadOptions) error {
	databases := report.Databases
	params := sqlc.ReadEnvironmentPostgresBackupRefreshesParams{OrgID: target.OrganizationID}
	if follow != nil {
		if !slices.ContainsFunc(databases, func(row api.ProjectEnvironmentBackupDatabase) bool {
			return row.BackupCheck.DatabaseID == follow.DatabaseID
		}) {
			return environmentBackupRefreshNotFound()
		}
		_ = params.FollowDatabaseID.Scan(follow.DatabaseID)
		_ = params.FollowOperationID.Scan(follow.OperationID)
	}
	if len(databases) == 0 {
		return nil
	}
	byID := make(map[string]*api.ProjectEnvironmentBackupDatabase, len(databases))
	for i := range databases {
		row := &databases[i]
		id := row.BackupCheck.DatabaseID
		var uuid pgtype.UUID
		if err := uuid.Scan(id); err != nil {
			return err
		}
		params.DatabaseIds = append(params.DatabaseIds, uuid)
		byID[id] = row
	}
	records, err := sqlc.New().ReadEnvironmentPostgresBackupRefreshes(ctx, db, params)
	if err != nil {
		return err
	}
	var forecastIDs []pgtype.UUID
	for _, record := range records {
		row := byID[record.DatabaseID.String()]
		row.DatabaseName = record.DatabaseName
		if record.OperationID.Valid {
			row.Refresh = &api.ProjectEnvironmentBackupRefreshStatus{
				OperationID: record.OperationID.String(), State: record.RefreshState,
				ArchiveID: record.ArchiveID.String(), ErrorCode: record.ErrorCode,
			}
		}
		row.RefreshPlanAvailable = record.CanPlan.Bool && row.BackupCheck.Status == "stale" &&
			row.DeliveryErrorCode == "" && (row.Refresh == nil || row.Refresh.Done())
		if report.MaxAgeSource == "policy" {
			var nextRun *time.Time
			if record.NextRunAt.Valid {
				nextRun = &record.NextRunAt.Time
			}
			row.ScheduleTiming = row.BackupScheduleTiming(age, warnBefore, nextRun, record.VerifyAfterDelivery, record.ActiveRefreshID.String())
			if options.forecastSchedule && prepareEnvironmentBackupForecast(*row, record.ScheduledStartKnown) {
				forecastIDs = append(forecastIDs, record.DatabaseID)
			}
		}
	}
	if len(forecastIDs) != 0 {
		readEnvironmentBackupForecasts(ctx, db, target.OrganizationID, databases[0].BackupCheck.EvaluatedAt, forecastIDs, byID)
	}
	for _, record := range records {
		row := byID[record.DatabaseID.String()]
		if row.ScheduleTiming != nil {
			canPlan := options.canPlanRefresh && record.CanPlan.Bool
			row.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(*row, target.OrganizationSlug, canPlan)
			if forecast := row.ScheduleTiming.CompletionForecast; forecast != nil {
				forecast.FollowUp = report.BackupCompletionFollowUp(*row, target.OrganizationSlug, canPlan)
			}
		}
	}
	if follow != nil && byID[follow.DatabaseID].Refresh == nil {
		return environmentBackupRefreshNotFound()
	}
	return nil
}

func environmentBackupRefreshNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Backup refresh not found", "No such backup refresh for a database bound to this destination.")
}
