package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type environmentBackupScheduleProposal struct {
	database   string
	dailyAtUTC string
	minute     int16
	preview    api.ProjectEnvironmentBackupSchedulePreview
}

func (s *server) previewProjectEnvironmentBackupSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.canReadPromotionPostgres(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL read access required",
			"Read backup schedule timing with postgres:read or admin and an authorized organization role."))
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 2 || len(query["database"]) != 1 || len(query["daily_at_utc"]) != 1 {
		api.WriteProblem(w, api.ErrValidation("database and daily_at_utc are required"))
		return
	}
	proposal := environmentBackupScheduleProposal{database: query.Get("database"), dailyAtUTC: query.Get("daily_at_utc")}
	proposal.minute, err = api.ParseProjectEnvironmentBackupScheduleProposal(proposal.database, proposal.dailyAtUTC)
	if err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	report, problem := s.readProjectEnvironmentBackupCheck(r.Context(), acct, project, r.PathValue("environment"), 0, nil,
		environmentBackupReadOptions{scheduleProposal: &proposal})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !report.InventoryComplete || proposal.preview.DatabaseID == "" {
		api.WriteProblem(w, api.ErrCapacity("The environment backup schedule preview is unavailable."))
		return
	}
	writeJSON(w, http.StatusOK, proposal.preview)
}

func readEnvironmentBackupSchedulePreview(ctx context.Context, db sqlc.DBTX, orgID string, report api.ProjectEnvironmentBackupCheckResponse, proposal environmentBackupScheduleProposal) (api.ProjectEnvironmentBackupSchedulePreview, error) {
	var preview api.ProjectEnvironmentBackupSchedulePreview
	if report.Policy == nil || report.Policy.Revision <= 0 || report.Policy.MaxAgeSeconds <= 0 ||
		!api.ValidPromotionBackupMaxAgeSeconds(report.Policy.MaxAgeSeconds) {
		return preview, api.ErrValidation("an enabled environment backup policy is required to preview schedule timing")
	}
	var ids []pgtype.UUID
	checks := make(map[string]api.ManagedPostgresBackupCheck, len(report.Databases))
	matchID := isBackupScheduleDatabaseID(proposal.database)
	for _, row := range report.Databases {
		check := row.BackupCheck
		if matchID && check.DatabaseID != proposal.database {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(check.DatabaseID); err != nil {
			return preview, err
		}
		ids = append(ids, id)
		checks[check.DatabaseID] = check
	}
	schedule, err := findScopedBackupSchedule(ctx, db, orgID, proposal.database, ids)
	if err != nil {
		return preview, err
	}
	check := checks[schedule.DatabaseID.String()]
	preview = api.ProjectEnvironmentBackupSchedulePreview{
		Project: report.ProjectSlug, ProjectID: report.ProjectID, Environment: report.Environment, EnvironmentID: report.EnvironmentID,
		DatabaseID: check.DatabaseID, DatabaseName: schedule.DatabaseName, Workloads: report.Workloads, PolicyRevision: report.Policy.Revision,
		EvaluatedAt: check.EvaluatedAt, BackupStatus: check.Status, DailyAtUTC: proposal.dailyAtUTC,
		CurrentNextRunAt: schedule.NextRunAt.Time.UTC(), ProposedNextRunAt: api.NextManagedPostgresDailyBackup(check.EvaluatedAt, proposal.minute),
		VerifyAfterDelivery: schedule.VerifyAfterDelivery, ForecastBasis: api.BackupForecastCurrentScheduleHistory,
	}
	if check.CapturedAt == nil || check.Status != "passed" && check.Status != "stale" {
		return preview, nil
	}
	expiry := check.CapturedAt.Add(time.Duration(report.Policy.MaxAgeSeconds) * time.Second).UTC()
	startHeadroom := expiry.Sub(preview.ProposedNextRunAt).Seconds()
	preview.FreshUntil, preview.StartSecondsBeforeExpiry = &expiry, &startHeadroom
	projection := readBackupScheduleProjection(ctx, db, orgID, preview.EvaluatedAt, schedule)
	preview.CompletionForecast = projection.forecast(preview.ProposedNextRunAt, expiry)
	if latest := preview.CompletionForecast.LatestCompletionAt; latest != nil {
		completionHeadroom := expiry.Sub(*latest).Seconds()
		preview.CompletionSecondsBeforeExpiry = &completionHeadroom
	}
	return preview, nil
}

func isBackupScheduleDatabaseID(database string) bool {
	id, err := uuid.Parse(database)
	return err == nil && id != uuid.Nil && id.String() == database
}

func findScopedBackupSchedule(ctx context.Context, db sqlc.DBTX, orgID, database string, ids []pgtype.UUID) (sqlc.ReadEnvironmentPostgresBackupRefreshesRow, error) {
	var schedule sqlc.ReadEnvironmentPostgresBackupRefreshesRow
	if len(ids) != 0 {
		records, err := sqlc.New().ReadEnvironmentPostgresBackupRefreshes(ctx, db, sqlc.ReadEnvironmentPostgresBackupRefreshesParams{OrgID: orgID, DatabaseIds: ids})
		if err != nil {
			return schedule, err
		}
		matchID := isBackupScheduleDatabaseID(database)
		for _, record := range records {
			if matchID && record.DatabaseID.String() != database || !matchID && record.DatabaseName != database {
				continue
			}
			if schedule.DatabaseID.Valid {
				return schedule, api.ErrValidation("the database name is ambiguous in the selected scope; use its UUID")
			}
			schedule = record
		}
	}
	if !schedule.DatabaseID.Valid {
		return schedule, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Database not found", "No such PostgreSQL database is bound to the selected environment scope.")
	}
	if !schedule.NextRunAt.Valid {
		return schedule, api.NewProblem(http.StatusConflict, api.CodeConflict, "Backup schedule required", "Enable a backup schedule before previewing a change to its daily time.")
	}
	return schedule, nil
}
