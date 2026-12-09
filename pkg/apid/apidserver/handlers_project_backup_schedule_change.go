package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const projectBackupSchedulePlanTTL = 10 * time.Minute

func (s *server) planProjectBackupScheduleChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var request api.PlanProjectBackupScheduleChangeRequest
	if err := decodeJSONSized(r, &request, 24<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid backup schedule plan request"))
		return
	}
	minute, err := request.Validate()
	if err != nil {
		api.WriteProblem(w, api.AsProblem(err))
		return
	}
	store, target, project, ctx, ok := s.backupScheduleChangeContext(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var plan api.ProjectBackupScheduleChangePlan
	var fingerprint string
	err = store.WithProjectBackupScheduleChangeTx(ctx, func(tx pgx.Tx) error {
		evidence, err := s.loadScheduleChangeEvidence(ctx, tx, target, project.Slug, request.Database, request.EnvironmentIDs)
		if err != nil {
			return err
		}
		row, err := state.ReadProjectBackupScheduleChangeSchedule(ctx, tx, evidence.base.DatabaseID, target.OrganizationID, false)
		if err != nil {
			return err
		}
		impact := evidence.impactAt(minute)
		now, err := state.ProjectBackupScheduleChangeTime(ctx, tx)
		if err != nil {
			return err
		}
		switch {
		case row.UtcMinute == minute:
			return api.ErrValidation("the proposed UTC time is already configured")
		case row.RunID.Valid || row.RefreshRun || row.LeaseUntil.Valid && row.LeaseUntil.Time.After(now):
			return backupScheduleChangeProblem("schedule_busy", "A backup delivery or refresh is active. Review the schedule again after it finishes.")
		case !impact.ProposedNextRunAt.Equal(api.NextManagedPostgresDailyBackup(now, minute)):
			return staleBackupSchedulePlan()
		}
		if err := checkReviewedBackupImpact(ctx, tx, impact, request.MinimumHeadroomSeconds); err != nil {
			return err
		}
		fingerprint, err = backupScheduleChangeFingerprint(row, evidence, impact)
		if err != nil {
			return err
		}
		currentDailyAtUTC := time.Time{}.Add(time.Duration(row.UtcMinute) * time.Minute).Format("15:04")
		plan = api.ProjectBackupScheduleChangePlan{
			ID: uuid.NewString(), ExpiresAt: now.Add(projectBackupSchedulePlanTTL).Truncate(time.Microsecond),
			CurrentDailyAtUTC: currentDailyAtUTC, BucketAppID: row.BucketAppID.String(), BucketID: row.BucketID.String(),
			MinimumHeadroomSeconds: request.MinimumHeadroomSeconds, Impact: impact,
		}
		if plan.ExpiresAt.After(impact.ProposedNextRunAt) {
			plan.ExpiresAt = impact.ProposedNextRunAt
		}
		return nil
	})
	if err != nil {
		writeBackupScheduleChangeError(w, err)
		return
	}
	if !s.authorizeScheduleChangeDestination(w, r.WithContext(ctx), acct, target.OrganizationID, plan) {
		return
	}
	if err := store.CreateProjectBackupScheduleChange(ctx, acct.ID, target.OrganizationID, fingerprint, request.EnvironmentIDs, plan); err != nil {
		writeBackupScheduleChangeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *server) applyProjectBackupScheduleChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	planID := r.PathValue("plan_id")
	var request api.ApplyProjectBackupScheduleChangeRequest
	if err := decodeJSONSized(r, &request, 1024); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid backup schedule apply request"))
		return
	}
	if !isBackupScheduleDatabaseID(planID) || !isBackupScheduleDatabaseID(request.Database) && !api.ValidManagedPostgresDatabaseName(request.Database) {
		api.WriteProblem(w, api.ErrValidation("a database name or UUID and a reviewed plan UUID are required"))
		return
	}
	for _, ref := range []**api.BackupScheduleFirstRunWebhookRef{&request.FirstRunWebhook, &request.FirstRunOverdueWebhook} {
		if *ref == nil {
			continue
		}
		destination, err := (*ref).Canonical()
		if err != nil {
			api.WriteProblem(w, api.AsProblem(err))
			return
		}
		*ref = &destination
	}
	store, target, project, ctx, ok := s.backupScheduleChangeContext(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	preview, err := store.ProjectBackupScheduleChange(ctx, acct.ID, target.OrganizationID, project.ID, planID)
	if err != nil {
		writeBackupScheduleChangeError(w, err)
		return
	}
	ref := api.ProjectEnvironmentBackupSchedulePreview{DatabaseID: preview.Plan.Impact.DatabaseID, DatabaseName: preview.Plan.Impact.DatabaseName}
	if !ref.MatchesDatabase(request.Database) {
		writeBackupScheduleChangeError(w, state.ErrNotFound)
		return
	}
	if preview.Receipt != nil {
		if err := checkBackupScheduleNotificationReplay(*preview.Receipt, request); err != nil {
			writeBackupScheduleChangeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, preview.Receipt)
		return
	}
	if request.NotifyFirstRun && !s.backupScheduleFirstRunEmailAvailable() {
		api.WriteProblem(w, api.ErrCapacity("First-run backup email delivery is unavailable."))
		return
	}
	if !preview.Plan.ExpiresAt.After(time.Now()) {
		api.WriteProblem(w, staleBackupSchedulePlan())
		return
	}
	if !s.authorizeScheduleChangeDestination(w, r.WithContext(ctx), acct, target.OrganizationID, preview.Plan) {
		return
	}
	var webhook, overdueWebhook state.ProjectBackupScheduleFirstRunWebhookTarget
	if request.FirstRunWebhook != nil {
		var problem *api.Problem
		webhook, problem = s.resolveProjectWebhook(r.WithContext(ctx), acct, target, *request.FirstRunWebhook, api.PostgresBackupFirstRunWebhookEvent)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}

	if request.FirstRunOverdueWebhook != nil {
		var problem *api.Problem
		overdueWebhook, problem = s.resolveProjectWebhook(r.WithContext(ctx), acct, target,
			*request.FirstRunOverdueWebhook, api.PostgresBackupFirstRunOverdueWebhookEvent)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}

	var receipt api.ProjectBackupScheduleChangeReceipt
	var applied bool
	err = store.WithProjectBackupScheduleChangeTx(ctx, func(tx pgx.Tx) error {
		applied = false
		change, err := state.LockProjectBackupScheduleChange(ctx, tx, acct.ID, target.OrganizationID, project.ID, planID)
		if err != nil {
			return err
		}
		if change.Receipt != nil {
			receipt = *change.Receipt
			return checkBackupScheduleNotificationReplay(receipt, request)
		}
		receipt, err = s.applyReviewedBackupScheduleChange(ctx, tx, target, project.Slug, change, request.NotifyFirstRun)
		if err != nil {
			return err
		}
		if request.FirstRunWebhook != nil {
			if err := state.QueueProjectBackupScheduleFirstRunWebhook(ctx, tx, target.OrganizationID, receipt, webhook); errors.Is(err, state.ErrNotFound) {
				return projectWebhookUnavailable(api.PostgresBackupFirstRunWebhookEvent)
			} else if err != nil {
				return err
			}
			receipt.FirstRunWebhook = request.FirstRunWebhook
		}
		if request.FirstRunOverdueWebhook != nil {
			err := state.QueueProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, target.OrganizationID, receipt, change.Plan, overdueWebhook)
			if errors.Is(err, state.ErrNotFound) {
				return projectWebhookUnavailable(api.PostgresBackupFirstRunOverdueWebhookEvent)
			}
			if err != nil {
				return err
			}
			receipt.FirstRunOverdueWebhook = request.FirstRunOverdueWebhook
		}
		if err := state.WriteProjectBackupScheduleChangeReceipt(ctx, tx, receipt); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		writeBackupScheduleChangeError(w, err)
		return
	}
	if applied {
		s.audit.Emit(ctx, "managed_postgres.backup_schedule.review_applied", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
			"plan_id": planID, "project_id": project.ID, "database_id": receipt.DatabaseID,
			"daily_at_utc": receipt.DailyAtUTC, "next_run_at": receipt.NextRunAt,
			"notify_first_run": receipt.NotifyFirstRun,
		}))
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *server) applyReviewedBackupScheduleChange(ctx context.Context, tx pgx.Tx, target promotion.PostgresRecoveryTarget, projectSlug string,
	change state.StoredProjectBackupScheduleChange, notifyFirstRun bool) (api.ProjectBackupScheduleChangeReceipt, error) {
	var receipt api.ProjectBackupScheduleChangeReceipt
	plan := change.Plan
	row, err := state.ReadProjectBackupScheduleChangeSchedule(ctx, tx, plan.Impact.DatabaseID, target.OrganizationID, true)
	if errors.Is(err, state.ErrNotFound) {
		return receipt, staleBackupSchedulePlan()
	}
	if err != nil {
		return receipt, err
	}
	now, err := state.ProjectBackupScheduleChangeTime(ctx, tx)
	if err != nil {
		return receipt, err
	}
	minute, err := api.ParseManagedPostgresBackupDailyTime(plan.Impact.DailyAtUTC)
	if err != nil || !plan.ExpiresAt.After(now) || !plan.Impact.ProposedNextRunAt.Equal(api.NextManagedPostgresDailyBackup(now, minute)) {
		return receipt, staleBackupSchedulePlan()
	}
	if row.RunID.Valid || row.RefreshRun || row.LeaseUntil.Valid && row.LeaseUntil.Time.After(now) {
		return receipt, backupScheduleChangeProblem("schedule_busy", "A backup delivery or refresh is active. Review the schedule again after it finishes.")
	}
	evidence, err := s.loadScheduleChangeEvidence(ctx, tx, target, projectSlug, plan.Impact.DatabaseID, change.EnvironmentIDs)
	if err != nil {
		problem := api.AsProblem(err)
		if problem != nil && (problem.Status == http.StatusNotFound || problem.Status == http.StatusConflict) {
			return receipt, staleBackupSchedulePlan()
		}
		return receipt, err
	}
	impact := evidence.impactAt(minute)
	if err := checkReviewedBackupImpact(ctx, tx, impact, plan.MinimumHeadroomSeconds); err != nil {
		if problem := api.AsProblem(err); problem != nil && problem.Code == "schedule_headroom_insufficient" {
			return receipt, staleBackupSchedulePlan()
		}
		return receipt, err
	}
	fingerprint, err := backupScheduleChangeFingerprint(row, evidence, impact)
	if err != nil {
		return receipt, err
	}
	if !impact.ProposedNextRunAt.Equal(plan.Impact.ProposedNextRunAt) || fingerprint != change.Fingerprint {
		return receipt, staleBackupSchedulePlan()
	}
	if err := state.LockReviewedBackupDestination(ctx, tx, row); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return receipt, staleBackupSchedulePlan()
		}
		return receipt, err
	}
	appliedAt, revision, err := state.ApplyReviewedBackupScheduleTime(ctx, tx, row, minute, plan.Impact.ProposedNextRunAt, plan.ExpiresAt)
	if errors.Is(err, state.ErrNotFound) {
		return receipt, staleBackupSchedulePlan()
	}
	if err != nil {
		return receipt, err
	}
	receipt = api.ProjectBackupScheduleChangeReceipt{
		PlanID: plan.ID, ProjectID: impact.ProjectID, DatabaseID: impact.DatabaseID, Database: impact.DatabaseName,
		Status: "applied", AppliedAt: appliedAt, DailyAtUTC: impact.DailyAtUTC, NextRunAt: impact.ProposedNextRunAt,
		NotifyFirstRun: notifyFirstRun,
	}
	if err := state.StartProjectBackupScheduleFirstRunTracking(ctx, tx, receipt, revision); err != nil {
		return receipt, err
	}
	return receipt, nil
}

func checkBackupScheduleNotificationReplay(receipt api.ProjectBackupScheduleChangeReceipt, request api.ApplyProjectBackupScheduleChangeRequest) error {
	if request.NotifyFirstRun && !receipt.NotifyFirstRun {
		return backupScheduleChangeProblem("schedule_notification_not_requested", "This plan was already applied. Request first-run email when applying a new reviewed change.")
	}
	if request.FirstRunWebhook != nil && (receipt.FirstRunWebhook == nil || *receipt.FirstRunWebhook != *request.FirstRunWebhook) {
		return backupScheduleChangeProblem("schedule_webhook_changed", "This plan was already applied with a different webhook choice. Apply a new reviewed change to select a receiver.")
	}
	if request.FirstRunOverdueWebhook != nil && (receipt.FirstRunOverdueWebhook == nil || *receipt.FirstRunOverdueWebhook != *request.FirstRunOverdueWebhook) {
		return backupScheduleChangeProblem("schedule_overdue_webhook_changed", "This plan was already applied with a different overdue webhook choice. Apply a new reviewed change to select a receiver.")
	}
	return nil
}

func (s *server) backupScheduleChangeContext(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ProjectBackupScheduleChangeStore, promotion.PostgresRecoveryTarget, state.Project, context.Context, bool) {
	var target promotion.PostgresRecoveryTarget
	var project state.Project
	if !s.canPlanEnvironmentBackupRefresh(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Backup schedule management required",
			"Review or apply a schedule change with PostgreSQL management and storage write access."))
		return nil, target, project, nil, false
	}
	store, ok := s.store.(state.ProjectBackupScheduleChangeStore)
	if !ok || s.managedPostgres == nil {
		api.WriteProblem(w, api.ErrCapacity("The reviewed backup schedule catalog is unavailable."))
		return nil, target, project, nil, false
	}
	project, ok = s.loadProject(w, r, acct)
	if !ok {
		return nil, target, project, nil, false
	}
	ctx, err := postgresaccess.PersonalContext(r.Context(), s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("The project PostgreSQL ownership could not be established."))
		return nil, target, project, nil, false
	}
	return store, projectBackupScheduleTarget(ctx, acct.ID, project.ID), project, ctx, true
}

func (s *server) authorizeScheduleChangeDestination(w http.ResponseWriter, r *http.Request, acct state.Account, org string, plan api.ProjectBackupScheduleChangePlan) bool {
	app, err := s.store.AppByID(r.Context(), plan.BucketAppID)
	if err != nil {
		object.BucketProblem(w, err)
		return false
	}
	dest := postgresexport.BackupDestination{OrgID: org, BucketAppID: app.ID, BucketAccountID: app.AccountID, BucketID: plan.BucketID}
	if _, shared := projectaccess.From(r.Context()); shared {
		if !s.authorizeScopedPostgresBackupDestination(w, r, acct, app, dest) {
			return false
		}
	} else if !s.authorizePostgresBackupDestination(w, r, acct, app, dest) {
		return false
	}
	if err := (postgresBackupBuckets{s}).CheckBackupDestination(r.Context(), dest); err != nil {
		object.BucketProblem(w, err)
		return false
	}
	return true
}

func (s *server) loadScheduleChangeEvidence(ctx context.Context, tx pgx.Tx, target promotion.PostgresRecoveryTarget, projectSlug, database string, environmentIDs []string) (projectBackupScheduleEvidence, error) {
	if len(environmentIDs) == 0 {
		environmentIDs = nil
	}
	evidence := projectBackupScheduleEvidence{base: api.ProjectBackupScheduleImpact{
		Project: projectSlug, ProjectID: target.ProjectID, Scope: api.BackupScheduleImpactProjectScope, ForecastBasis: api.BackupForecastCurrentScheduleHistory,
	}}
	if len(environmentIDs) > 0 {
		evidence.base.Scope = api.BackupScheduleImpactSelectedScope
	}
	snapshots, complete, err := state.ReadProjectBackupScheduleSnapshots(ctx, tx, target.AccountID, target.ProjectID, environmentIDs)
	if err != nil {
		return evidence, err
	}
	evidence.base.CoverageComplete = complete
	err = s.loadProjectBackupScheduleEvidence(ctx, tx, target, snapshots, database, &evidence)
	return evidence, err
}

func checkReviewedBackupImpact(ctx context.Context, tx pgx.Tx, impact api.ProjectBackupScheduleImpact, minimumHeadroom int64) error {
	if !impact.CoverageComplete {
		return backupScheduleChangeProblem("scope_incomplete", "The protected environment inventory is incomplete. Review the full affected scope.")
	}
	ids := make([]string, 0, len(impact.Environments))
	for _, env := range impact.Environments {
		ids = append(ids, env.EnvironmentID)
	}
	outside, err := state.HasUnreviewedProtectedBackupConsumers(ctx, tx, impact.DatabaseID, ids)
	if err != nil {
		return err
	}
	if outside {
		return backupScheduleChangeProblem("scope_incomplete", "The database has protected consumers outside the reviewed scope. A wider review is required.")
	}
	if impact.ScheduleCandidate(minimumHeadroom).Status != "fits" {
		return backupScheduleChangeProblem("schedule_headroom_insufficient", "The proposed start lacks sufficient projected completion headroom or backup evidence.")
	}
	return nil
}

func backupScheduleChangeFingerprint(row sqlc.NativePostgresBackupSchedule, evidence projectBackupScheduleEvidence, impact api.ProjectBackupScheduleImpact) (string, error) {
	type environmentEvidence struct {
		Bindings          []api.ProjectPromotionRecoveryBinding
		VerificationRunID string
	}
	var scope []environmentEvidence
	for _, observation := range evidence.observations {
		item := environmentEvidence{Bindings: observation.bindings}
		if check := observation.check.LastPassed; check != nil {
			item.VerificationRunID = check.RunID
		}
		scope = append(scope, item)
	}
	impact.EvaluatedAt = time.Time{}
	impact.EvaluatedEnvironmentCount = 0
	body, err := json.Marshal(struct {
		ScheduleConfiguration string
		CurrentMinute         int16
		BucketAccountID       string
		BucketAppID           string
		BucketID              string
		VerificationSubject   string
		Impact                api.ProjectBackupScheduleImpact
		Scope                 []environmentEvidence
		Samples               []float64
	}{
		ScheduleConfiguration: row.ConfigurationID.String(), CurrentMinute: row.UtcMinute,
		BucketAccountID: row.BucketAccountID.String(), BucketAppID: row.BucketAppID.String(), BucketID: row.BucketID.String(),
		VerificationSubject: row.VerificationPolicySubject, Impact: impact, Scope: scope, Samples: evidence.projection.seconds,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:]), nil
}

func backupScheduleChangeProblem(code, detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, code, "Backup schedule review required", detail)
}

func staleBackupSchedulePlan() *api.Problem {
	return backupScheduleChangeProblem("plan_stale", "The reviewed schedule, timing or backup evidence changed. Generate a fresh plan.")
}

func writeBackupScheduleChangeError(w http.ResponseWriter, err error) {
	var problem *api.Problem
	switch {
	case errors.As(err, &problem):
	case errors.Is(err, state.ErrNotFound):
		problem = api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Backup schedule plan not found", "Review the database schedule in this project before applying.")
	default:
		problem = api.ErrCapacity("The reviewed backup schedule operation could not be completed.")
	}
	api.WriteProblem(w, problem)
}
