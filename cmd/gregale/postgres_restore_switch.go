package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale postgres restore <database> --switch <app>`: restore the database
// and move the app to the copy without changing its code (ADR-20261023181931
// amendment 3). It runs the switch a rollback that restores the database
// runs, with the live release as its target.

type postgresRestoreSwitch struct {
	database, name, pointInTime, app, scope, planHash, rehearsalRun string
	confirmed, noWait, dryRun                                       bool
	timeout, interval                                               time.Duration
}

func cmdPostgresRestoreSwitch(o postgresRestoreSwitch) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	sourceID, err := postgresDatabaseIDInOrganization(ctx, client, client.ProjectOrganization(), o.database)
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	req := api.CreateDatabaseSwitchRequest{
		DatabaseID: sourceID, Name: o.name, PointInTime: o.pointInTime, Scope: o.scope, ExpectedPlanHash: o.planHash, RehearsalRunID: o.rehearsalRun,
	}
	if o.dryRun {
		preview, err := client.PreviewDatabaseRestoreSwitch(ctx, o.app, req)
		if err != nil {
			return printErr("Could not preview the restore switch", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(preview))
		}
		renderPostgresRestoreSwitchPreview(osStdout, preview, "")
		return 0
	}
	if !o.confirmed {
		if jsonOutput || nonInteractive {
			return printErr("Confirmation required", errors.New("pass --yes to restore the database and switch the app"))
		}
		writePostgresRestoreSwitchPlan(osStderr, o)
		if !requireTyped(o.app) {
			return 1
		}
	}
	return startPostgresRestoreSwitch(client, o, req, "")
}

func startPostgresRestoreSwitch(client *Client, o postgresRestoreSwitch, req api.CreateDatabaseSwitchRequest, refreshCommand string) int {
	sw, err := client.CreateDatabaseSwitch(context.Background(), o.app, req)
	if err != nil {
		var refused *api.APIError
		if refreshCommand != "" && errors.As(err, &refused) &&
			(refused.Problem.Code == "restore_switch_plan_changed" || strings.HasPrefix(refused.Problem.Code, "restore_rehearsal_")) {
			problem := *refused
			problem.Problem.Hint = strings.TrimSpace(refused.Problem.Hint + " " + refreshCommand)
			err = &problem
		}
		return printErr("Could not restore and switch", err)
	}
	if o.noWait {
		if jsonOutput {
			return jsonOut(writeJSON(sw))
		}
		PrintOK(osStdout, "Database switch %s started; follow it with: gregale release rollback status %s %s --wait", sw.ID, o.app, sw.ID)
		return 0
	}
	return followDatabaseSwitch(client, o.app, api.MigrationDatabaseSwitch{DatabaseSwitch: sw}, o.timeout, o.interval)
}

func renderPostgresRestoreSwitchPreview(w io.Writer, preview api.DatabaseRestoreSwitchPreview, applyCommand string) {
	_, _ = fmt.Fprintf(w, "Restore switch for %s (%s) — %s (%s)\n", preview.App, preview.Scope, preview.Status, preview.Code)
	_, _ = fmt.Fprintln(w, preview.Detail)
	_, _ = fmt.Fprintf(w, "  %s → %s at %s\n", preview.SourceDatabase.Name, preview.TargetName, preview.PointInTime)
	if preview.ServingDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Serving release %s\n", preview.ServingDeploymentID)
	}
	for _, b := range preview.Bindings {
		_, _ = fmt.Fprintf(w, "  Binding %s (%s, %s)\n", b.EnvironmentKey, b.Access, b.State)
	}
	if len(preview.OtherAppNames) != 0 {
		_, _ = fmt.Fprintf(w, "  Other apps staying on the source %s\n", strings.Join(preview.OtherAppNames, ", "))
	}
	if preview.OtherAppCount > 0 || preview.OtherScopeCount > 0 {
		_, _ = fmt.Fprintf(w, "  %d other apps and %d bindings in other scopes stay on the source\n", preview.OtherAppCount, preview.OtherScopeCount)
	}
	if capacity := preview.DatabaseCapacity; capacity != nil {
		_, _ = fmt.Fprintf(w, "  Databases %d of %d in use\n", capacity.Used, capacity.Limit)
	}
	_, _ = fmt.Fprintln(w, preview.Downtime)
	_, _ = fmt.Fprintln(w, preview.PostRestoreWrites)
	if rehearsal := preview.Rehearsal; rehearsal != nil {
		_, _ = fmt.Fprintf(w, "  Rehearsal %s %s (%s)\n", rehearsal.RunID, rehearsal.Status, rehearsal.Code)
		_, _ = fmt.Fprintln(w, rehearsal.Detail)
		if rehearsal.HTTPStatus != 0 {
			_, _ = fmt.Fprintf(w, "  Rehearsal HTTP %d, cleanup %s\n", rehearsal.HTTPStatus, rehearsal.Cleanup)
		}
	}
	if preview.PlanHash != "" {
		_, _ = fmt.Fprintf(w, "  Plan %s expires %s\n", preview.PlanHash, preview.PlanExpiresAt.Format(time.RFC3339))
		if applyCommand != "" {
			_, _ = fmt.Fprintf(w, "  After review, run the following command and confirm the app name.\n  %s\n", applyCommand)
		} else {
			_, _ = fmt.Fprintln(w, "  After review, repeat with --plan-hash HASH and --yes in place of --dry-run.")
			if preview.Rehearsal != nil {
				_, _ = fmt.Fprintf(w, "  Keep --rehearsal-run %s when applying this plan.\n", preview.Rehearsal.RunID)
			}
		}
	}
	if rehearsal := preview.Rehearsal; rehearsal != nil && rehearsal.NextAction != "" && rehearsal.NextAction != preview.NextAction {
		_, _ = fmt.Fprintln(w, rehearsal.NextAction)
	}
	if preview.NextAction != "" {
		_, _ = fmt.Fprintln(w, preview.NextAction)
	}
}

// writePostgresRestoreSwitchPlan explains the switch before it is confirmed:
// the restore, the writes left in the source and the downtime.
func writePostgresRestoreSwitchPlan(w io.Writer, o postgresRestoreSwitch) {
	_, _ = fmt.Fprintf(w, "%s is restored to %s as a new database, %s, and %s moves to it; its code does not change.\n",
		o.database, o.pointInTime, o.name, o.app)
	_, _ = fmt.Fprintf(w, "Writes to %s after that moment stay only in %s, which keeps every write and is no longer bound to %s.\n",
		o.database, o.database, o.app)
	_, _ = fmt.Fprintf(w, "%s stops serving while it switches (usually under a minute, then a cold start).\n", o.app)
	_, _ = fmt.Fprintln(w, "Pass --yes to skip this prompt.")
}
