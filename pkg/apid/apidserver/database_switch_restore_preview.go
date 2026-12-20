package apidserver

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

const restoreSwitchPlanTTL = 10 * time.Minute

func (s *server) previewRestoreDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresReadSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"A restore switch preview requires postgres:read."))
		return
	}
	switches, ok := s.databaseSwitchStore()
	if !ok || s.databaseSwitchWorker() == nil || s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrDatabaseSwitchUnavailable("Managed PostgreSQL is not configured on this platform.", ""))
		return
	}
	query := r.URL.Query()
	preview, selection, problem := s.inspectRestoreSwitch(r, acct, app, api.CreateDatabaseSwitchRequest{
		DatabaseID: query.Get("database_id"), Name: query.Get("name"), PointInTime: query.Get("point_in_time"), Scope: query.Get("scope"),
		RehearsalRunID: query.Get("rehearsal_run_id"),
	}, switches)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// A shared source can have peers outside the viewer's app grant.
	for _, id := range selection.otherApps {
		peer, err := s.store.AppByID(r.Context(), id)
		if err == nil && peer.Slug != "" && s.authorizeNamedApp(r, acct, peer) == nil {
			preview.OtherAppNames = append(preview.OtherAppNames, peer.Slug)
		}
	}
	slices.Sort(preview.OtherAppNames)
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) inspectRestoreSwitch(r *http.Request, acct state.Account, app state.App, req api.CreateDatabaseSwitchRequest, switches state.DatabaseSwitchStore) (api.DatabaseRestoreSwitchPreview, restoreSwitchSelection, *api.Problem) {
	if req.RehearsalRunID != "" && !api.ValidPostgresAppRehearsalID(req.RehearsalRunID) {
		return api.DatabaseRestoreSwitchPreview{}, restoreSwitchSelection{}, api.ErrValidation("rehearsal_run_id must be a lowercase UUID")
	}
	selection, problem := s.keepReleaseSwitchFor(r, acct, app, req)
	sw := selection.intent
	if problem != nil && (problem.Status != http.StatusConflict || selection.source.ID == "") {
		return api.DatabaseRestoreSwitchPreview{}, selection, problem
	}
	preview := api.DatabaseRestoreSwitchPreview{
		App: app.Slug, AppID: app.ID, Scope: sw.Scope, ServingDeploymentID: sw.FromDeploymentID,
		SourceDatabase: api.ReleaseDatabaseRef{ID: sw.SourceDatabaseID, Name: selection.source.Name},
		TargetName:     sw.TargetName, PointInTime: sw.RestorePoint.Format(time.RFC3339Nano),
		OtherAppCount: len(selection.otherApps), OtherScopeCount: selection.outside,
		Bindings:          make([]api.DatabaseRestoreSwitchBinding, 0, len(selection.bindings)),
		Downtime:          "The app stops serving while it is fenced and drained, then cold starts on the restored database.",
		PostRestoreWrites: "Writes after the restore point stay on the source database.",
	}
	for _, b := range selection.bindings {
		preview.Bindings = append(preview.Bindings, api.DatabaseRestoreSwitchBinding{
			ID: b.ID, EnvironmentKey: b.EnvironmentKey, Access: string(b.Access), State: string(b.State),
		})
	}
	slices.SortFunc(preview.Bindings, func(a, b api.DatabaseRestoreSwitchBinding) int { return cmp.Compare(a.ID, b.ID) })

	ctx := r.Context()
	readiness := s.managedPostgres.ReadRestoreReadiness(ctx, selection.source)
	preview.RestoreReadiness = &readiness
	if req.RehearsalRunID != "" {
		evidence, evidenceErr := s.inspectRestoreSwitchRehearsal(ctx, app, selection, req.RehearsalRunID, req.ExpectedRehearsalTarget)
		if evidenceErr != nil {
			return api.DatabaseRestoreSwitchPreview{}, selection, api.ErrCapacity("could not verify the reviewed rehearsal")
		}
		preview.Rehearsal = &evidence
	}
	if problem == nil {
		problem = s.restoreSwitchBlocker(r, acct, selection, switches, &preview)
		selection.blocker = problem
	}
	if problem != nil {
		if problem.Status >= http.StatusInternalServerError {
			return api.DatabaseRestoreSwitchPreview{}, selection, problem
		}
		preview.Status, preview.Code, preview.Detail, preview.NextAction = "blocked", problem.Code, problem.Detail, problem.Hint
		return preview, selection, nil
	}

	if evidence := preview.Rehearsal; evidence != nil && evidence.Status != "matched" {
		preview.Status, preview.Code, preview.Detail, preview.NextAction = "blocked", evidence.Code, evidence.Detail, evidence.NextAction
		return preview, selection, nil
	}

	preview.Status, preview.Code, preview.Detail = "ready", "restore_switch_ready", "The selected point is within the reported restore bounds and the app can be switched."
	if readiness.Range == nil && preview.Rehearsal != nil {
		// A matched rehearsal directly verified this exact restore point on
		// the same source. Admission still checks the configured window.
		preview.Detail = "The completed rehearsal verified this restore point and the app can be switched."
	} else if readiness.Range == nil {
		preview.Status, preview.Code, preview.Detail = "unknown", readiness.Code, readiness.Detail
		// A retention policy permits a reviewed attempt within that policy.
		// Without either a policy or observed bounds, there is nothing to approve.
		if readiness.Code != "restore_history_bounds_unverified" || readiness.EffectiveWindowSeconds == nil {
			preview.NextAction = "Check restore coverage or verify a restore point before previewing the switch again."
			return preview, selection, nil
		}
	}
	selection.intent.ReviewedSourceHash = managedpostgres.RestoreSwitchSourceHash(selection.source, selection.bindings)
	expires := time.Now().UTC().Add(restoreSwitchPlanTTL).Truncate(time.Second)
	preview.PlanHash, preview.PlanExpiresAt = reviewedRestoreSwitchHash(selection.intent, preview, expires), &expires
	return preview, selection, nil
}

func (s *server) restoreSwitchBlocker(r *http.Request, acct state.Account, selected restoreSwitchSelection, switches state.DatabaseSwitchStore, preview *api.DatabaseRestoreSwitchPreview) *api.Problem {
	ctx, sw := r.Context(), selected.intent
	if !s.managedPostgresBindings.CanVerifyCutoverCredentials() {
		return api.ErrDatabaseSwitchUnavailable("The platform cannot verify credentials for the restored copy.", "Retry later.")
	}
	appBusy, active, err := switches.DatabaseSwitchAdmission(ctx, sw.AccountID, sw.AppID)
	if err != nil {
		return customerCapacityProblem(s.log, "read active database switches", "Database switch temporarily unavailable",
			"Gregale could not read active database switches.", "Retry in a moment.", err)
	}
	if appBusy {
		return databaseSwitchCreateProblem(state.App{Slug: preview.App}, state.ErrConflict)
	}
	if active >= api.DatabaseSwitchesActivePerAccount {
		return api.ErrDatabaseSwitchesActive(api.DatabaseSwitchesActivePerAccount)
	}

	used, limit, err := s.managedPostgres.DatabaseRoom(ctx, acct.ID)
	if err == nil {
		preview.DatabaseCapacity = &api.DatabaseRestoreSwitchCapacity{Used: used, Limit: limit}
		if used >= int64(limit) {
			return databaseSwitchQuotaProblem(used, limit)
		}
	} else if errors.Is(err, managedpostgres.ErrQuotaExceeded) {
		return api.ErrDatabaseSwitchUnavailable("The account's plan does not allow restoring this database.", "Upgrade the plan.")
	} else if !errors.Is(err, managedpostgres.ErrUnsupported) {
		return customerCapacityProblem(s.log, "count managed databases", "Database switch temporarily unavailable",
			"Gregale could not count the account's managed databases.", "Retry the request in a moment.", err)
	}

	_, err = s.managedPostgres.FindByName(ctx, sw.AccountID, sw.TargetName)
	if err == nil {
		return api.NewProblem(http.StatusConflict, "restore_switch_target_exists", "Restore target name is taken",
			"A database already uses the requested name.").WithHint("Choose a new name for the restored database.")
	}
	if !errors.Is(err, managedpostgres.ErrNotFound) {
		return customerCapacityProblem(s.log, "check database switch target name", "Database switch temporarily unavailable",
			"Gregale could not check the target name.", "Retry in a moment.", err)
	}
	for _, b := range selected.bindings {
		if b.State != managedpostgres.BindingStateReady || b.RotationPreviousGeneration != 0 || b.LeaseToken != "" {
			return api.ErrDatabaseSwitchUnavailable("A binding is not ready to move.", "Wait for pending binding changes, then preview again.")
		}
	}

	readiness := preview.RestoreReadiness
	if readiness.Status == "unavailable" {
		return api.NewProblem(http.StatusConflict, readiness.Code, "Restore point unavailable", readiness.Detail)
	}
	if readiness.Range != nil {
		first, firstErr := time.Parse(time.RFC3339Nano, readiness.Range.Earliest)
		last, lastErr := time.Parse(time.RFC3339Nano, readiness.Range.Latest)
		if firstErr != nil || lastErr != nil || sw.RestorePoint.Before(first) || !sw.RestorePoint.Before(last) {
			return api.NewProblem(http.StatusConflict, "restore_switch_point_outside_window", "Restore point is outside the reported bounds",
				"The provider did not report restore history covering the selected point.")
		}
	} else if readiness.EffectiveWindowSeconds != nil {
		first := time.Now().UTC().Add(-time.Duration(*readiness.EffectiveWindowSeconds) * time.Second)
		if sw.RestorePoint.Before(first) || sw.RestorePoint.Before(selected.source.CreatedAt) {
			return api.NewProblem(http.StatusConflict, "restore_switch_point_outside_window", "Restore point is outside the retention policy",
				"The selected point is older than the provider's reported retention policy.")
		}
	}
	return nil
}

func reviewedRestoreSwitchHash(sw state.DatabaseSwitch, preview api.DatabaseRestoreSwitchPreview, expires time.Time) string {
	// The bounds advance with time. Pin their verdict and the reported policy,
	// then recheck point membership on apply.
	input, _ := json.Marshal(struct {
		Target                   []string
		Window                   *int64
		OtherApps, OtherBindings int
		Rehearsal                *api.DatabaseRestoreSwitchRehearsal `json:",omitempty"`
	}{
		Target: []string{sw.AccountID, sw.AppID, sw.Scope, sw.FromDeploymentID, sw.SourceDatabaseID,
			sw.TargetName, sw.RestorePoint.Format(time.RFC3339Nano), sw.ReviewedSourceHash,
			preview.Status, preview.Code, expires.Format(time.RFC3339)},
		Window:    preview.RestoreReadiness.EffectiveWindowSeconds,
		OtherApps: preview.OtherAppCount, OtherBindings: preview.OtherScopeCount,
		Rehearsal: preview.Rehearsal,
	})
	return fmt.Sprintf("v1.%d.%x", expires.Unix(), sha256.Sum256(input))
}

func restoreSwitchPlanChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, "restore_switch_plan_changed", "Restore switch plan changed",
		"The preview expired or its inputs or readiness changed.").WithHint("Run the dry run again and review the new plan.")
}
