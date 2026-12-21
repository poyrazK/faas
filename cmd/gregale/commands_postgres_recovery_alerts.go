package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRecoveryAlerts(args []string) int {
	const command = "postgres recovery alerts"
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" <set|status|disable> DATABASE", "postgres")
		return 1
	}
	verb := args[0]
	fs := newFlagSet(command+" "+verb, flag.ContinueOnError)
	var maxAge, blockedFor, backupGrace *string
	var requireScheduledChecks *bool
	switch verb {
	case "set":
		maxAge = fs.String("max-age", "7d", "maximum evidence age")
		blockedFor = fs.String("blocked-for", "30m", "schedule blocker grace period")
		backupGrace = fs.String("backup-grace", "", "enable portable backup alerts with a grace period, or turn them off with off")
		requireScheduledChecks = fs.Bool("require-scheduled-checks", false, "require passing row checks from the current schedule")
	case "status", "disable":
	default:
		PrintUsage(os.Stderr, "usage: gregale "+command+" <set|status|disable> DATABASE", "postgres")
		return 1
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" "+verb+" DATABASE", "postgres")
		return 1
	}
	var policy api.ManagedPostgresRecoveryAlertPolicy
	if verb == "set" {
		age, ageErr := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
		grace, graceErr := api.ParseManagedPostgresRestoreDrillMaxAge(*blockedFor)
		if ageErr != nil || graceErr != nil || age%time.Second != 0 || grace%time.Second != 0 ||
			age < api.ManagedPostgresRecoveryAlertMinAgeSeconds*time.Second || age > api.ManagedPostgresRecoveryAlertMaxAgeSeconds*time.Second ||
			grace < api.ManagedPostgresRecoveryAlertMinBlockedSeconds*time.Second || grace > api.ManagedPostgresRecoveryAlertMaxBlockedSeconds*time.Second {
			_, _ = fmt.Fprintln(os.Stderr, "Use whole-second durations. --max-age ranges from 5m to 30d and --blocked-for ranges from 1m to 24h.")
			return 1
		}
		policy = api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: int(age / time.Second), BlockedAfterSeconds: int(grace / time.Second)}
		if flagSet(fs, "require-scheduled-checks") {
			policy.RequireScheduledChecks = requireScheduledChecks
		}
		switch *backupGrace {
		case "":
		case "off":
			seconds := 0
			policy.BackupGraceSeconds = &seconds
		default:
			duration, err := api.ParseManagedPostgresRestoreDrillMaxAge(*backupGrace)
			if err != nil || duration%time.Second != 0 || duration < api.ManagedPostgresRecoveryAlertMinBlockedSeconds*time.Second ||
				duration > api.ManagedPostgresRecoveryAlertMaxBlockedSeconds*time.Second {
				_, _ = fmt.Fprintln(os.Stderr, "Use a whole-second --backup-grace from 1m to 24h, or use off.")
				return 1
			}
			seconds := int(duration / time.Second)
			policy.BackupGraceSeconds = &seconds
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	var view api.ManagedPostgresRecoveryAlerts
	switch verb {
	case "set":
		view, err = client.SetManagedPostgresRecoveryAlerts(ctx, org, id, policy)
	case "disable":
		view, err = client.DisableManagedPostgresRecoveryAlerts(ctx, org, id)
	case "status":
		view, err = client.GetManagedPostgresRecoveryAlerts(ctx, org, id)
	}
	if err != nil {
		return printErr("Could not "+verb+" recovery alerts", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(view))
	}
	if view.Policy == nil {
		_, _ = fmt.Fprintln(osStdout, "Recovery alerts disabled")
	} else {
		_, _ = fmt.Fprintf(osStdout, "Recovery alerts enabled. Maximum evidence age %s. Blocker grace period %s.\n",
			time.Duration(view.Policy.MaxAgeSeconds)*time.Second, time.Duration(view.Policy.BlockedAfterSeconds)*time.Second)
		if required := view.Policy.RequireScheduledChecks; required != nil && *required {
			_, _ = fmt.Fprintln(osStdout, "Passing row checks from the current drill schedule are required.")
		}
		if seconds := view.Policy.BackupGraceSeconds; seconds != nil && *seconds > 0 {
			_, _ = fmt.Fprintf(osStdout, "Portable backup alerts enabled. Grace period %s.\n", time.Duration(*seconds)*time.Second)
		}
	}
	for _, alert := range view.Alerts {
		state := "open"
		if alert.ResolvedAt != nil {
			state = alert.Resolution
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %s  %s  email %s  %s\n", alert.AlertID, alert.Code, state, alert.EmailStatus, alert.NextAction)
		printPostgresRecoveryAlertAction(alert)
	}
	return 0
}

func printPostgresRecoveryAlertAction(alert api.ManagedPostgresRecoveryAlert) {
	switch {
	case alert.ArchiveID != "":
		_, _ = fmt.Fprintf(osStdout, "  Archive %s", alert.ArchiveID)
	case alert.ScheduledChecks:
		_, _ = fmt.Fprint(osStdout, "  Scheduled row checks")
		if alert.ScheduleRevision != "" {
			_, _ = fmt.Fprintf(osStdout, "  revision %s", alert.ScheduleRevision)
		}
		if len(alert.FailedCheckNames) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  failed checks %s", strings.Join(alert.FailedCheckNames, ", "))
		}
	default:
		return
	}
	if alert.RunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  run %s", alert.RunID)
	}
	_, _ = fmt.Fprintln(osStdout)
	action := alert.Action
	if alert.ScheduledChecks {
		action = alert.ScheduledAction
	}
	if action != nil {
		_, _ = fmt.Fprintln(osStdout, "  "+strings.Join(action.CommandArgs, " "))
	}
}
