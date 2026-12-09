package main

import (
	"context"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewPostgresPromotionAlert(project, scope string, opts api.PostgresPromotionQueryAlertPreviewOptions) int {
	if problem := opts.Validate(); problem != nil {
		return printErr("Invalid regression threshold preview", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	report, err := client.PreviewPostgresPromotionQueryAlert(ctx, project, scope, opts)
	if err != nil {
		return printErr("PostgreSQL regression threshold preview", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	renderPostgresPromotionAlertPreview(report, client.ProjectOrganization(), project, scope)
	return 0
}

func renderPostgresPromotionAlertPreview(report api.PostgresPromotionQueryAlertPreview, org, project, scope string) {
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL regression threshold preview for %s/%s\n", project, scope)
	_, _ = fmt.Fprintf(osStdout, "Database %s via binding %s\n", report.DatabaseID, report.BindingID)
	_, _ = fmt.Fprintf(osStdout, "Promotion window %s to %s\n", report.From.Format(time.RFC3339), report.Until.Format(time.RFC3339))
	_, _ = fmt.Fprintf(osStdout, "Baseline (%s)  %d%% slower and %d added ms/min\n",
		report.BaselineSource, report.Baseline.MinLatencyIncreasePercent, report.Baseline.MinAddedExecutionMSPerMinute)
	_, _ = fmt.Fprintf(osStdout, "Proposed  %d%% slower and %d added ms/min\n",
		report.Proposed.MinLatencyIncreasePercent, report.Proposed.MinAddedExecutionMSPerMinute)
	counts := report.Counts
	_, _ = fmt.Fprintf(osStdout, "Evaluated %d comparisons, %d comparable, %d with insufficient evidence\n",
		counts.Evaluated, counts.Comparable, counts.InsufficientEvidence)
	_, _ = fmt.Fprintf(osStdout, "Eligible under baseline %d, under proposal %d, newly eligible %d, no longer eligible %d\n",
		counts.BaselineEligible, counts.ProposedEligible, counts.NewlyEligible, counts.NoLongerEligible)
	if report.Truncated {
		_, _ = fmt.Fprintln(osStdout, "Only the newest 100 comparisons fit this preview. Use --since to narrow the window.")
	}
	if len(report.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "This window has no retained completed comparisons for the selected binding.")
		return
	}
	table := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "PROMOTION\tCOMPLETED\tBASELINE\tPROPOSED\tCHANGE")
	for _, item := range report.Items {
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", item.PromotionID, item.CompletedAt.Format(time.RFC3339),
			item.BaselineVerdict, item.ProposedVerdict, item.Change)
	}
	_ = table.Flush()
	if counts.NewlyEligible+counts.NoLongerEligible > 0 {
		_, _ = fmt.Fprintln(osStdout, "Inspect changed promotions")
		for _, item := range report.Items {
			if item.Change == "newly_eligible" || item.Change == "no_longer_eligible" {
				args := []string{"gregale"}
				if org != "" {
					args = append(args, "--org", org)
				}
				args = append(args, "environment", "status", project, item.PromotionID, "--to", scope)
				_, _ = fmt.Fprintf(osStdout, "  %s\n", devSetupShellCommand(args))
			}
		}
	}
}
