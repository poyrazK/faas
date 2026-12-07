package apidserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type environmentBackupBatchTarget struct {
	project state.Project
	env     state.ProjectEnvironment
	scope   postgresexport.BackupBatchScope
}

func (s *server) backupBatchTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (environmentBackupBatchTarget, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if s.postgresBackupSchedules == nil || s.postgresBackupVerifications == nil || s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return environmentBackupBatchTarget{}, false
	}
	// The batch exposes the reviewed private destinations. Scope its receipt
	// to the same actor and require PostgreSQL management for every surface.
	if _, shared := projectaccess.From(r.Context()); shared {
		if problem := authz.AuthorizeOrgAction(r.Context(), authz.OrgActionManagePostgres, loadOrgAuditFrom(s.audit)); problem != nil {
			api.WriteProblem(w, problem)
			return environmentBackupBatchTarget{}, false
		}
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return environmentBackupBatchTarget{}, false
	}
	env, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, r.PathValue("environment")))
		return environmentBackupBatchTarget{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The destination environment could not be read."))
		return environmentBackupBatchTarget{}, false
	}
	ctx, err := postgresaccess.PersonalContext(r.Context(), s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("The destination PostgreSQL ownership could not be established."))
		return environmentBackupBatchTarget{}, false
	}
	id := r.PathValue("batch_id")
	if id == "" {
		id = uuid.NewString()
	} else if value, err := uuid.Parse(id); err != nil || value == uuid.Nil || value.String() != id {
		api.WriteProblem(w, api.ErrValidation("batch_id must be a canonical UUID"))
		return environmentBackupBatchTarget{}, false
	}
	return environmentBackupBatchTarget{project: project, env: env,
		scope: postgresexport.BackupBatchScope{ID: id, OwnerID: actorAccount(r, acct).ID, OrgID: managedpostgres.Organization(ctx), EnvironmentID: env.ID}}, true
}

func (s *server) planProjectEnvironmentBackupBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	target, ok := s.backupBatchTarget(w, r, acct)
	if !ok {
		return
	}
	var includeAtRisk bool
	switch mode := r.URL.Query()["include_at_risk"]; {
	case len(mode) == 0:
	case len(mode) == 1 && mode[0] == "true":
		includeAtRisk = true
	case len(mode) == 1 && mode[0] == "false":
	default:
		api.WriteProblem(w, api.ErrValidation("include_at_risk must be true or false"))
		return
	}
	plan, _, ok := s.reviewEnvironmentBackupBatch(w, r, acct, target, includeAtRisk)
	if ok {
		writeJSON(w, http.StatusOK, plan)
	}
}

func (s *server) reviewEnvironmentBackupBatch(w http.ResponseWriter, r *http.Request, acct state.Account, target environmentBackupBatchTarget, includeAtRisk bool) (api.ProjectEnvironmentBackupBatchPlan, string, bool) {
	report, problem := s.readProjectEnvironmentBackupCheck(r.Context(), acct, target.project, target.env.Slug, 0, nil, environmentBackupReadOptions{canPlanRefresh: includeAtRisk})
	if problem != nil {
		if problem.Status == http.StatusBadRequest {
			problem = api.ErrValidation("enable the destination's backup policy before planning a refresh batch")
		}
		api.WriteProblem(w, problem)
		return api.ProjectEnvironmentBackupBatchPlan{}, "", false
	}
	if !report.InventoryComplete || report.EnvironmentID != target.env.ID || report.Policy == nil {
		api.WriteProblem(w, api.ErrCapacity("The destination backup inventory is incomplete."))
		return api.ProjectEnvironmentBackupBatchPlan{}, "", false
	}
	plan := api.ProjectEnvironmentBackupBatchPlan{
		IncludeAtRisk: includeAtRisk, BatchID: target.scope.ID, ProjectSlug: report.ProjectSlug, ProjectID: report.ProjectID,
		Environment: report.Environment, EnvironmentID: report.EnvironmentID, Policy: *report.Policy,
		Workloads: report.Workloads, Databases: make([]api.ProjectEnvironmentBackupBatchDatabase, 0, len(report.Databases)),
	}
	followUps := make(map[string]*api.ProjectEnvironmentBackupFollowUp, len(report.NextSteps))
	for _, step := range report.NextSteps {
		followUps[step.DatabaseID] = step.FollowUp
	}
	scopeDigest := environmentBackupBatchScopeDigest(report)
	digests := []string{scopeDigest}
	if includeAtRisk {
		digests = append(digests, "include_at_risk")
	}
	for _, row := range report.Databases {
		item := api.ProjectEnvironmentBackupBatchDatabase{
			DatabaseID: row.BackupCheck.DatabaseID, Code: row.BackupCheck.Code, Bindings: row.Bindings,
			Refresh: row.Refresh, FollowUp: followUps[row.BackupCheck.DatabaseID],
		}
		timing := row.ScheduleTiming
		// Reuse the same eligibility and schedule snapshot as the individual preview.
		atRisk := includeAtRisk && row.CanPlanAtRiskRefresh()
		switch {
		case row.Refresh != nil && !row.Refresh.Done(), row.BackupCheck.Status == "pending", row.BackupCheck.Status == "cleanup_pending":
			item.Action = "in_progress"
		case row.HasDeletingBinding():
			item.Action, item.Code, item.FollowUp = "needs_attention", "postgres_backup_binding_deleting", nil
		case row.RefreshPlanAvailable || atRisk:
			review, _, ok := s.reviewEnvironmentBatchDatabase(w, r, acct, target, item.DatabaseID, "")
			if !ok {
				return api.ProjectEnvironmentBackupBatchPlan{}, "", false
			}
			item.Action = "refresh"
			item.Plan = &review
			digests = append(digests, item.DatabaseID, review.PlanDigest)
			if atRisk {
				if !review.NextRunAt.Equal(*timing.NextRunAt) {
					postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
					return api.ProjectEnvironmentBackupBatchPlan{}, "", false
				}
				item.Code, item.FreshUntil = timing.Code, timing.FreshUntil
				digests = append(digests, timing.Code, row.BackupCheck.LatestArchiveID,
					timing.FreshUntil.Format(time.RFC3339Nano), timing.NextRunAt.Format(time.RFC3339Nano))
			}
		case row.BackupCheck.Passed:
			item.Action = "ready"
		default:
			item.Action = "needs_attention"
		}
		plan.Databases = append(plan.Databases, item)
	}
	plan.PlanDigest = backupBatchDigest(digests)
	return plan, scopeDigest, true
}

func environmentBackupBatchScopeDigest(report api.ProjectEnvironmentBackupCheckResponse) string {
	identity := []string{report.ProjectID, report.EnvironmentID,
		fmt.Sprint(report.Policy.Revision), fmt.Sprint(report.Policy.MaxAgeSeconds)}
	workloads := make([]string, 0, len(report.Workloads))
	for _, app := range report.Workloads {
		workloads = append(workloads, app.AppID+"/"+app.WorkloadSlug)
	}
	slices.Sort(workloads)
	identity = append(identity, workloads...)
	bindings := make([]string, 0, len(report.Databases))
	for _, row := range report.Databases {
		for _, binding := range row.Bindings {
			// Removing a binding from the reviewed scope invalidates outstanding approvals.
			if binding.State == string(managedpostgres.BindingStateDeleting) {
				continue
			}
			bindings = append(bindings, row.BackupCheck.DatabaseID+"/"+binding.BindingID+"/"+binding.AppID+"/"+binding.EnvironmentKey)
		}
	}
	slices.Sort(bindings)
	return backupBatchDigest(append(append(identity, "bindings"), bindings...))
}

func backupBatchDigest(fields []string) string {
	data, _ := json.Marshal(fields)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *server) reviewEnvironmentBatchDatabase(w http.ResponseWriter, r *http.Request, acct state.Account, target environmentBackupBatchTarget, database, digest string) (api.ManagedPostgresBackupRefreshPlan, string, bool) {
	root, err := s.managedPostgres.DatabaseOwnership(r.Context(), database)
	if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("The database ownership could not be read."))
		return api.ManagedPostgresBackupRefreshPlan{}, "", false
	}
	if err != nil || root.OrgID != target.scope.OrgID {
		managedPostgresProblem(w, managedpostgres.ErrNotFound)
		return api.ManagedPostgresBackupRefreshPlan{}, "", false
	}
	plan, destination, err := s.postgresBackupSchedules.PlanRefresh(r.Context(), root.AccountID, root.OrgID, database)
	if err != nil {
		managedPostgresProblem(w, err)
		return plan, "", false
	}
	if digest != "" && plan.PlanDigest != digest {
		postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
		return plan, "", false
	}
	app, err := s.store.AppByID(r.Context(), destination.BucketAppID)
	if err != nil {
		object.BucketProblem(w, err)
		return plan, "", false
	}
	if !s.authorizeScopedPostgresBackupDestination(w, r, acct, app, destination) {
		return plan, "", false
	}
	if err := (postgresBackupBuckets{s}).CheckBackupDestination(r.Context(), destination); err != nil {
		object.BucketProblem(w, err)
		return plan, "", false
	}
	return plan, root.AccountID, true
}

func (s *server) advanceProjectEnvironmentBackupBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	target, ok := s.backupBatchTarget(w, r, acct)
	if !ok {
		return
	}
	var request api.StartProjectEnvironmentBackupBatchRequest
	if decodeJSONSized(r, &request, 1<<10) != nil || !postgresexport.ValidBackupRefreshDigest(request.PlanDigest) {
		api.WriteProblem(w, api.ErrValidation("plan_digest must be the reviewed backup batch digest"))
		return
	}
	batch, scopeDigest, err := s.postgresBackupSchedules.GetBackupBatch(r.Context(), target.scope)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		plan, reviewedScope, ok := s.reviewEnvironmentBackupBatch(w, r, acct, target, request.IncludeAtRisk)
		if !ok {
			return
		}
		if plan.PlanDigest != request.PlanDigest {
			postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
			return
		}
		if plan.RefreshCount() == 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_backup_batch_no_work", "No backup refresh is eligible", "Follow the existing work or resolve the reported backup blockers."))
			return
		}
		authority := environmentBackupBatchAuthority(r)
		if !authority.Valid() {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Persisted credential required",
				"Submit the backup batch with an account API key or a signed-in browser session."))
			return
		}
		if s.requireEnvironmentBackupBatchApproval(w, r, plan, request) {
			return
		}
		if err = s.postgresBackupSchedules.CreateBackupBatch(r.Context(), target.scope, plan, reviewedScope, &authority); err == nil {
			batch, scopeDigest, err = s.postgresBackupSchedules.GetBackupBatch(r.Context(), target.scope)
		}
	}
	if err != nil {
		postgresBackupRefreshProblem(w, err)
		return
	}
	if batch.Plan.PlanDigest != request.PlanDigest || request.IncludeAtRisk && !batch.Plan.IncludeAtRisk {
		postgresBackupRefreshProblem(w, postgresexport.ErrBackupRefreshPlanChanged)
		return
	}
	// Older receipts lack a stored credential and can still use an authenticated replay.
	if batch.State == "awaiting_resume" {
		code, started, ok := s.advanceEnvironmentBackupBatch(w, r, acct, target, batch, scopeDigest)
		if !ok {
			return
		}
		if code == "export_capacity_in_use" || code == "schedule_busy" {
			batch.State, batch.Code = "waiting", code
			s.writeEnvironmentBackupBatch(w, r.Context(), acct, target, http.StatusAccepted, batch)
			return
		}
		if !started {
			if err := s.postgresBackupSchedules.FinishBackupBatch(r.Context(), target.scope, code); err != nil {
				postgresBackupRefreshProblem(w, err)
				return
			}
		}
		batch, _, err = s.postgresBackupSchedules.GetBackupBatch(r.Context(), target.scope)
		if err != nil {
			postgresBackupRefreshProblem(w, err)
			return
		}
	}
	s.writeEnvironmentBackupBatch(w, r.Context(), acct, target, http.StatusAccepted, batch)
}

func (s *server) advanceEnvironmentBackupBatch(w http.ResponseWriter, r *http.Request, acct state.Account, target environmentBackupBatchTarget, batch api.ProjectEnvironmentBackupBatch, scopeDigest string) (code string, started, ok bool) {
	for _, item := range batch.Items {
		if item.SatisfiedByVerificationID != "" {
			continue
		}
		if item.Refresh != nil {
			if item.Refresh.State == "failed" {
				return "child_refresh_failed", false, true
			}
			continue
		}
		report, problem := s.readProjectEnvironmentBackupCheck(r.Context(), acct, target.project, target.env.Slug, 0, nil, environmentBackupReadOptions{})
		if problem != nil {
			if problem.Status == http.StatusBadRequest {
				return "destination_policy_changed", false, true
			}
			api.WriteProblem(w, problem)
			return "", false, false
		}
		if !report.InventoryComplete {
			api.WriteProblem(w, api.ErrCapacity("The destination backup inventory is incomplete."))
			return "", false, false
		}
		if environmentBackupBatchScopeDigest(report) != scopeDigest {
			return "destination_scope_changed", false, true
		}
		i := slices.IndexFunc(batch.Plan.Databases, func(row api.ProjectEnvironmentBackupBatchDatabase) bool {
			return row.DatabaseID == item.DatabaseID && row.Plan != nil
		})
		if i < 0 {
			api.WriteProblem(w, api.ErrCapacity("The backup refresh batch plan is unavailable."))
			return "", false, false
		}
		pinned := batch.Plan.Databases[i].Plan
		_, owner, ok := s.reviewEnvironmentBatchDatabase(w, r, acct, target, item.DatabaseID, pinned.PlanDigest)
		if !ok {
			return "", false, false
		}
		err := s.postgresBackupSchedules.StartBackupBatchItem(r.Context(), target.scope, owner, item.DatabaseID, item.OperationID, pinned.PlanDigest)
		switch {
		case errors.Is(err, postgresexport.ErrBackupBatchExportCapacity):
			return "export_capacity_in_use", false, true
		case errors.Is(err, postgresexport.ErrBackupRefreshBusy):
			return "schedule_busy", false, true
		case err != nil:
			postgresBackupRefreshProblem(w, err)
			return "", false, false
		}
		return "", true, true
	}
	return "", false, true
}

func (s *server) requireEnvironmentBackupBatchApproval(w http.ResponseWriter, r *http.Request, plan api.ProjectEnvironmentBackupBatchPlan, request api.StartProjectEnvironmentBackupBatchRequest) bool {
	actor, key, _, ok := authmw.PrincipalFrom(r)
	if !ok || key == nil || !authmw.ProjectLimitable(*key) {
		return false
	}
	body, _ := json.Marshal(request)
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(api.AgentReasonHeader, fmt.Sprintf("Deliver and verify fresh PostgreSQL backups for %d databases in project %s, environment %s. Reviewed plan %s. Each verification uses a temporary database.",
		plan.RefreshCount(), plan.ProjectSlug, plan.Environment, request.PlanDigest))
	return s.authMw.RequireAgentApprovalForPostgresBackupRefresh(w, r, actor, key)
}

func (s *server) getProjectEnvironmentBackupBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	target, ok := s.backupBatchTarget(w, r, acct)
	if !ok {
		return
	}
	batch, _, err := s.postgresBackupSchedules.GetBackupBatch(r.Context(), target.scope)
	if err != nil {
		postgresBackupRefreshProblem(w, err)
		return
	}
	s.writeEnvironmentBackupBatch(w, r.Context(), acct, target, http.StatusOK, batch)
}

func (s *server) writeEnvironmentBackupBatch(w http.ResponseWriter, ctx context.Context, acct state.Account, target environmentBackupBatchTarget, status int, batch api.ProjectEnvironmentBackupBatch) {
	progress := s.postgresBackupSchedules.DescribeBackupBatchProgress(ctx, target.scope, batch)
	batch.Progress = &progress
	if batch.Done() {
		report, problem := s.readProjectEnvironmentBackupCheck(ctx, acct, target.project, target.env.Slug, 0, nil, environmentBackupReadOptions{})
		if problem == nil && report.EnvironmentID == batch.Plan.EnvironmentID {
			batch.Check = &report
		}
	}
	writeJSON(w, status, batch)
}
