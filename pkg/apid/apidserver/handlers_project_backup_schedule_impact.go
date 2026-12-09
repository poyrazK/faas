package apidserver

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *server) previewProjectBackupScheduleImpact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRead(w, r) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	environmentIDs := query["environment_id"]
	if err != nil || len(query["database"]) != 1 || len(query["daily_at_utc"]) != 1 ||
		(len(query) != 2 && (len(query) != 3 || len(environmentIDs) == 0)) {
		api.WriteProblem(w, api.ErrValidation("database and daily_at_utc are required; environment_id is optional"))
		return
	}
	database := query.Get("database")
	minute, err := api.ParseProjectEnvironmentBackupScheduleProposal(database, query.Get("daily_at_utc"))
	if err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return
	}
	evidence, ok := s.readProjectBackupScheduleEvidence(w, r, acct, database, environmentIDs)
	if ok {
		writeJSON(w, http.StatusOK, evidence.impactAt(minute))
	}
}

func (s *server) recommendProjectBackupSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRead(w, r) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	valid := err == nil && len(query["database"]) == 1 && len(query["window_utc"]) == 1
	for key, values := range query {
		switch key {
		case "database", "window_utc", "environment_id":
		case "minimum_headroom_seconds":
			valid = valid && len(values) == 1
		default:
			valid = false
		}
	}
	if !valid {
		api.WriteProblem(w, api.ErrValidation("database and window_utc are required; minimum_headroom_seconds and environment_id are optional"))
		return
	}
	var minimumHeadroomSeconds int64
	if query.Has("minimum_headroom_seconds") {
		minimumHeadroomSeconds, err = strconv.ParseInt(query.Get("minimum_headroom_seconds"), 10, 64)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("minimum_headroom_seconds must be a non-negative duration in whole seconds"))
			return
		}
	}
	database, window := query.Get("database"), query.Get("window_utc")
	minutes, err := api.ParseProjectBackupScheduleWindow(database, window, minimumHeadroomSeconds)
	if err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return
	}
	evidence, ok := s.readProjectBackupScheduleEvidence(w, r, acct, database, query["environment_id"])
	if !ok {
		return
	}
	result := api.ProjectBackupScheduleRecommendations{
		WindowUTC: window, MinimumHeadroomSeconds: minimumHeadroomSeconds,
		Candidates: make([]api.ProjectBackupScheduleCandidate, 0, len(minutes)),
	}
	for _, minute := range minutes {
		result.Candidates = append(result.Candidates, evidence.impactAt(minute).ScheduleCandidate(minimumHeadroomSeconds))
	}
	result.Rank()
	first := result.Candidates[0].ProposedNextRunAt.UTC()
	result.Impact = evidence.impactAt(int16(first.Hour()*60 + first.Minute()))
	writeJSON(w, http.StatusOK, result)
}

func (s *server) requireProjectBackupScheduleRead(w http.ResponseWriter, r *http.Request) bool {
	if s.canReadPromotionPostgres(r) {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL read access required",
		"Read backup schedule timing with postgres:read or admin and an authorized organization role."))
	return false
}

func (s *server) readProjectBackupScheduleEvidence(w http.ResponseWriter, r *http.Request, acct state.Account, database string, environmentIDs []string) (projectBackupScheduleEvidence, bool) {
	var evidence projectBackupScheduleEvidence
	if err := api.ValidateProjectBackupScheduleImpactEnvironmentIDs(environmentIDs); err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return evidence, false
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return evidence, false
	}
	reader, ok := s.store.(state.ProjectBackupScheduleImpactSnapshotReader)
	if !ok || s.managedPostgres == nil {
		api.WriteProblem(w, api.ErrCapacity("The project backup catalog is unavailable."))
		return evidence, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("The project PostgreSQL ownership could not be established."))
		return evidence, false
	}
	target := projectBackupScheduleTarget(ctx, acct.ID, project.ID)
	evidence.base = api.ProjectBackupScheduleImpact{
		Project: project.Slug, ProjectID: project.ID,
		ForecastBasis: api.BackupForecastCurrentScheduleHistory, Scope: api.BackupScheduleImpactProjectScope,
	}
	if len(environmentIDs) != 0 {
		evidence.base.Scope = api.BackupScheduleImpactSelectedScope
	}
	err = reader.ReadProjectBackupScheduleImpactSnapshot(ctx, acct.ID, project.ID, environmentIDs,
		func(ctx context.Context, db sqlc.DBTX, snapshots []state.ProjectEnvironmentBackupSnapshot, complete bool) error {
			evidence.base.CoverageComplete = complete
			return s.loadProjectBackupScheduleEvidence(ctx, db, target, snapshots, database, &evidence)
		})
	if err != nil {
		problem := api.AsProblem(err)
		if problem == nil {
			problem = api.ErrCapacity("The project backup schedule preview is unavailable.")
		}
		api.WriteProblem(w, problem)
		return evidence, false
	}
	return evidence, true
}

func projectBackupScheduleTarget(ctx context.Context, owner, projectID string) promotion.PostgresRecoveryTarget {
	grant, _ := projectaccess.From(ctx)
	return promotion.PostgresRecoveryTarget{
		AccountID: owner, ProjectID: projectID, OrganizationID: managedpostgres.Organization(ctx), OrganizationSlug: grant.Org.Slug,
	}
}

type projectBackupScheduleEvidence struct {
	base         api.ProjectBackupScheduleImpact
	observations []backupScheduleImpactObservation
	projection   backupScheduleProjection
}

func (e projectBackupScheduleEvidence) impactAt(minute int16) api.ProjectBackupScheduleImpact {
	impact := e.base
	impact.ProposedNextRunAt = api.NextManagedPostgresDailyBackup(impact.EvaluatedAt, minute)
	impact.DailyAtUTC = impact.ProposedNextRunAt.Format("15:04")
	impact.Environments = make([]api.ProjectBackupScheduleImpactEnvironment, 0, len(e.observations))
	for _, observation := range e.observations {
		impact.Environments = append(impact.Environments, observation.scheduleImpact(impact.EvaluatedAt, impact.ProposedNextRunAt, e.projection))
	}
	impact.Summarize()
	return impact
}

type backupScheduleImpactObservation struct {
	environment state.ProjectEnvironment
	workloads   []api.ProjectEnvironmentBackupWorkload
	check       api.ManagedPostgresBackupCheck
	bindings    []api.ProjectPromotionRecoveryBinding
}

func (s *server) loadProjectBackupScheduleEvidence(ctx context.Context, db sqlc.DBTX, target promotion.PostgresRecoveryTarget,
	snapshots []state.ProjectEnvironmentBackupSnapshot, database string, evidence *projectBackupScheduleEvidence) error {
	impact := &evidence.base
	tx, ok := db.(pgx.Tx)
	if !ok {
		return api.ErrCapacity("The project backup snapshot is unavailable.")
	}
	observations := make(map[pgtype.UUID][]backupScheduleImpactObservation)
	matchID := isBackupScheduleDatabaseID(database)
	for _, snapshot := range snapshots {
		env := snapshot.Environment
		target.Environment, target.ReleaseGraphMode = env.Slug, snapshot.ReleaseGraph
		target.Apps = make(map[string]state.App, len(snapshot.Apps))
		workloads := make([]api.ProjectEnvironmentBackupWorkload, 0, len(snapshot.Apps))
		for _, app := range snapshot.Apps {
			target.Apps[app.Slug] = app
			workloads = append(workloads, api.ProjectEnvironmentBackupWorkload{WorkloadSlug: app.Slug, AppID: app.ID})
		}
		var databases []api.ProjectEnvironmentBackupDatabase
		err := pgx.BeginFunc(ctx, tx, func(read pgx.Tx) error {
			var err error
			databases, err = promotion.ReadPostgresBackupChecks(ctx, read, s.managedPostgres, target, time.Duration(env.PromotionBackupMaxAgeSeconds)*time.Second)
			return err
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			impact.CoverageComplete = false
			continue
		}
		impact.EvaluatedEnvironmentCount++
		for _, row := range databases {
			check := row.BackupCheck
			if matchID && check.DatabaseID != database {
				continue
			}
			var id pgtype.UUID
			if err := id.Scan(check.DatabaseID); err != nil {
				return err
			}
			observations[id] = append(observations[id], backupScheduleImpactObservation{environment: env, workloads: workloads, check: check, bindings: row.Bindings})
		}
	}
	schedule, err := findScopedBackupSchedule(ctx, tx, target.OrganizationID, database, slices.Collect(maps.Keys(observations)))
	if err != nil {
		if problem := api.AsProblem(err); !impact.CoverageComplete && problem != nil && problem.Status == http.StatusNotFound {
			return api.ErrCapacity("The database could not be resolved with incomplete project backup evidence.")
		}
		return err
	}
	selected := observations[schedule.DatabaseID]
	impact.DatabaseID, impact.DatabaseName = schedule.DatabaseID.String(), schedule.DatabaseName
	impact.CurrentNextRunAt, impact.VerifyAfterDelivery = schedule.NextRunAt.Time.UTC(), schedule.VerifyAfterDelivery
	for _, observation := range selected {
		if observation.check.EvaluatedAt.After(impact.EvaluatedAt) {
			impact.EvaluatedAt = observation.check.EvaluatedAt
		}
	}
	evidence.observations = selected
	evidence.projection = readBackupScheduleProjection(ctx, tx, target.OrganizationID, impact.EvaluatedAt, schedule)
	return nil
}

func (o backupScheduleImpactObservation) scheduleImpact(evaluatedAt, proposedAt time.Time, projection backupScheduleProjection) api.ProjectBackupScheduleImpactEnvironment {
	row := api.ProjectBackupScheduleImpactEnvironment{
		Environment: o.environment.Slug, EnvironmentID: o.environment.ID, Workloads: o.workloads,
		PolicyRevision: o.environment.PromotionBackupPolicyRevision, BackupStatus: o.check.Status,
	}
	maxAge := o.environment.PromotionBackupMaxAgeSeconds
	if row.PolicyRevision <= 0 || maxAge <= 0 || !api.ValidPromotionBackupMaxAgeSeconds(maxAge) {
		row.BackupStatus = "unmonitored"
		return row
	}
	if o.check.CapturedAt == nil || o.check.Status != "passed" && o.check.Status != "stale" {
		return row
	}
	expiry := o.check.CapturedAt.Add(time.Duration(maxAge) * time.Second).UTC()
	row.BackupStatus = "passed"
	if expiry.Before(evaluatedAt) {
		row.BackupStatus = "stale"
	}
	startHeadroom := expiry.Sub(proposedAt).Seconds()
	row.FreshUntil, row.StartSecondsBeforeExpiry = &expiry, &startHeadroom
	row.CompletionForecast = projection.forecast(proposedAt, expiry)
	if latest := row.CompletionForecast.LatestCompletionAt; latest != nil {
		headroom := expiry.Sub(*latest).Seconds()
		row.CompletionSecondsBeforeExpiry = &headroom
	}
	return row
}
