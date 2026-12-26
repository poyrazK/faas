package apidserver

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

var errRestoreDrillAdmissionAnswered = errors.New("restore drill admission response already written")

func restoreDrillWithinPlan(plan api.Plan, source managedpostgres.Database) bool {
	limits, ok := api.ManagedPostgresLimitsFor(plan)
	return ok && limits.DatabasesMax > 0 && managedPostgresSpecWithinPlan(limits, source.Spec)
}

func (s *server) startManagedPostgresRestoreDrill(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	var req api.StartManagedPostgresRestoreDrillRequest
	if err := decodeJSON(r, &req); err != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	var commitBudget func()
	run, created, err := s.managedPostgres.StartRestoreDrill(r.Context(), acct.ID, r.PathValue("id"), req, func(source managedpostgres.Database) error {
		if !restoreDrillWithinPlan(acct.Plan, source) {
			managedPostgresSpecDenied(w, acct.Plan, "the source database exceeds the current plan allowance", managedPostgresSpecFits(source.Spec))
			return errRestoreDrillAdmissionAnswered
		}
		commit, answered := s.chargeAgentBudget(w, r, acct.Plan, 0, postgresStanding(source.Spec))
		if answered {
			return errRestoreDrillAdmissionAnswered
		}
		commitBudget = commit
		return nil
	})
	if created && commitBudget != nil {
		commitBudget()
	}
	if errors.Is(err, errRestoreDrillAdmissionAnswered) {
		return
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", r.URL.EscapedPath()+"/"+run.RunID)
	if created {
		s.audit.Emit(r.Context(), "managed_postgres.restore_drill.started", &acct.ID, map[string]any{
			"run_id": run.RunID, "source_database_id": run.SourceDatabaseID, "point_in_time": run.PointInTime,
		})
		writeJSON(w, http.StatusAccepted, run)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *server) getManagedPostgresRestoreDrill(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	run, err := s.managedPostgres.GetRestoreDrill(r.Context(), acct.ID, r.PathValue("id"), r.PathValue("run_id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, run)
}

func (s *server) listManagedPostgresRestoreDrills(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	params := r.URL.Query()
	limit := 0
	if params.Has("limit") {
		var err error
		limit, err = strconv.Atoi(params.Get("limit"))
		if err != nil || limit < 1 || limit > api.ManagedPostgresRestoreDrillMaxLimit {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
	}
	page, err := s.managedPostgres.ListRestoreDrills(r.Context(), acct.ID, r.PathValue("id"), limit, params.Get("cursor"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) checkManagedPostgresRestoreDrill(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(r.URL.Query().Get("max_age"))
	if err != nil {
		managedPostgresProblem(w, fmt.Errorf("%w: %w", managedpostgres.ErrInvalid, err))
		return
	}
	required := r.URL.Query()["require_scheduled_checks"]
	if len(required) > 1 || len(required) == 1 && required[0] != "true" && required[0] != "false" {
		managedPostgresProblem(w, fmt.Errorf("%w: require_scheduled_checks must be true or false", managedpostgres.ErrInvalid))
		return
	}
	checkDrill := s.managedPostgres.CheckRestoreDrill
	if len(required) == 1 && required[0] == "true" {
		checkDrill = s.managedPostgres.CheckScheduledRestoreDrill
	}
	check, err := checkDrill(r.Context(), acct.ID, r.PathValue("id"), maxAge)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if check.Status == "missing" {
		check.RunNowCommandArgs = check.ScheduledRunNowArgs(r.PathValue("organization"))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, check)
}

func (s *server) planManagedPostgresRestoreDrill(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	params := r.URL.Query()
	req, err := api.ParseManagedPostgresRestoreDrillPlanRequest(params.Get("point_in_time"), params.Get("expect_table"))
	if err != nil {
		managedPostgresProblem(w, fmt.Errorf("%w: %w", managedpostgres.ErrInvalid, err))
		return
	}
	if values, present := params["app_rehearsal"]; present {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			managedPostgresProblem(w, fmt.Errorf("%w: app_rehearsal must be true or false", managedpostgres.ErrInvalid))
			return
		}
		req.AppRehearsal = values[0] == "true"
	}
	plan, err := s.managedPostgres.PlanRestoreDrill(r.Context(), acct.ID, r.PathValue("id"), req, func(source managedpostgres.Database) bool {
		return restoreDrillWithinPlan(acct.Plan, source)
	})
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	grant, company := postgresaccess.From(r.Context())
	// Before billing adoption a company database uses its creator's
	// personal quota. Other members can see whether admission is blocked.
	if company && !grant.Org.ResourceOwnershipEnabled && grant.Owner.ID != grant.Actor.ID {
		plan.BranchCapacity = nil
	}
	organization := ""
	if company {
		organization = grant.Org.Slug
	}
	switch {
	case plan.Status == "ready" && !req.AppRehearsal:
		plan.CommandArgs = plan.StartCommandArgs(organization, uuid.NewString())
	case plan.CanVerifyPolicyPoint():
		plan.VerificationCommandArgs = plan.StartCommandArgs(organization, uuid.NewString())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, plan)
}
