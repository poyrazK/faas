package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresRehearsalCheck(args []string) int {
	const usage = "usage: gregale postgres rehearsal check DATABASE [--app SLUG] [--env SCOPE] --max-age DURATION [--json]"
	fs := newFlagSet("postgres rehearsal check", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "binding environment scope (defaults to the linked environment or default)")
	maxAgeArg := fs.String("max-age", "", "maximum age of the successful HTTP check")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" || *maxAgeArg == "" {
		PrintUsage(osStderr, usage, "postgres")
		return 1
	}
	database := strings.TrimSpace(fs.Arg(0))
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAgeArg)
	if err != nil {
		return printErr("Invalid rehearsal age limit", err)
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) || api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name a parent app by slug"))
	}
	environment, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select an environment", err)
	}
	environment = postgresdiagnosis.Scope(environment)
	if environment != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(environment) {
		return printErr("Invalid scope", api.ErrValidation("select the default scope or a named project environment"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, environment, database)
	if err != nil {
		return printErr("Could not select the rehearsal target", err)
	}
	check, err := client.GetPostgresAppRehearsalCheck(ctx, target.App, target.Scope, target.DatabaseID, maxAge)
	if err != nil {
		return printErr("Could not check app rehearsal freshness", err)
	}
	if check.AppID != target.AppID || (environment != api.DefaultEnvScope && check.ProjectID != target.ProjectID) {
		return printErr("Could not verify the rehearsal check", api.ErrValidation("the selected app or project changed"))
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(check)); code != 0 {
			return code
		}
	} else {
		renderPostgresRehearsalCheck(osStdout, database, check)
	}
	if !check.Passed {
		return 1
	}
	return 0
}

func renderPostgresRehearsalCheck(w io.Writer, database string, check api.PostgresAppRehearsalCheck) {
	_, _ = fmt.Fprintf(w, "App recovery rehearsal check for %s (%s), database %s — %s (%s)\n", check.App, check.Scope, database, check.Status, check.Code)
	_, _ = fmt.Fprintf(w, "  %s\n", check.Detail)
	if run := check.LatestAttempt; run != nil {
		_, _ = fmt.Fprintf(w, "  Latest attempt %s — %s, cleanup %s\n", run.ID, run.Status, run.Cleanup)
		if check.EvidenceAgeSeconds != nil && run.FinishedAt != nil {
			_, _ = fmt.Fprintf(w, "  HTTP check age %s\n", check.EvaluatedAt.Sub(*run.FinishedAt).Round(time.Second))
		}
	}
	if run := check.LastSuccess; run != nil && (check.LatestAttempt == nil || run.ID != check.LatestAttempt.ID) {
		_, _ = fmt.Fprintf(w, "  Last successful rehearsal %s\n", run.ID)
	}
	if check.NextAction != "none" {
		_, _ = fmt.Fprintf(w, "  Next action %s\n", check.NextAction)
	}
}
