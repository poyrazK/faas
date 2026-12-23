package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func setRollbackHealthFlag(policy **api.DatabaseSwitchHealthPolicy, key, value string) error {
	if *policy == nil {
		p := api.DefaultDatabaseSwitchHealthPolicy()
		*policy = &p
	}
	if key == "--consecutive-successes" {
		n, err := strconv.Atoi(value)
		if err != nil {
			return errors.New("--consecutive-successes requires an integer")
		}
		(*policy).ConsecutiveSuccesses = n
		return nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 || d%time.Second != 0 || d > 10*time.Minute {
		return fmt.Errorf("%s requires a positive whole-second duration up to 10m", key)
	}
	if key == "--stabilize-for" {
		(*policy).StabilizeSeconds = int(d / time.Second)
	} else {
		(*policy).TimeoutSeconds = int(d / time.Second)
	}
	return nil
}

func cmdRollbackVerification(action string, args []string) int {
	usage := "usage: gregale rollback " + action + " <slug> (<switch-id> | --operation UUID) [--json]"
	fs := newFlagSet("rollback "+action, flag.ContinueOnError)
	operation := fs.String("operation", "", "checked code rollback operation UUID")
	timeout, interval := 12*time.Minute, 2*time.Second
	if action == "verify" {
		usage += " [--timeout 12m] [--poll-interval 2s]"
		fs.DurationVar(&timeout, "timeout", timeout, "wait deadline")
		fs.DurationVar(&interval, "poll-interval", interval, "poll interval")
	}
	if hasHelpFlag(args) {
		PrintUsage(osStdout, usage, "rollback")
		return 0
	}
	pos, err := parseSwitchArgs(fs, args)
	var codeRollback bool
	fs.Visit(func(f *flag.Flag) { codeRollback = codeRollback || f.Name == "operation" })
	if codeRollback {
		id, parseErr := uuid.Parse(*operation)
		if len(pos) != 1 || parseErr != nil || id == uuid.Nil {
			PrintUsage(osStderr, usage, "rollback")
			return 1
		}
		pos = append(pos, id.String())
	}
	if err != nil || len(pos) != 2 || timeout <= 0 || interval <= 0 || pos[0] == "" || pos[1] == "" || strings.Contains(pos[1], "/") {
		PrintUsage(osStderr, usage, "rollback")
		return 1
	}
	slug, id := pos[0], pos[1]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	if codeRollback {
		return codeRollbackVerification(ctx, client, action, slug, id, interval)
	}
	if action == "diagnose" {
		sw, err := client.GetDatabaseSwitch(ctx, slug, id)
		if err != nil {
			return printErr("Read database switch failed", err)
		}
		if sw.ID != id {
			return printErr("Unexpected switch", errors.New("the returned switch ID differs from the request"))
		}
		if jsonOutput {
			return jsonOut(writeJSON(sw))
		}
		writeDatabaseSwitch(osStdout, slug, api.MigrationDatabaseSwitch{DatabaseSwitch: sw})
		if sw.Verification == nil || sw.Verification.Current == nil {
			_, _ = fmt.Fprintln(osStdout, "No per-path observations recorded.")
		}
		return 0
	}
	sw, err := client.VerifyDatabaseSwitch(ctx, slug, id)
	if err != nil {
		return printErr("Could not start verification", err)
	}
	if sw.ID != id || sw.Phase != "health_failed" || sw.Verification == nil || sw.Verification.Current == nil || sw.Verification.Current.ID == "" || len(sw.Verification.History) == 0 || sw.TargetDeploymentID == "" || sw.TargetDatabaseID == "" {
		return printErr("Verification unavailable", errors.New("missing recheck receipt for the failed rollback"))
	}
	runID := sw.Verification.Current.ID
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "Rechecking %s on %s. The original rollback result stays on record.\n", revisionRef(sw.TargetRevision, sw.TargetDeploymentID), sw.TargetName)
	}
	for sw.Verification.Current.Status == "checking" {
		select {
		case <-ctx.Done():
			return printErr("Verification pending", fmt.Errorf("check progress with gregale rollback diagnose %s %s", slug, id))
		case <-time.After(interval):
		}
		next, err := client.GetDatabaseSwitch(ctx, slug, id)
		if err != nil {
			if api.TransientReadError(err) || ctx.Err() != nil {
				continue
			}
			return printErr("Read verification failed", err)
		}
		if next.ID != id || next.AppID != sw.AppID || next.TargetDeploymentID != sw.TargetDeploymentID || next.TargetDatabaseID != sw.TargetDatabaseID ||
			next.Phase != "health_failed" || next.Verification == nil || next.Verification.Current == nil || next.Verification.Current.ID != runID {
			return printErr("Verification changed", errors.New("the server returned a different switch, target or verification attempt"))
		}
		sw = next
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(sw)); code != 0 {
			return code
		}
	} else {
		writeSwitchVerification(osStdout, sw)
	}
	if sw.Verification.Current.Status != "passed" {
		if !jsonOutput {
			PrintWarn(osStderr, "Recovery remains unconfirmed. Keep both databases and inspect the failing checks.")
		}
		return 1
	}
	if !jsonOutput {
		PrintOK(osStdout, "Production health is now verified. The database and traffic were unchanged by this check.")
	}
	return 0
}

func latestSwitchRecheck(sw api.DatabaseSwitch) string {
	if v := sw.Verification; v != nil && v.Current != nil && len(v.History) > 0 {
		return v.Current.Status
	}
	return ""
}

func writeSwitchVerification(w io.Writer, sw api.DatabaseSwitch) {
	writeRollbackVerification(w, sw.Verification, sw.TargetDeploymentID+" on database "+sw.TargetDatabaseID)
}

func writeRollbackVerification(w io.Writer, v *api.DatabaseSwitchVerification, expected string) {
	if v == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Health policy  %d successful rounds over at least %ds, timeout %ds\n", v.Policy.ConsecutiveSuccesses, v.Policy.StabilizeSeconds, v.Policy.TimeoutSeconds)
	if v.Current == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Expected       %s\n", expected)
	writeRun := func(label string, r api.DatabaseSwitchVerificationRun) {
		_, _ = fmt.Fprintf(w, "%s  %s  %s  %s  %d rounds, %d consecutive successes", label, r.ID, r.StartedAt.UTC().Format(time.RFC3339), r.Status, r.Rounds, r.Successes)
		if r.Code != "" {
			_, _ = fmt.Fprintf(w, "  %s", r.Code)
		}
		_, _ = fmt.Fprintln(w)
		if r.StableSince != nil {
			_, _ = fmt.Fprintf(w, "  Healthy since %s\n", r.StableSince.UTC().Format(time.RFC3339))
		}
		for _, p := range r.Probes {
			writeRollbackProbe(w, "Probe", p)
		}
		if r.LastFailure != nil && !slices.Contains(r.Probes, *r.LastFailure) {
			writeRollbackProbe(w, "Last failure", *r.LastFailure)
		}
	}
	for _, r := range v.History {
		writeRun("Previous", r)
	}
	writeRun("Latest", *v.Current)
}

func writeRollbackProbe(w io.Writer, label string, p api.DatabaseSwitchProbe) {
	observed := p.ObservedDeploymentID
	if observed == "" {
		observed = "unconfirmed"
	}
	status := "no HTTP status"
	if p.HTTPStatus != 0 {
		status = fmt.Sprintf("HTTP %d", p.HTTPStatus)
	}
	_, _ = fmt.Fprintf(w, "  %s %s GET %s  %s  %s  %dms  revision %s\n", label, p.CheckedAt.UTC().Format(time.RFC3339), p.Path, status, p.Status, p.DurationMS, observed)
}
