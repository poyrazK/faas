package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// runInsightDeployComparison compares a saved funnel around one of an app's
// deploys (ADR-20261225220000), by default the latest.
func runInsightDeployComparison(ctx context.Context, client *Client, project, environment, key string, f *savedInsightFlags) int {
	list, err := client.ListProjectDeploymentTrafficChanges(ctx, project, environment, *f.app, *f.deployment)
	if err != nil {
		return printErr("Deploy comparison failed", err)
	}
	if len(list.Changes) == 0 {
		what := "app " + *f.app
		if *f.deployment != "" {
			what = "deployment " + *f.deployment + " of " + what
		}
		printCommandValidation(os.Stderr, "gregale %s: no deploy to compare around for %s in %s. A deploy counts once it replaced another version with all the traffic, within the plan's event history\n",
			cliTreeSpellPath("insights saved compare"), what, environment)
		return 1
	}
	change := list.Changes[0]
	query := url.Values{}
	if *f.segmentProperty != "" {
		query.Set("segment_property", *f.segmentProperty)
	}
	out, pending, err := client.CompareProjectFunnelDeployment(ctx, project, environment, key, change.ID, query)
	if err != nil {
		return printErr("Deploy comparison failed", err)
	}
	if pending != nil {
		if *f.keep {
			printCommandValidation(os.Stderr, "gregale %s: nothing to save yet; the first full day after this deploy is ready at %s\n",
				cliTreeSpellPath("insights saved compare"), pending.ReadyAt.UTC().Format(time.RFC3339))
			return 1
		}
		return insightsOut(pending, nil, func() {
			_, _ = fmt.Fprintf(osStdout, "Too early to compare %s: the first full day after it is ready at %s\n",
				deployLabel(change), pending.ReadyAt.UTC().Format(time.RFC3339))
		})
	}
	if !*f.keep {
		return insightsOut(out, nil, func() { printDeployComparison(*out) })
	}
	review, err := client.SaveProjectFunnelDeploymentComparison(ctx, project, environment, key, change.ID, api.SaveFunnelReleaseComparisonRequest{SaveToken: out.SaveToken})
	if err != nil {
		return printErr("Save deploy comparison failed", err)
	}
	return insightsOut(review, nil, func() {
		printDeployComparison(*out)
		_, _ = fmt.Fprintf(osStdout, "Saved to Release reviews as %s\n", review.ID)
	})
}

func deployLabel(c api.DeploymentTrafficChange) string {
	if c.Revision == 0 {
		return c.App + " deployment " + c.DeploymentID
	}
	return fmt.Sprintf("%s revision %d", c.App, c.Revision)
}

func printDeployComparison(out api.FunnelDeploymentComparisonPreview) {
	before, after := out.Comparison.Previous, out.Comparison.Current
	_, _ = fmt.Fprintf(osStdout, "%s, all traffic from %s\n", deployLabel(out.Change), out.Change.StartedAt.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(osStdout, "Before: %s to %s. After: %s to %s. Conversion window %s.\n",
		before.From.UTC().Format(time.RFC3339), before.Until.UTC().Format(time.RFC3339),
		after.From.UTC().Format(time.RFC3339), after.Until.UTC().Format(time.RFC3339), after.Window)
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "STEP\tBEFORE\tAFTER\tBEFORE RATE\tAFTER RATE\tCHANGE")
	for i, step := range after.Steps {
		if i >= len(before.Steps) {
			break
		}
		prior := before.Steps[i]
		change := "-"
		if before.Steps[0].Units > 0 && after.Steps[0].Units > 0 {
			change = fmt.Sprintf("%+.1f pp", 100*(step.ConversionFromFirst-prior.ConversionFromFirst))
		}
		_, _ = fmt.Fprintf(tw, "%d. %s\t%d\t%d\t%.1f%%\t%.1f%%\t%s\n", i+1, step.Event, prior.Units, step.Units,
			100*prior.ConversionFromFirst, 100*step.ConversionFromFirst, change)
	}
	_ = tw.Flush()
	if segments := out.Comparison.Segments; segments != nil && len(segments.Rows) > 0 {
		_, _ = fmt.Fprintf(osStdout, "The breakdown by %s is in the --json output.\n", segments.Property)
	}
	for _, other := range out.OverlappingChanges {
		_, _ = fmt.Fprintf(osStdout, "Also deployed in this period: %s at %s\n", deployLabel(other), other.StartedAt.UTC().Format(time.RFC3339))
	}
	if release := out.OverlappingRelease; release != nil {
		_, _ = fmt.Fprintf(osStdout, "Also released in this period: project release %s at %s\n", release.ReleaseID, release.RecordedAt.UTC().Format(time.RFC3339))
	}
}
