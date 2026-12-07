package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) previewProjectBackupScheduleRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRecoveryManagement(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r, status, ok := s.readProjectBackupScheduleRecovery(w, r.WithContext(ctx), acct)
	if !ok {
		return
	}
	grant, _ := projectaccess.From(r.Context())
	preview := api.ProjectBackupScheduleRecoveryPreview{
		ProjectBackupScheduleRecoveryScope: status.ProjectBackupScheduleRecoveryScope,
		Status:                             api.BackupScheduleRecoveryBlocked, ReasonCode: api.BackupScheduleRecoveryFirstRunNotRetryable,
		ObservedAt: time.Now().UTC(),
	}
	run := api.ProjectBackupScheduleFirstRun{Status: status.FirstRunStatus, ErrorCode: status.FirstRunErrorCode}
	switch {
	case status.Recovery.Status != api.BackupScheduleRecoveryNotStarted:
		preview.ReasonCode = api.BackupScheduleRecoveryAlreadyStarted
	case run.Status == "superseded":
		preview.Status, preview.ReasonCode = api.BackupScheduleRecoverySuperseded, api.BackupScheduleRecoveryRevisionChanged
	case run.RetryableDeliveryFailure() && isBackupScheduleDatabaseID(status.ScheduleRevision):
		if _, ok := s.reviewProjectBackupScheduleRecovery(w, r, acct, &preview); !ok {
			return
		}
		if preview.RefreshPlan != nil {
			approval := preview.LinkedApproval(grant.Org.Slug, uuid.NewString(), preview.RefreshPlan.PlanDigest)
			preview.Approval = &approval
		}
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) requireProjectBackupScheduleRecoveryManagement(w http.ResponseWriter, r *http.Request) bool {
	if s.managedPostgres == nil || s.postgresBackupSchedules == nil || s.postgresBackupVerifications == nil {
		managedPostgresNotConfiguredProblem(w)
		return false
	}
	if !s.canPlanEnvironmentBackupRefresh(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL backup management access required",
			"Manage schedule recovery with PostgreSQL management and storage write access."))
		return false
	}
	return true
}

func (s *server) reviewProjectBackupScheduleRecovery(w http.ResponseWriter, r *http.Request, acct state.Account, preview *api.ProjectBackupScheduleRecoveryPreview) (owner string, ok bool) {
	ctx := r.Context()
	root, err := s.managedPostgres.DatabaseOwnership(ctx, preview.DatabaseID)
	switch {
	case errors.Is(err, managedpostgres.ErrNotFound):
		preview.ReasonCode = api.BackupScheduleRecoverySourceUnavailable
		return "", true
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("The database ownership could not be read."))
		return "", false
	case root.OrgID != managedpostgres.Organization(ctx):
		managedPostgresProblem(w, managedpostgres.ErrNotFound)
		return "", false
	}
	plan, dest, err := s.postgresBackupSchedules.PlanReviewedRefresh(ctx, root.AccountID, root.OrgID, preview.DatabaseID, preview.ScheduleRevision)
	switch {
	case errors.Is(err, managedpostgres.ErrNotFound):
		preview.ReasonCode = api.BackupScheduleRecoveryScheduleUnavailable
	case errors.Is(err, postgresexport.ErrBackupRefreshPlanChanged):
		preview.Status, preview.ReasonCode = api.BackupScheduleRecoverySuperseded, api.BackupScheduleRecoveryRevisionChanged
	case errors.Is(err, postgresexport.ErrBackupRefreshBusy):
		preview.ReasonCode = api.BackupScheduleRecoveryScheduleBusy
	case errors.Is(err, managedpostgres.ErrUnavailable):
		preview.ReasonCode = api.BackupScheduleRecoverySourceUnavailable
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("The current backup schedule could not be read."))
		return "", false
	default:
		ready, answered := s.checkRecoveryBackupDestination(w, r, acct, dest)
		if !answered {
			return "", false
		}
		if !ready {
			preview.ReasonCode = api.BackupScheduleRecoveryDestinationUnavailable
			return "", true
		}
		preview.Status, preview.ReasonCode = api.BackupScheduleRecoveryReady, api.BackupScheduleRecoveryRefreshReady
		preview.RefreshPlan = &plan
		return root.AccountID, true
	}
	return "", true
}

// checkRecoveryBackupDestination distinguishes a blocked destination from authorization errors.
func (s *server) checkRecoveryBackupDestination(w http.ResponseWriter, r *http.Request, acct state.Account, dest postgresexport.BackupDestination) (ready, answered bool) {
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, dest.BucketAppID)
	if errors.Is(err, state.ErrNotFound) {
		return false, true
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The backup destination app could not be read."))
		return false, false
	}
	if _, shared := projectaccess.From(ctx); !shared && !postgresaccess.CanBind(ctx, app, acct) {
		managedPostgresProblem(w, managedpostgres.ErrNotFound)
		return false, false
	}
	if !s.authorizeScopedPostgresBackupApp(w, r, acct, app, dest.OrgID) {
		return false, false
	}
	bucket, err := (postgresBackupBuckets{s}).load(ctx, dest)
	if errors.Is(err, state.ErrNotFound) {
		return false, true
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The backup bucket could not be read."))
		return false, false
	}
	if !s.object.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionWrite) {
		return false, false
	}
	return s.object.CheckPrivateBackupBucket(bucket) == nil, true
}
