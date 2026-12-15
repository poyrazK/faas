package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreSwitchVerification(args []string) int {
	if len(args) == 0 || args[0] != "verify" && args[0] != "status" && args[0] != "check" {
		return printErr("Invalid restore switch command", api.ErrValidation("use gregale postgres restore-switch verify, status, or check with the switch ID"))
	}
	fs := newFlagSet("postgres restore-switch "+args[0], flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	var maxAgeArg string
	var wait, requireCurrent bool
	var timeout, interval time.Duration
	switch args[0] {
	case "check":
		fs.StringVar(&maxAgeArg, "max-age", "", "maximum age of the latest passing probe")
		fs.BoolVar(&requireCurrent, "require-current", false, "require the verified release and restored database binding to still match")
	case "verify":
		fs.BoolVar(&wait, "wait", false, "wait for the switch to complete before verifying")
		fs.DurationVar(&timeout, "timeout", databaseSwitchDefaultTimeout, "maximum wait for the switch")
		fs.DurationVar(&interval, "poll-interval", 2*time.Second, "delay between switch status reads")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidDeploymentResponseCheckID(fs.Arg(0)) {
		return printErr("Invalid restore switch ID", api.ErrValidation("supply the UUID from the restore switch receipt"))
	}
	if wait && (timeout <= 0 || interval <= 0) || !wait && (flagSet(fs, "timeout") || flagSet(fs, "poll-interval")) {
		return printErr("Invalid verification wait settings", api.ErrValidation("use positive --timeout and --poll-interval with --wait"))
	}
	var maxAge time.Duration
	if args[0] == "check" {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(maxAgeArg)
		if err != nil {
			return printErr("Invalid verification age limit", err)
		}
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if args[0] != "verify" {
		var out api.PostgresRestoreSwitchStatus
		if args[0] == "check" {
			check := client.CheckPostgresRestoreSwitch
			if requireCurrent {
				check = client.CheckCurrentPostgresRestoreSwitch
			}
			out, err = check(ctx, slug, fs.Arg(0), maxAge)
		} else {
			out, err = client.GetPostgresRestoreSwitchStatus(ctx, slug, fs.Arg(0))
		}
		if err != nil {
			return printErr("Could not read restore switch verification", err)
		}
		if jsonOutput {
			if exit := jsonOut(writeJSON(out)); exit != 0 {
				return exit
			}
		} else {
			renderPostgresRestoreSwitchStatus(out)
			if check := out.Check; check != nil {
				_, _ = fmt.Fprintf(osStdout, "Verification gate %s (%s)\n%s Next action: %s\n", check.Status, check.Code, check.Detail, check.NextAction)
			}
		}
		if args[0] == "check" && !out.Check.Passed {
			return 1
		}
		return 0
	}
	if wait {
		return verifyPostgresRestoreSwitchAfterWait(ctx, client, slug, fs.Arg(0), timeout, interval)
	}
	out, err := client.VerifyPostgresRestoreSwitch(ctx, slug, fs.Arg(0))
	if err != nil {
		return printErr("Could not verify the restore switch", err)
	}
	return renderPostgresRestoreSwitchVerification(out)
}

func renderPostgresRestoreSwitchVerification(out api.PostgresRestoreSwitchVerification) int {
	if jsonOutput {
		if exit := jsonOut(writeJSON(out)); exit != 0 {
			return exit
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore switch %s for %s (%s) • %s\n", out.SwitchID, out.App, out.Scope, out.SwitchPhase)
		_, _ = fmt.Fprintf(osStdout, "Verification %s (%s)\n%s\n", out.Verification.Status, out.Verification.Code, out.Verification.Detail)
		if out.Verification.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "HTTP %d from the app on %s (%s)\n",
				out.Verification.HTTPStatus, out.TargetDatabaseID, out.Verification.EnvironmentKey)
		}
		if out.Verification.NextAction == "wait_for_switch" || out.Verification.NextAction == "inspect_switch" {
			_, _ = fmt.Fprintf(osStdout, "Inspect the switch with gregale release rollback status %s %s\n", out.App, out.SwitchID)
		}
	}
	switch out.Verification.Status {
	case api.RestoreSwitchVerificationPassed:
		return 0
	case api.RestoreSwitchVerificationFailed:
		return postgresRehearsalFailedExit
	case api.RestoreSwitchVerificationStale:
		return 5
	default:
		return 3
	}
}

func renderPostgresRestoreSwitchStatus(out api.PostgresRestoreSwitchStatus) {
	sw := out.Switch
	_, _ = fmt.Fprintf(osStdout, "Restore switch %s for %s (%s) • %s\n", sw.ID, out.App, sw.Scope, sw.Phase)
	if sw.TargetDatabaseID != "" {
		_, _ = fmt.Fprintf(osStdout, "Restored database %s (%s)\n", sw.TargetName, sw.TargetDatabaseID)
	}
	if out.LatestAttempt == nil {
		_, _ = fmt.Fprintln(osStdout, "Verification history is empty.")
		return
	}
	latest := out.LatestAttempt
	_, _ = fmt.Fprintf(osStdout, "Latest verification %s (%s) • %s at %s\n%s\n",
		latest.Verification.Status, latest.Verification.Code, latest.AttemptID, latest.AttemptedAt.Format(time.RFC3339),
		latest.Verification.Detail)
	if pass := out.LastPass; pass != nil && pass.AttemptID != latest.AttemptID {
		_, _ = fmt.Fprintf(osStdout, "Last pass %s at %s\n", pass.AttemptID, pass.AttemptedAt.Format(time.RFC3339))
	}
}
