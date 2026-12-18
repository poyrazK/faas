package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdRollbackTargets(action string, args []string) int {
	protect := action == "protect"
	usage := "usage: gregale rollback " + action + " [<slug>|--app <slug>]"
	fs := newFlagSet("rollback "+action, flag.ContinueOnError)
	app := fs.String("app", "", "app slug")
	var to, cursor string
	var before int
	var ttl time.Duration
	if protect {
		usage += " --to <deployment_id|vN> [--ttl 168h]"
		fs.StringVar(&to, "to", "", "revision to protect")
		fs.DurationVar(&ttl, "ttl", 168*time.Hour, "protection duration")
	} else {
		usage += " [--cursor TOKEN|--before-revision N]"
		fs.StringVar(&cursor, "cursor", "", "continuation cursor from the previous page")
		fs.IntVar(&before, "before-revision", 0, "cursor from the previous page of targets")
	}
	usage += " [--json]"
	if hasHelpFlag(args) {
		PrintUsage(osStdout, usage, "rollback")
		return 0
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	positional, err := mergeAppFlag(fs.Args(), *app, 1)
	if err != nil || len(positional) > 1 || protect && !validDeploymentRef(to) {
		PrintUsage(osStderr, usage, "rollback")
		return 1
	}
	if before < 0 || before != 0 && cursor != "" {
		return printErr("Invalid page cursor", errors.New("provide --cursor or a positive --before-revision"))
	}
	if protect && (ttl < time.Second || ttl > time.Duration(api.AppRollbackProtectionMaxSeconds)*time.Second || ttl%time.Second != 0) {
		return printErr("Invalid protection duration", errors.New("--ttl must be whole seconds between 1s and 168h"))
	}
	var slug string
	if len(positional) > 0 {
		slug = positional[0]
	}
	slug, err = resolveRequiredAppSlug(slug)
	if err != nil || !validCLISlug(slug) {
		return printErr("Invalid app", errors.New("pass the app slug or use --app <slug>"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if protect {
		hold, err := client.ProtectAppRollback(ctx, slug, api.AppRollbackProtectionRequest{TargetDeploymentID: to, TTLSeconds: int(ttl / time.Second)})
		if err != nil {
			return printErr("Could not protect rollback target", err)
		}
		if hold.ManualUntil == nil || hold.DeploymentID == "" || hold.LayerBytes <= 0 {
			return printErr("Invalid receipt", errors.New("server did not confirm the protected revision"))
		}
		if jsonOutput {
			return jsonOut(writeJSON(hold))
		}
		_, _ = fmt.Fprintf(osStdout, "Protected %s (%s) through %s UTC, %d layer bytes\n", slug, hold.DeploymentID, hold.ManualUntil.UTC().Format("2006-01-02 15:04:05"), hold.LayerBytes)
		return 0
	}
	var list api.AppRollbackTargets
	if cursor != "" {
		list, err = client.AppRollbackTargetsAfter(ctx, slug, cursor)
	} else {
		list, err = client.AppRollbackTargetsPage(ctx, slug, before)
	}
	if err != nil {
		return printErr("Could not list rollback targets", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	_, _ = fmt.Fprintf(osStdout, "%s is serving v%d (%s)\n", slug, list.CurrentRevision, list.CurrentDeploymentID)
	if len(list.Targets) == 0 {
		if before > 0 || cursor != "" {
			_, _ = fmt.Fprintln(osStdout, "No more rollback targets.")
		} else {
			_, _ = fmt.Fprintln(osStdout, "No previous production releases.")
		}
	}
	for _, t := range list.Targets {
		health := t.Health
		if t.ObservedAt != nil {
			health += fmt.Sprintf(" via %s at %s", t.Source, t.ObservedAt.UTC().Format(time.RFC3339))
		}
		if t.DeploymentID == list.LastHealthyDeploymentID {
			health += " (last healthy)"
		}
		readiness := "ready"
		if !t.Ready {
			readiness = "blocked [" + t.BlockerCode + "] " + t.Blocker
		}
		_, _ = fmt.Fprintf(osStdout, "v%d  %s  %s\n  %s, %d layer bytes\n", t.Revision, t.DeploymentID, readiness, health, t.LayerBytes)
		if t.AutomaticUntil != nil {
			_, _ = fmt.Fprintf(osStdout, "  Automatic protection until %s\n", t.AutomaticUntil.UTC().Format(time.RFC3339))
		}
		if t.UndoUntil != nil {
			_, _ = fmt.Fprintln(osStdout, "  Undo protection until", t.UndoUntil.UTC().Format(time.RFC3339))
		}
		if t.ManualUntil != nil {
			_, _ = fmt.Fprintf(osStdout, "  Manual protection until %s\n", t.ManualUntil.UTC().Format(time.RFC3339))
		}
		for _, warning := range t.Warnings {
			_, _ = fmt.Fprintln(osStdout, " ", warning.Message)
		}
	}
	if list.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "More targets: gregale release rollback target list %s --cursor %s\n", slug, list.NextCursor)
	} else if list.NextBeforeRevision != 0 {
		_, _ = fmt.Fprintf(osStdout, "More targets: gregale release rollback target list %s --before-revision %d\n", slug, list.NextBeforeRevision)
	}
	return 0
}

// Resolve exactly one observed deployment. Never walk backwards past a blocker.
func lastHealthyPair(ctx context.Context, client *api.Client, slug, appID, expected string) (string, string, error) {
	list, err := client.AppRollbackTargets(ctx, slug)
	if err != nil {
		return "", "", err
	}
	if list.AppID == "" || appID != "" && list.AppID != appID {
		return "", "", errors.New("server did not confirm the requested app")
	}
	if list.LastHealthyDeploymentID == "" {
		return "", "", errors.New("no previous production revision has fresh verified health. Inspect gregale release rollback target list " + slug)
	}
	target, e1 := uuid.Parse(list.LastHealthyDeploymentID)
	current, e2 := uuid.Parse(list.CurrentDeploymentID)
	if e1 != nil || e2 != nil || target == uuid.Nil || current == uuid.Nil || target == current {
		return "", "", errors.New("invalid last healthy deployment pair")
	}
	if expected != "" && !matchesRollbackRef(api.DeploymentResponse{ID: list.CurrentDeploymentID, Revision: list.CurrentRevision}, expected) {
		return "", "", fmt.Errorf("expected %s to serve production, found v%d (%s)", expected, list.CurrentRevision, current)
	}
	for _, t := range list.Targets {
		if t.DeploymentID != list.LastHealthyDeploymentID {
			continue
		}
		if t.Health != "healthy" || t.Source == "" || t.ObservedAt == nil || t.ObservedAt.IsZero() || t.AutomaticUntil == nil || !t.AutomaticUntil.After(time.Now()) {
			return "", "", errors.New("last healthy revision lacks fresh verified production evidence")
		}
		if !t.Ready || t.BlockerCode != "" {
			return "", "", fmt.Errorf("last healthy revision v%d is blocked [%s] %s", t.Revision, t.BlockerCode, t.Blocker)
		}
		return target.String(), current.String(), nil
	}
	return "", "", errors.New("last healthy revision is missing from the rollback targets")
}
