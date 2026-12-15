package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresPromotionTimeline(args []string) int {
	fs := newFlagSet("postgres promotion-capture timeline", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	scope := fs.String("scope", "", "named destination environment")
	byBinding := fs.Bool("by-binding", false, "group retained query errors by binding")
	saved := fs.Bool("saved", false, "read the timeline saved at capture time")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	id, err := uuid.Parse(fs.Arg(0))
	if fs.NArg() != 1 || err != nil || id == uuid.Nil || !api.ValidProjectSlug(*project) || !api.ValidProjectEnvironmentSlug(*scope) {
		return printErr("Invalid PostgreSQL timeline target", api.ErrValidation("provide an exact promotion UUID, --project, and a named --scope"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	read := client.GetPostgresPromotionTimeline
	if *byBinding {
		read = client.GetPostgresPromotionTimelineByBinding
	}
	var report api.PostgresPromotionTimeline
	if *saved {
		report, err = client.GetSavedPostgresPromotionTimeline(ctx, *project, *scope, id.String(), *byBinding)
	} else {
		report, err = read(ctx, *project, *scope, id.String())
	}
	if err != nil {
		return printErr("PostgreSQL promotion timeline", err)
	}
	if report.PromotionID != id.String() || report.Project != *project || report.Environment != *scope {
		return printErr("PostgreSQL promotion timeline", fmt.Errorf("timeline response did not match the requested promotion"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printPostgresPromotionTimeline(report)
	if breakdown := report.Sources.QueryErrors.ByBinding; breakdown != nil {
		printPostgresPromotionTimelineBindings(breakdown, client.ProjectOrganization())
	}
	return 0
}

func printPostgresPromotionTimelineBindings(breakdown *api.PostgresPromotionTimelineBindingBreakdown, org string) {
	_, _ = fmt.Fprintln(osStdout, "Retained SQLSTATE counts by binding (40P01 / 55P03 / 57014)")
	if len(breakdown.Groups) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  No retained matching errors in the available windows.")
		return
	}
	table := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "BINDING\tBEFORE\tAFTER")
	for _, group := range breakdown.Groups {
		label := group.BindingID
		switch {
		case group.Kind == api.PostgresUnattributedBinding:
			label = "unattributed"
		case group.App != "":
			label = group.App + " (" + label + ")"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\n", label, promotionTimelineBindingCounts(group.Before), promotionTimelineBindingCounts(group.After))
	}
	_ = table.Flush()
	for _, group := range breakdown.Groups {
		phase, window := "after", group.After
		if window == nil || window.FollowUp == nil {
			phase, window = "before", group.Before
		}
		if window == nil || window.FollowUp == nil {
			continue
		}
		followUp := window.FollowUp
		args := []string{"gregale"}
		if org != "" {
			args = append(args, "--org", org)
		}
		args = append(args, "postgres", "errors", followUp.DatabaseID, "--binding", followUp.Binding,
			"--from", followUp.From.Format(time.RFC3339Nano), "--until", followUp.Until.Format(time.RFC3339Nano))
		_, _ = fmt.Fprintf(osStdout, "  Inspect %s window  %s\n", phase, devSetupShellCommand(args))
	}
}

func promotionTimelineBindingCounts(window *api.PostgresPromotionTimelineBindingWindow) string {
	if window == nil {
		return "unavailable"
	}
	counts := window.Counts
	return fmt.Sprintf("%d / %d / %d", counts.Deadlock, counts.LockNotAvailable, counts.QueryCanceled)
}

func printPostgresPromotionTimeline(report api.PostgresPromotionTimeline) {
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL promotion timeline for %s/%s (%s)\n", report.Project, report.Environment, report.PromotionID)
	if snapshot := report.Snapshot; snapshot != nil {
		_, _ = fmt.Fprintf(osStdout, "  Snapshot %s (%s)\n", snapshot.Status, snapshot.Code)
		if snapshot.SavedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  Saved at %s\n", snapshot.SavedAt.Format(time.RFC3339))
		}
		if snapshot.ExpiresAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  Expires at %s\n", snapshot.ExpiresAt.Format(time.RFC3339))
		}
	}
	if report.DatabaseID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Database %s (database-wide evidence)\n", report.DatabaseID)
	}
	if report.TargetReleaseID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Target release %s\n", report.TargetReleaseID)
	}
	for _, item := range []struct {
		label  string
		window *api.PostgresPromotionTimelineWindow
	}{{"Before", report.Before}, {"After", report.After}} {
		if item.window == nil {
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "  %s %s to %s", item.label, item.window.Start.Format(time.RFC3339), item.window.End.Format(time.RFC3339))
		if item.window.CoveragePercent != nil {
			_, _ = fmt.Fprintf(osStdout, " (%.1f%% sample coverage)", *item.window.CoveragePercent)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	for _, item := range []struct {
		label  string
		source api.PostgresPromotionTimelineSource
	}{
		{"Promotion", report.Sources.Promotion},
		{"Comparison", report.Sources.Comparison},
		{"Compute activity", report.Sources.ComputeActivity},
		{"Before SQLSTATE counts", report.Sources.QueryErrors.Before.PostgresPromotionTimelineSource},
		{"After SQLSTATE counts", report.Sources.QueryErrors.After.PostgresPromotionTimelineSource},
	} {
		_, _ = fmt.Fprintf(osStdout, "  %s %s (%s)", item.label, item.source.Status, item.source.Code)
		if item.source.From != nil && item.source.Until != nil {
			_, _ = fmt.Fprintf(osStdout, "  %s to %s", item.source.From.Format(time.RFC3339), item.source.Until.Format(time.RFC3339))
		}
		if item.source.RetryAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  retry after %s", item.source.RetryAt.Format(time.RFC3339))
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	for _, item := range []struct {
		label  string
		counts *api.PostgresPromotionTimelineSQLStateCounts
	}{{"Before", report.Sources.QueryErrors.Before.Counts}, {"After", report.Sources.QueryErrors.After.Counts}} {
		if item.counts != nil {
			_, _ = fmt.Fprintf(osStdout, "  %s retained errors  40P01 %d, 55P03 %d, 57014 %d\n", item.label,
				item.counts.Deadlock, item.counts.LockNotAvailable, item.counts.QueryCanceled)
		}
	}
	if len(report.Events) == 0 {
		return
	}
	table := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "TIME\tPHASE\tSOURCE\tEVENT")
	for _, event := range report.Events {
		name := strings.ReplaceAll(event.Kind, "_", " ")
		if event.LikelyCause != "" {
			name += " (likely cause " + event.LikelyCause + ")"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", event.At.Format(time.RFC3339Nano), event.Phase, event.Source, name)
	}
	_ = table.Flush()
}
