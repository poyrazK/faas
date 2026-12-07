package apidserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) planManagedPostgresBackupRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	plan, ok := s.reviewPostgresBackupRefresh(w, r, acct, db)
	if ok {
		writeJSON(w, http.StatusOK, plan)
	}
}

func (s *server) reviewPostgresBackupRefresh(w http.ResponseWriter, r *http.Request, acct state.Account, db managedpostgres.Database) (api.ManagedPostgresBackupRefreshPlan, bool) {
	plan, dest, err := s.postgresBackupSchedules.PlanRefresh(r.Context(), acct.ID, db.OrgID, db.ID)
	if err != nil {
		managedPostgresProblem(w, err)
		return plan, false
	}
	app, err := s.store.AppByID(r.Context(), dest.BucketAppID)
	if err != nil {
		object.BucketProblem(w, err)
		return plan, false
	}
	if !s.authorizePostgresBackupDestination(w, r, acct, app, dest) {
		return plan, false
	}
	if err := (postgresBackupBuckets{s}).CheckBackupDestination(r.Context(), dest); err != nil {
		object.BucketProblem(w, err)
		return plan, false
	}
	return plan, true
}

func (s *server) startManagedPostgresBackupRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	var request api.StartManagedPostgresBackupRefreshRequest
	id := r.PathValue("operation_id")
	operation, err := uuid.Parse(id)
	if err != nil || operation == uuid.Nil || operation.String() != id ||
		decodeJSONSized(r, &request, 1<<10) != nil || !postgresexport.ValidBackupRefreshDigest(request.PlanDigest) {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	ctx := r.Context()
	run, err := s.postgresBackupSchedules.GetRefresh(ctx, acct.ID, db.OrgID, db.ID, id, request.PlanDigest)
	if err == nil {
		writeJSON(w, http.StatusAccepted, run)
		return
	}
	if !errors.Is(err, managedpostgres.ErrNotFound) {
		postgresBackupRefreshProblem(w, err)
		return
	}

	plan, ok := s.reviewPostgresBackupRefresh(w, r, acct, db)
	if !ok {
		return
	}
	if plan.PlanDigest != request.PlanDigest {
		postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
		return
	}
	if s.requirePostgresBackupRefreshApproval(w, r, request, plan, nil) {
		return
	}
	ctx = r.Context()
	run, err = s.postgresBackupSchedules.StartRefresh(ctx, acct.ID, db.OrgID, db.ID, id, request.PlanDigest)
	if err != nil {
		postgresBackupRefreshProblem(w, err)
		return
	}
	s.audit.Emit(ctx, "managed_postgres.backup_refresh.requested", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
		"database_id": db.ID, "operation_id": id, "bucket_id": plan.BucketID,
	}))
	writeJSON(w, http.StatusAccepted, run)
}

// requirePostgresBackupRefreshApproval binds approval to the operation URL and reviewed digest.
func (s *server) requirePostgresBackupRefreshApproval(w http.ResponseWriter, r *http.Request, request any, plan api.ManagedPostgresBackupRefreshPlan, webhook *api.BackupScheduleFirstRunWebhookRef) bool {
	actor, key, _, ok := authmw.PrincipalFrom(r)
	if !ok || key == nil || !authmw.ProjectLimitable(*key) {
		return false
	}
	body, err := json.Marshal(request)
	if err != nil {
		managedPostgresProblem(w, err)
		return true
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
	reason := fmt.Sprintf("Deliver and verify a fresh PostgreSQL backup for database %s in private bucket %s (app %s). Daily schedule %s UTC. Verification restores a temporary database.", plan.DatabaseID, plan.BucketID, plan.BucketAppID, plan.DailyAtUTC)
	if webhook != nil {
		reason += fmt.Sprintf(" Send the recovery outcome to app webhook %s/%s.", webhook.App, webhook.WebhookID)
	}
	r.Header.Set(api.AgentReasonHeader, reason)
	return s.authMw.RequireAgentApprovalForPostgresBackupRefresh(w, r, actor, key)
}

func (s *server) getManagedPostgresBackupRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	run, err := s.postgresBackupSchedules.GetRefresh(r.Context(), acct.ID, db.OrgID, db.ID, r.PathValue("operation_id"), "")
	if err != nil {
		postgresBackupRefreshProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func postgresBackupRefreshProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, postgresexport.ErrBackupRefreshPlanChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodePostgresBackupRefreshPlanChanged,
			"Backup refresh plan changed", "Read the current schedule and review a new plan before starting another refresh. Keep the original plan digest when replaying an admitted operation."))
	case errors.Is(err, postgresexport.ErrBackupRefreshBusy):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodePostgresBackupRefreshBusy,
			"Backup refresh busy", "A scheduled delivery or another refresh is active for this database. Retry the same operation when it finishes."))
	default:
		managedPostgresProblem(w, err)
	}
}
