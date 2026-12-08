package apidserver

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getProjectBackupScheduleRecoveryStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid backup schedule recovery status query"))
		return
	}
	var checkPromotion bool
	if values, present := query["check_promotion"]; present {
		if len(values) != 1 || values[0] != "true" && values[0] != "false" {
			api.WriteProblem(w, api.ErrValidation("check_promotion must be true or false"))
			return
		}
		checkPromotion = values[0] == "true"
		query.Del("check_promotion")
		r = r.Clone(ctx)
		r.URL.RawQuery = query.Encode()
	}
	r, status, ok := s.readProjectBackupScheduleRecovery(ctx, w, r, acct)
	if !ok {
		return
	}
	if checkPromotion {
		recheck := s.recheckBackupSchedulePromotion(r.Context(), acct, status.ProjectBackupScheduleRecoveryScope)
		status.PromotionRecheck = &recheck
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *server) recheckBackupSchedulePromotion(ctx context.Context, acct state.Account, scope api.ProjectBackupScheduleRecoveryScope) api.BackupSchedulePromotionRecheck {
	recheck := api.BackupSchedulePromotionRecheck{
		Environments: make([]api.BackupSchedulePromotionEnvironmentCheck, 0, len(scope.Environments)),
	}
	project := state.Project{ID: scope.ProjectID, Slug: scope.Project}
	for _, environment := range scope.Environments {
		row := api.BackupSchedulePromotionEnvironmentCheck{
			Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
			Status: api.BackupSchedulePromotionIncomplete, ReasonCode: api.BackupSchedulePromotionCheckUnavailable,
		}
		if ctx.Err() == nil {
			check, problem := s.readProjectEnvironmentBackupCheck(ctx, acct, project, row.Environment, 0, nil,
				environmentBackupReadOptions{reviewedEnvironmentID: row.EnvironmentID})
			switch {
			case problem == nil:
				row.Status, row.ReasonCode, row.BackupCheck = check.Status, check.Code, &check
				if check.InventoryComplete {
					bound := check.ReviewedDatabaseBound(scope.DatabaseID)
					row.ReviewedDatabaseBound = &bound
				}
			case problem.Status == http.StatusNotFound || problem.Code == api.BackupSchedulePromotionEnvironmentChanged:
				row.ReasonCode = api.BackupSchedulePromotionEnvironmentChanged
			case problem.Code == api.BackupSchedulePromotionPolicyDisabled:
				row.ReasonCode = api.BackupSchedulePromotionPolicyDisabled
			}
		}
		recheck.Environments = append(recheck.Environments, row)
	}
	recheck.Status = recheck.Verdict()
	return recheck
}

func (s *server) readProjectBackupScheduleRecovery(ctx context.Context, w http.ResponseWriter, r *http.Request, acct state.Account) (*http.Request, api.ProjectBackupScheduleRecoveryStatus, bool) {
	ctx, run, ok := s.readScopedProjectBackupScheduleFirstRun(ctx, w, r, acct)
	if !ok {
		return r, api.ProjectBackupScheduleRecoveryStatus{}, false
	}
	grant, _ := projectaccess.From(ctx)
	status := api.ProjectBackupScheduleRecoveryStatus{ProjectBackupScheduleRecoveryScope: run.RecoveryScope(grant.Org.Slug)}
	status.PromotionChecks = status.RecoveryPromotionChecks(grant.Org.Slug)
	r = r.WithContext(ctx)
	status.Recovery, ok = s.readBackupScheduleRecoveryReceipt(ctx, w, acct, status.ProjectBackupScheduleRecoveryScope)
	return r, status, ok
}

func (s *server) readBackupScheduleRecoveryReceipt(ctx context.Context, w http.ResponseWriter, acct state.Account, scope api.ProjectBackupScheduleRecoveryScope) (api.BackupScheduleRecoveryReceipt, bool) {
	receipt, problem := s.lookupBackupScheduleRecoveryReceipt(ctx, acct.ID, scope.ProjectID, scope.PlanID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return receipt, false
	}
	return receipt, true
}

func (s *server) lookupBackupScheduleRecoveryReceipt(ctx context.Context, ownerID, projectID, planID string) (api.BackupScheduleRecoveryReceipt, *api.Problem) {
	reader, ok := s.store.(state.ProjectBackupScheduleRecoveryReader)
	if !ok {
		return api.BackupScheduleRecoveryReceipt{}, api.ErrCapacity("The backup schedule recovery catalog is unavailable.")
	}
	receipt, err := reader.ProjectBackupScheduleRecovery(ctx, ownerID, managedpostgres.Organization(ctx), projectID, planID)
	if err != nil {
		return api.BackupScheduleRecoveryReceipt{}, api.ErrCapacity("The backup schedule recovery receipt could not be read.")
	}
	return receipt, nil
}

func (s *server) startProjectBackupScheduleRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRecoveryManagement(w, r) {
		return
	}
	var request api.StartProjectBackupScheduleRecoveryRequest
	operation := r.PathValue("operation_id")
	if !isBackupScheduleDatabaseID(operation) || decodeJSONSized(r, &request, 1<<10) != nil ||
		!api.ValidBackupRefreshDigest(request.PlanDigest) {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	if request.RecoveryWebhook != nil {
		ref, err := request.RecoveryWebhook.Canonical()
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("recovery webhook must be APP/WEBHOOK_ID with an app slug and webhook UUID"))
			return
		}
		request.RecoveryWebhook = &ref
	}
	r, status, ok := s.readProjectBackupScheduleRecovery(r.Context(), w, r, acct)
	if !ok {
		return
	}
	target := postgresexport.BackupScheduleRecoveryTarget{
		ProjectOwner: acct.ID, Organization: managedpostgres.Organization(r.Context()),
		ProjectID: status.ProjectID, PlanID: status.PlanID, DatabaseID: status.DatabaseID, Webhook: request.RecoveryWebhook,
	}
	if status.Recovery.Status == api.BackupScheduleRecoveryNotStarted {
		run := api.ProjectBackupScheduleFirstRun{Status: status.FirstRunStatus, ErrorCode: status.FirstRunErrorCode}
		if !run.RetryableDeliveryFailure() || !isBackupScheduleDatabaseID(status.ScheduleRevision) {
			postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
			return
		}
		preview := api.ProjectBackupScheduleRecoveryPreview{ProjectBackupScheduleRecoveryScope: status.ProjectBackupScheduleRecoveryScope}
		target.DatabaseOwner, ok = s.reviewProjectBackupScheduleRecovery(w, r, acct, &preview)
		if !ok {
			return
		}
		if preview.RefreshPlan == nil {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, preview.ReasonCode, "Backup schedule recovery blocked",
				"Read the recovery status or preview before approving the refresh."))
			return
		}
		if request.PlanDigest != preview.RefreshPlan.PlanDigest {
			postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
			return
		}
		var approvalRequest any = request
		if ref := request.RecoveryWebhook; ref != nil {
			webhook, problem := s.resolveProjectWebhook(r, acct, promotion.PostgresRecoveryTarget{
				ProjectID: target.ProjectID, OrganizationID: target.Organization,
			}, *ref, api.PostgresBackupScheduleRecoveryWebhookEvent)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			target.Receiver = webhook
			// The human's approval binds the selected receiver URL as well as
			// the operation, digest, and webhook ID.
			approvalRequest = struct {
				api.StartProjectBackupScheduleRecoveryRequest
				ReceiverSHA256 string `json:"receiver_sha256"`
			}{request, hex.EncodeToString(webhook.ReceiverSHA256[:])}
		}
		if s.requirePostgresBackupRefreshApproval(w, r, approvalRequest, *preview.RefreshPlan, request.RecoveryWebhook) {
			return
		}
	}
	if err := s.postgresBackupSchedules.StartScheduleRecovery(r.Context(), target, operation, request.PlanDigest); err != nil {
		switch {
		case errors.Is(err, postgresexport.ErrBackupScheduleRecoveryAlreadyStarted):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.BackupScheduleRecoveryAlreadyStarted,
				"Backup schedule recovery already started", "Read recovery status for the existing operation."))
		case errors.Is(err, postgresexport.ErrBackupScheduleRecoveryWebhookChanged):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "recovery_webhook_changed",
				"Recovery webhook changed", "Replay using the original webhook or omit the webhook to read the existing receipt."))
		case errors.Is(err, postgresexport.ErrBackupScheduleRecoveryWebhookUnavailable):
			api.WriteProblem(w, projectWebhookUnavailable(api.PostgresBackupScheduleRecoveryWebhookEvent))
		default:
			postgresBackupRefreshProblem(w, err)
		}
		return
	}
	if status.Recovery, ok = s.readBackupScheduleRecoveryReceipt(r.Context(), w, acct, status.ProjectBackupScheduleRecoveryScope); ok {
		writeJSON(w, http.StatusAccepted, status)
	}
}
