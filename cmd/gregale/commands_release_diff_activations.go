package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func printReleaseDiffActivations(ctx context.Context, client *api.Client, id, after string, limit int) int {
	page, err := client.ListReleaseDiffActivations(ctx, id, after, limit)
	if err != nil {
		return printErr("Could not list project activations", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	_, _ = fmt.Fprintln(osStdout, strings.Join(releaseDiffActivationLines(page), "\n"))
	return 0
}

func releaseDiffActivationLines(page api.ReleaseDiffActivationPage) []string {
	if len(page.Items) == 0 {
		return []string{"No recorded project activations on this page."}
	}
	label := func(side api.ReleaseDiffActivationSide) string {
		if side.Revision > 0 {
			return fmt.Sprintf("v%d", side.Revision)
		}
		return side.DeploymentID
	}
	lines := []string{"Project activations for " + label(page.Target)}
	for _, item := range page.Items {
		prior := "No prior release"
		switch item.BaselineStatus {
		case api.ReleaseDiffActivationBaselineAvailable:
			if item.Baseline != nil {
				prior = label(*item.Baseline)
			}
		case api.ReleaseDiffActivationBaselineUnavailable:
			prior = "Baseline unavailable"
			if item.Baseline != nil {
				detail := strings.ToLower(prior)
				if item.BaselineRetained {
					detail = "retained comparison"
				}
				prior = label(*item.Baseline) + " (" + detail + ")"
			}
		case api.ReleaseDiffActivationBaselineSplit:
			prior = fmt.Sprintf("%d prior releases", len(item.ServingBefore))
		}
		kind := "Activation"
		if item.Reactivation {
			kind = "Reactivation"
		}
		lines = append(lines, fmt.Sprintf("%s · %s · %s · %s → %s",
			item.RecordedAt.Format(time.RFC3339Nano), item.Activation.Environment, kind, prior, label(page.Target)),
			fmt.Sprintf("  %s · project release %s", item.Activation.ID, item.Activation.ReleaseID))
	}
	if page.NextAfter != "" {
		lines = append(lines, "Next page --after "+page.NextAfter)
	}
	return lines
}
