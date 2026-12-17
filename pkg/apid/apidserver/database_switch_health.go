package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/databaseswitch"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/state"
)

// A recheck may be requested much later. Verify that both the original
// production release and the restored migration database still serve the app.
func (s *server) switchBindingCurrent(ctx context.Context, app state.App, sw state.DatabaseSwitch) (bool, error) {
	if _, ok := s.store.(state.ReleaseMigrationDatabaseStore); !ok {
		if s.managedPostgres == nil || s.managedPostgresBindings == nil {
			return false, errors.New("database binding catalog unavailable")
		}
		scoped, err := s.databaseSwitchOwnership(ctx, sw)
		if err != nil {
			return false, err
		}
		ctx = scoped
	}
	dbs, err := s.releaseMigrationDatabases(ctx, state.Account{ID: sw.AccountID}, app, sw.Scope)
	return len(dbs) == 1 && dbs[0].ID == sw.TargetDatabaseID, err
}

func (s *server) verifyDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, sw, ok := s.loadDatabaseSwitch(w, r, acct, false)
	if !ok {
		return
	}
	store, ok := s.store.(state.DatabaseSwitchVerificationStore)
	if !ok || s.databaseSwitchWorker() == nil {
		api.WriteProblem(w, api.ErrCapacity("database switch verification is unavailable"))
		return
	}
	if sw.RecheckingHealth() {
		s.writeDatabaseSwitch(w, r, http.StatusAccepted, sw)
		return
	}
	conflict := func(detail string) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "database_switch_verification_conflict", "Cannot recheck this switch", detail))
	}
	if sw.Phase != state.DatabaseSwitchCompleted || sw.HealthStatus != "failed" || sw.KeepsRelease() || sw.ActivatedAt == nil || sw.Scope != api.DefaultEnvScope ||
		(sw.Verification != nil && sw.Verification.Current != nil && sw.Verification.Current.Status != "failed") {
		conflict("Only an activated rollback whose latest health check failed can be verified again.")
		return
	}
	live, err := s.soleProductionDeployment(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify production traffic"))
		return
	}
	bound, err := s.switchBindingCurrent(r.Context(), app, sw)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the current database"))
		return
	}
	if !bound || live != sw.TargetDeploymentID {
		conflict("The rolled-back revision and restored database must still serve the app.")
		return
	}
	next, err := store.QueueDatabaseSwitchVerification(r.Context(), sw, time.Now().UTC())
	if errors.Is(err, state.ErrConflict) {
		conflict("Verification changed. Read the latest switch before retrying.")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not schedule verification"))
		return
	}
	s.audit.Emit(r.Context(), "app.database_switch_recheck_requested", &acct.ID, map[string]any{"app_id": app.ID, "switch_id": sw.ID, "verification_id": next.Verification.Current.ID, "requested_by": releaseApprovalActorLabel(r, acct)})
	s.writeDatabaseSwitch(w, r, http.StatusAccepted, next)
}

// observeProductionPath checks exclusive traffic ownership before and after
// each attributed response. Only bounded probe metadata leaves this method.
func (s *server) databaseSwitchHealth(ctx context.Context, sw state.DatabaseSwitch) databaseswitch.HealthReport {
	var report databaseswitch.HealthReport
	if sw.Scope != api.DefaultEnvScope {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthSkipped}
	}
	app, err := s.store.AppByID(ctx, sw.AppID)
	if err != nil || app.ID != sw.AppID || app.AccountID != sw.AccountID {
		return report
	}
	paths := app.Manifest.ReleaseProbePaths
	if app.PreviewOfSlug != "" || api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic ||
		!app.AcceptsRequestInvocations() || app.AppProtocol == api.AppProtocolGRPC ||
		app.Type == state.AppTypeFunction && len(paths) == 0 {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthSkipped}
	}
	if api.ValidateReleaseProbePaths(paths) != nil {
		return report
	}
	probeCtx, cancel := context.WithTimeout(ctx, api.RollbackProbeRoundTimeout(len(paths)))
	defer cancel()
	checkBinding := func() bool {
		bound, err := s.switchBindingCurrent(probeCtx, app, sw)
		if err != nil {
			report.Result = databaseswitch.HealthUnavailable
			return false
		}
		if !bound {
			report.Result = databaseswitch.HealthDatabaseChanged
		}
		return bound
	}
	if !checkBinding() {
		return report
	}
	return s.observeRollbackPaths(probeCtx, app, sw.TargetDeploymentID, paths, func() databaseswitch.HealthResult {
		if checkBinding() {
			return databaseswitch.HealthPassed
		}
		return report.Result
	})
}

func (s *server) observeRollbackPaths(ctx context.Context, app state.App, target string, paths []string, afterProbe func() databaseswitch.HealthResult) databaseswitch.HealthReport {
	var report databaseswitch.HealthReport
	for _, route := range release.DefaultProbeRoutes(paths) {
		start := time.Now()
		result := s.observeProductionPath(ctx, app, target, route.Path)
		probe := api.DatabaseSwitchProbe{Path: route.Path, Status: result.Status, HTTPStatus: result.HTTPStatus, DurationMS: time.Since(start).Milliseconds(), CheckedAt: result.CheckedAt}
		if id, err := uuid.Parse(result.ObservedDeploymentID); err == nil && id != uuid.Nil {
			probe.ObservedDeploymentID = id.String()
		}
		report.Probes = append(report.Probes, probe)
		if afterProbe != nil {
			if result := afterProbe(); result != databaseswitch.HealthPassed {
				report.Result = result
				return report
			}
		}
		switch result.Status {
		case api.PromotionServingVerified:
			continue
		case api.PromotionServingSuperseded:
			report.Result = databaseswitch.HealthSuperseded
		case api.PromotionServingFailed:
			report.Result = databaseswitch.HealthHTTPError
			if !result.MatchesExpectedDeployment(result.ObservedDeploymentID) {
				report.Result = databaseswitch.HealthWrongRevision
			}
		default:
			report.Result = databaseswitch.HealthUnavailable
		}
		return report
	}
	report.Result = databaseswitch.HealthPassed
	return report
}
