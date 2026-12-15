package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Restores that switch the app and keep its code: `gregale postgres restore
// --switch` (ADR-20261023181931 amendment 3). The switch is the one a
// rollback that restores the database runs, with the live release as its
// target, so it fences, drains and moves the bindings the same way and never
// changes the code.

// createDatabaseSwitch handles POST /v1/apps/{slug}/database-switches.
func (s *server) createDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	switches, ok := s.databaseSwitchStore()
	if !ok || s.databaseSwitchWorker() == nil || s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrDatabaseSwitchUnavailable("Managed PostgreSQL is not configured on this platform.", ""))
		return
	}
	if !s.databaseSwitchCanVerify(w, r, app) {
		return
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"a database switch restores and rebinds a managed PostgreSQL database; the key needs the postgres:manage scope as well"))
		return
	}
	// The switch creates a billable restored database, as a restore does.
	if !actorAccount(r, acct).EmailVerified() {
		api.WriteProblem(w, api.ErrEmailVerificationRequired())
		return
	}
	var req api.CreateDatabaseSwitchRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid database switch request: "+err.Error()))
		return
	}
	if target := req.ExpectedRehearsalTarget; target != nil &&
		(req.ExpectedPlanHash == "" || !api.ValidPostgresAppRehearsalID(req.RehearsalRunID) || !target.Valid(req.Scope)) {
		api.WriteProblem(w, api.ErrValidation("expected_rehearsal_target requires a reviewed rehearsal and valid target identities"))
		return
	}
	var sw state.DatabaseSwitch
	if req.ExpectedPlanHash == "" {
		if req.RehearsalRunID != "" {
			api.WriteProblem(w, api.ErrValidation("applying with rehearsal_run_id requires the reviewed restore switch plan hash"))
			return
		}
		selection, problem := s.keepReleaseSwitchFor(r, acct, app, req)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if problem := s.databaseSwitchRoom(r.Context(), acct); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		sw = selection.intent
	} else {
		// Read the already-reviewed inputs again under the existing apply
		// authorization. The worker also checks the source pin before fencing.
		expires, valid := api.ParseDatabaseRestoreSwitchPlanHash(req.ExpectedPlanHash)
		now := time.Now().UTC()
		if !valid {
			api.WriteProblem(w, api.ErrValidation("expected_plan_hash must come from a restore switch preview"))
			return
		}
		if !expires.After(now) || expires.After(now.Add(restoreSwitchPlanTTL)) {
			api.WriteProblem(w, restoreSwitchPlanChanged())
			return
		}
		preview, selection, problem := s.inspectRestoreSwitch(r, acct, app, req, switches)
		if problem != nil {
			if problem.Status == http.StatusConflict || problem.Status == http.StatusNotFound {
				problem = restoreSwitchPlanChanged()
			}
			api.WriteProblem(w, problem)
			return
		}
		if evidence := preview.Rehearsal; evidence != nil && evidence.Status != "matched" {
			api.WriteProblem(w, rehearsalConflict(evidence.Code, evidence.Detail).WithHint(evidence.NextAction))
			return
		}
		if preview.PlanHash == "" || reviewedRestoreSwitchHash(selection.intent, preview, expires) != req.ExpectedPlanHash || !expires.After(time.Now().UTC()) {
			api.WriteProblem(w, restoreSwitchPlanChanged())
			return
		}
		sw = selection.intent
		sw.RehearsalRunID = req.RehearsalRunID
	}
	created, err := switches.CreateDatabaseSwitch(r.Context(), sw)
	if problem := databaseSwitchCreateProblem(app, err); problem != nil {
		if problem.Status >= http.StatusInternalServerError {
			s.log.WarnContext(r.Context(), "database switch: record restore switch", "app", app.ID, "err", err)
		}
		api.WriteProblem(w, problem)
		return
	}
	s.recordKeepReleaseSwitch(r.Context(), acct, app, created)
	writeJSON(w, http.StatusAccepted, s.databaseSwitchView(r.Context(), created))
}

type restoreSwitchSelection struct {
	intent    state.DatabaseSwitch
	source    managedpostgres.Database
	bindings  []managedpostgres.Binding
	otherApps []string
	outside   int
}

// keepReleaseSwitchFor resolves the same release, source and binding set for
// preview and apply. It makes no reservations.
func (s *server) keepReleaseSwitchFor(r *http.Request, acct state.Account, app state.App, req api.CreateDatabaseSwitchRequest) (restoreSwitchSelection, *api.Problem) {
	ctx := r.Context()
	name, scope := strings.TrimSpace(req.Name), recoveryScope(strings.TrimSpace(req.Scope))
	point, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.PointInTime))
	var out restoreSwitchSelection
	switch {
	case strings.TrimSpace(req.DatabaseID) == "":
		return out, api.ErrValidation("database_id is required")
	case !api.ValidManagedPostgresDatabaseName(name):
		return out, api.ErrValidation("name must be a valid managed PostgreSQL database name")
	case err != nil:
		return out, api.ErrValidation("point_in_time must be an RFC3339 time inside the database's restore range")
	}
	out.intent = state.DatabaseSwitch{AccountID: acct.ID, AppID: app.ID, Scope: scope,
		UndoneDeploymentIDs: []string{}, SourceDatabaseID: strings.TrimSpace(req.DatabaseID), TargetName: name,
		RestorePoint: point.UTC().Truncate(time.Microsecond), RequestedBy: releaseApprovalActorLabel(r, acct), CreatedAt: time.Now().UTC()}
	source, err := s.managedPostgres.Get(ctx, acct.ID, out.intent.SourceDatabaseID)
	if err != nil {
		return out, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such managed PostgreSQL database")
	}
	bindings, err := s.managedPostgresBindings.List(ctx, acct.ID, source.ID)
	if err != nil {
		return out, customerCapacityProblem(s.log, "list database bindings", "Database switch temporarily unavailable",
			"Gregale could not list the database's bindings.", "Retry the request in a moment.", err)
	}
	otherApps := map[string]struct{}{}
	for _, b := range bindings {
		if b.State == managedpostgres.BindingStateDeleted {
			continue
		}
		switch {
		case b.AppID != app.ID:
			otherApps[b.AppID] = struct{}{}
		case recoveryScope(b.Scope) != scope:
			out.outside++
		default:
			out.bindings = append(out.bindings, b)
		}
	}
	if len(out.bindings) == 0 {
		return out, api.ErrDatabaseSwitchUnavailable(
			fmt.Sprintf("%s has no binding to this database in the %s scope.", app.Slug, scope),
			"Restore the database with gregale postgres restore and attach the copy.")
	}
	out.source = source
	for id := range otherApps {
		out.otherApps = append(out.otherApps, id)
	}
	out.intent.SourceDatabaseID = source.ID
	live, err := s.store.LiveDeploymentForScope(ctx, app.ID, scope)
	if errors.Is(err, state.ErrNotFound) {
		return out, api.ErrDatabaseSwitchUnavailable(
			fmt.Sprintf("%s has no live release in the %s scope, so there is nothing to switch.", app.Slug, scope),
			"Restore the database with gregale postgres restore and attach the copy.")
	}
	if err != nil {
		return out, customerCapacityProblem(s.log, "read live deployment", "Database switch temporarily unavailable",
			"Gregale could not read the app's live release.", "Retry the request in a moment.", err)
	}
	out.intent.FromDeploymentID, out.intent.TargetDeploymentID = live.ID, live.ID
	if split, ok := s.trafficSplitEarlierRelease(ctx, app.ID, scope); ok {
		return out, api.ErrDatabaseSwitchUnavailable(
			"More than one release serves this scope, so the app cannot be switched as one.",
			fmt.Sprintf("Return all traffic to one release (gregale release traffic rollback %s --to %s), then switch.", app.Slug, split.earlier))
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok || limits.DatabasesMax == 0 || !managedPostgresPlanAllows(limits, source.Spec) {
		return out, api.ErrDatabaseSwitchUnavailable("The account's plan does not allow restoring this database.", "Upgrade the plan.")
	}
	if source.State != managedpostgres.StateReady {
		return out, api.ErrDatabaseSwitchUnavailable(
			fmt.Sprintf("%s is %s. A new restore requires a ready database.", source.Name, source.State), "")
	}
	now := time.Now().UTC()
	earliest, latest, ok := source.RestoreRange(now)
	if point.After(now) || ok && (point.Before(earliest) || point.After(latest)) {
		return out, api.ErrDatabaseSwitchUnavailable("The selected restore point is outside the database's configured restore window.",
			"Pick a point inside the range gregale postgres get shows.")
	}
	return out, nil
}

// appBindsDatabase reports whether the app has a live binding to the
// database in the scope; the switch moves exactly those.
func (s *server) appBindsDatabase(ctx context.Context, acct state.Account, app state.App, scope, databaseID string) (bool, error) {
	bindings, err := s.managedPostgresBindings.List(ctx, acct.ID, databaseID)
	if err != nil {
		return false, err
	}
	for _, b := range bindings {
		if b.AppID == app.ID && recoveryScope(b.Scope) == recoveryScope(scope) && b.State != managedpostgres.BindingStateDeleted {
			return true, nil
		}
	}
	return false, nil
}

// databaseSwitchCreateProblem maps a failed switch insert to its answer.
func databaseSwitchCreateProblem(app state.App, err error) *api.Problem {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeDatabaseSwitchInProgress, "Database switch in progress",
			"This app already has a database switch that has not finished.").
			WithHint(fmt.Sprintf("Follow it with gregale rollback switches %s, or cancel it before it starts switching.", app.Slug))
	case errors.Is(err, state.ErrDatabaseSwitchesActive):
		return api.ErrDatabaseSwitchesActive(api.DatabaseSwitchesActivePerAccount)
	}
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Database switch temporarily unavailable",
		"Gregale could not record the database switch.").WithHint("Retry the request in a moment; if it continues, contact support.")
}

func (s *server) recordKeepReleaseSwitch(ctx context.Context, acct state.Account, app state.App, sw state.DatabaseSwitch) {
	s.log.Info("database restore switch requested", "app", app.ID, "deployment", sw.TargetDeploymentID,
		"switch", sw.ID, "source_database", sw.SourceDatabaseID, "restore_point", sw.RestorePoint)
	s.audit.Emit(ctx, "app.database_switch_requested", &acct.ID, map[string]any{
		"app_id": app.ID, "switch_id": sw.ID, "from": sw.FromDeploymentID, "to": sw.TargetDeploymentID, "mode": "keep_release",
		"source_database_id": sw.SourceDatabaseID, "restore_point": sw.RestorePoint.Format(time.RFC3339),
	})
	s.appendDatabaseSwitchAudit(ctx, sw, "requested")
}
