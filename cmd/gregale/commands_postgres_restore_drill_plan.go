package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreDrillPlan(args []string) int {
	fs := newFlagSet("postgres restore-drill-plan", flag.ContinueOnError)
	point := fs.String("point-in-time", "", "optional restore point in RFC3339")
	table := fs.String("expect-table", "", "table the future drill should check")
	if err := fs.Parse(normalizePostgresArgs(args)); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale postgres drill plan DATABASE [--point-in-time RFC3339] [--expect-table SCHEMA.TABLE]", "postgres")
		return 1
	}
	request, err := api.ParseManagedPostgresRestoreDrillPlanRequest(*point, *table)
	if err != nil {
		return printErr("Invalid restore drill inputs", err)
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
	plan, err := client.PlanManagedPostgresRestoreDrill(ctx, org, id, request)
	if err != nil {
		return printErr("Could not plan restore drill", err)
	}
	if len(plan.CommandArgs) != 0 {
		plan.CommandArgs = devSetupProfileArgs(plan.CommandArgs)
	}
	if len(plan.VerificationCommandArgs) != 0 {
		plan.VerificationCommandArgs = devSetupProfileArgs(plan.VerificationCommandArgs)
	}
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	renderPostgresRestoreDrillPlan(osStdout, fs.Arg(0), plan)
	return 0
}

func renderPostgresRestoreDrillPlan(w io.Writer, database string, plan api.ManagedPostgresRestoreDrillPlan) {
	_, _ = fmt.Fprintf(w, "Restore drill plan for %s — %s (%s)\n", database, plan.Status, plan.Code)
	_, _ = fmt.Fprintf(w, "  %s\n", plan.Detail)
	if readiness := plan.RestoreReadiness; readiness != nil && readiness.Range != nil {
		_, _ = fmt.Fprintf(w, "  Reported restore bounds %s to %s\n", readiness.Range.Earliest, readiness.Range.Latest)
	}
	if plan.PointInTime != nil {
		_, _ = fmt.Fprintf(w, "  Restore point %s\n", plan.PointInTime.Format(time.RFC3339Nano))
	}
	if capacity := plan.BranchCapacity; capacity != nil {
		_, _ = fmt.Fprintf(w, "  Short-lived branches %d of %d in use, %d available\n", capacity.Used, capacity.Limit, capacity.Available)
	}
	_, _ = fmt.Fprintf(w, "  A drill uses one short-lived branch slot with a %s expiry and standard branch usage billing.\n", time.Duration(plan.CopyTTLSeconds)*time.Second)
	switch {
	case len(plan.CommandArgs) != 0:
		_, _ = fmt.Fprintf(w, "  Start the drill with %s\n", devSetupShellCommand(plan.CommandArgs))
	case len(plan.VerificationCommandArgs) != 0:
		_, _ = fmt.Fprintf(w, "  Run a drill to verify this policy-based point with %s\n", devSetupShellCommand(plan.VerificationCommandArgs))
	default:
		_, _ = fmt.Fprintf(w, "  Next action %s\n", plan.NextAction)
	}
}
