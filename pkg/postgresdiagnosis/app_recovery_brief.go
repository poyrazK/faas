package postgresdiagnosis

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AppRecoveryBrief combines the database brief with app-specific recovery evidence.
type AppRecoveryBrief struct {
	api.ManagedPostgresRecoveryBrief
	AppRehearsal        api.PostgresAppRehearsalCheck      `json:"app_rehearsal"`
	RehearsalAction     *api.ManagedPostgresRecoveryAction `json:"rehearsal_action,omitempty"`
	RehearsalPlanAction *api.ManagedPostgresRecoveryAction `json:"rehearsal_plan_action,omitempty"`
}

// ReadAppRecoveryBrief uses the same verdict as the standalone rehearsal check.
// The caller resolves the exact bound target before reading either report.
func ReadAppRecoveryBrief(ctx context.Context, client *api.Client, target IncidentTarget, maxAge, rehearsalMaxAge time.Duration) (AppRecoveryBrief, error) {
	brief, err := client.GetManagedPostgresRecoveryStatus(ctx, target.Organization, target.DatabaseID, maxAge)
	if err != nil {
		return AppRecoveryBrief{}, fmt.Errorf("read database recovery status: %w", err)
	}
	check, err := client.GetPostgresAppRehearsalCheck(ctx, target.App, target.Scope, target.DatabaseID, rehearsalMaxAge)
	if err != nil {
		return AppRecoveryBrief{}, fmt.Errorf("read app recovery rehearsal: %w", err)
	}
	if check.AppID != target.AppID || (target.Scope != api.DefaultEnvScope &&
		(check.ProjectID != target.ProjectID || check.EnvironmentID != target.EnvironmentID)) {
		return AppRecoveryBrief{}, api.ErrValidation("the selected app or environment changed while reading recovery status")
	}
	return AppRecoveryBrief{
		ManagedPostgresRecoveryBrief: brief,
		AppRehearsal:                 check,
		RehearsalAction:              rehearsalRecoveryAction(target, check, rehearsalMaxAge),
		RehearsalPlanAction:          rehearsalPlanAction(target, check),
	}, nil
}

func rehearsalRecoveryAction(target IncidentTarget, check api.PostgresAppRehearsalCheck, maxAge time.Duration) *api.ManagedPostgresRecoveryAction {
	if check.Passed {
		return nil
	}
	args := rehearsalRecoveryCommand(target)
	action := &api.ManagedPostgresRecoveryAction{DatabaseID: target.DatabaseID}
	if run := check.LatestAttempt; run != nil && check.NextAction != "retry_rehearsal_check" {
		action.Code, action.RunID = "inspect_app_rehearsal", run.ID
		action.CommandArgs = append(args, "status", run.ID, "--app", target.App, "--json")
	} else {
		action.Code = "check_app_rehearsal"
		action.CommandArgs = append(args, "check", target.DatabaseID, "--app", target.App, "--env", target.Scope, "--max-age", maxAge.String(), "--json")
	}
	return action
}

func rehearsalPlanAction(target IncidentTarget, check api.PostgresAppRehearsalCheck) *api.ManagedPostgresRecoveryAction {
	if check.Status != "stale" || check.LastSuccess == nil {
		return nil
	}
	id := check.LastSuccess.ID
	return &api.ManagedPostgresRecoveryAction{
		Code: "plan_app_rehearsal", DatabaseID: target.DatabaseID, RunID: id,
		CommandArgs: append(rehearsalRecoveryCommand(target), "plan", target.DatabaseID, "--app", target.App,
			"--env", target.Scope, "--point-in-time", "latest", "--probe-from", id, "--json"),
	}
}

func rehearsalRecoveryCommand(target IncidentTarget) []string {
	args := []string{"gregale"}
	if target.Organization != "" {
		args = append(args, "--org", target.Organization)
	}
	return append(args, "postgres", "rehearsal")
}
