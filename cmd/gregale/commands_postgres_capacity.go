package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresCapacityUsage = "usage: gregale postgres capacity plan DATABASE --extra-instances N --pool-max N [--app SLUG] [--scope SCOPE] [--json]"

func cmdPostgresCapacity(args []string) int {
	if len(args) == 0 || args[0] != "plan" {
		PrintUsage(os.Stderr, postgresCapacityUsage, "postgres")
		return 1
	}
	fs := newFlagSet("postgres capacity plan", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "exact app binding scope (defaults to the linked environment or default)")
	extra := fs.Int64("extra-instances", 0, "peak additional instances, including any extra rollout overlap")
	poolMax := fs.Int64("pool-max", 0, "maximum connections per additional instance")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	ref := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || ref == "" {
		PrintUsage(os.Stderr, postgresCapacityUsage, "postgres")
		return 1
	}
	scenario, err := postgresdiagnosis.NewCapacityScenario(*extra, *poolMax)
	if err != nil {
		return printErr("Invalid capacity scenario", err)
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) && !api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name an app by its slug"))
	}
	selectedScope, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select a scope", err)
	}
	selectedScope = postgresdiagnosis.Scope(selectedScope)
	if problem := api.ValidateScope(selectedScope); problem != nil {
		return printErr("Invalid scope", problem)
	}
	return runPostgresCapacityPlan(slug, selectedScope, ref, scenario)
}

func runPostgresCapacityPlan(slug, scope, ref string, scenario postgresdiagnosis.CapacityScenario) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, scope, ref)
	if err != nil {
		return printErr("Could not select the capacity target", err)
	}
	plan, err := postgresdiagnosis.ReadCapacityPlan(ctx, client, target, scenario)
	if err != nil {
		return printErr("Could not calculate PostgreSQL capacity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	renderPostgresCapacityPlan(osStdout, plan)
	return 0
}

func renderPostgresCapacityPlan(w io.Writer, plan postgresdiagnosis.CapacityPlan) {
	_, _ = fmt.Fprintf(w, "PostgreSQL capacity plan for %s, app %s, scope %s\n", plan.Database, plan.App, plan.Scope)
	_, _ = fmt.Fprintf(w, "  %s (%s) · %s\n", plan.Status, plan.Code, plan.Detail)
	_, _ = fmt.Fprintf(w, "  Additional connections: %d instances × %d per instance = %d\n", plan.ExtraInstances, plan.PoolMax, plan.AdditionalConnections)
	if plan.ProjectedConnections != nil {
		_, _ = fmt.Fprintf(w, "  Projected demand: %d existing + %d additional = %d connections\n", *plan.ConnectionBudget.ModeledPeakConnections, plan.AdditionalConnections, *plan.ProjectedConnections)
	}
	renderIncidentConnectionBudget(w, plan.ConnectionBudget, plan.NextAction)
	_, _ = fmt.Fprintf(w, "  Next action: %s\n", strings.ReplaceAll(plan.NextAction, "_", " "))
}
