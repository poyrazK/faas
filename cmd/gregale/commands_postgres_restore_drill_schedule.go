package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreDrillSchedule(args []string) int {
	const command = "postgres restore-drill-schedule"
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" <set|status|disable> DATABASE", "postgres")
		return 1
	}
	fs := newFlagSet(command+" "+args[0], flag.ContinueOnError)
	var req api.SetManagedPostgresRestoreDrillScheduleRequest
	var every, table *string
	switch args[0] {
	case "set":
		every = fs.String("every", "", "cadence from 1h to 30d")
		table = fs.String("expect-table", "", "optional schema.table to check")
	case "status", "disable":
	default:
		PrintUsage(os.Stderr, "usage: gregale "+command+" <set|status|disable> DATABASE", "postgres")
		return 1
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale "+command+" "+args[0]+" DATABASE", "postgres")
		return 1
	}
	if args[0] == "set" {
		cadence, err := api.ParseManagedPostgresRestoreDrillMaxAge(*every)
		if err != nil || cadence%time.Second != 0 ||
			cadence < api.ManagedPostgresRestoreDrillScheduleMinSeconds*time.Second ||
			cadence > api.ManagedPostgresRestoreDrillScheduleMaxSeconds*time.Second {
			_, _ = fmt.Fprintln(os.Stderr, "--every must be a whole-second duration from 1h to 30d")
			return 1
		}
		if !api.ValidManagedPostgresRestoreDrillTable(*table) {
			_, _ = fmt.Fprintln(os.Stderr, "--expect-table must be an unquoted schema.table name")
			return 1
		}
		req = api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: int(cadence / time.Second), ExpectTable: *table}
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
	var schedule api.ManagedPostgresRestoreDrillSchedule
	switch args[0] {
	case "set":
		schedule, err = client.SetManagedPostgresRestoreDrillSchedule(ctx, org, id, req)
	case "disable":
		schedule, err = client.DisableManagedPostgresRestoreDrillSchedule(ctx, org, id)
	case "status":
		schedule, err = client.GetManagedPostgresRestoreDrillSchedule(ctx, org, id)
	}
	if err != nil {
		return printErr("Could not "+args[0]+" restore drill schedule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(schedule))
	}
	printPostgresRestoreDrillSchedule(schedule)
	return 0
}

func printPostgresRestoreDrillSchedule(schedule api.ManagedPostgresRestoreDrillSchedule) {
	_, _ = fmt.Fprintf(osStdout, "Restore drill schedule for %s: %s (%s)\n", schedule.SourceDatabaseID, schedule.Status, schedule.Code)
	if schedule.Enabled {
		_, _ = fmt.Fprintf(osStdout, "  Cadence: %s\n  Next due: %s\n  Billing: standard branch usage\n",
			time.Duration(schedule.EverySeconds)*time.Second, schedule.NextDueAt.Format(time.RFC3339))
	}
	if schedule.ExpectTable != "" {
		_, _ = fmt.Fprintf(osStdout, "  Expected table: %s\n", schedule.ExpectTable)
	}
	if schedule.RetryAt != nil {
		_, _ = fmt.Fprintf(osStdout, "  Retry after: %s\n", schedule.RetryAt.Format(time.RFC3339))
	}
	if schedule.LastRunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Latest scheduled run: %s\n", schedule.LastRunID)
	}
	if schedule.LastSuccess != nil {
		_, _ = fmt.Fprintf(osStdout, "  Latest passing check: %s (%s)\n",
			schedule.LastSuccess.CheckedAt.Format(time.RFC3339), schedule.LastSuccess.RunID)
	}
	_, _ = fmt.Fprintf(osStdout, "  Next action: %s\n", schedule.NextAction)
}
