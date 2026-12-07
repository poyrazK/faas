package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const rolloutsHistoryUsage = "usage: gregale rollouts history <slug> [--status verified|failed|aborted] [--attempt ID] [--before CURSOR] [--limit N]"

func cmdRolloutsHistory(args []string) int {
	if hasHelpFlag(args) {
		PrintUsage(osStdout, rolloutsHistoryUsage, "rollouts")
		return 0
	}
	fs := newFlagSet("rollouts history", flag.ContinueOnError)
	var options api.ProductionRolloutHistoryOptions
	fs.StringVar(&options.Status, "status", "", "verified, failed or aborted")
	fs.StringVar(&options.AttemptID, "attempt", "", "exact production promotion attempt ID")
	fs.StringVar(&options.Before, "before", "", "next_before cursor from the previous page")
	fs.IntVar(&options.Limit, "limit", api.ProductionRolloutHistoryDefaultLimit, "maximum number of results")
	slug := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		slug, args = args[0], args[1:]
	}
	if fs.Parse(args) != nil {
		return 1
	}
	if slug == "" && fs.NArg() == 1 {
		slug = fs.Arg(0)
	} else if fs.NArg() != 0 {
		slug = ""
	}
	if slug == "" {
		PrintUsage(os.Stderr, rolloutsHistoryUsage, "rollouts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Sign in to read rollout history", err)
	}
	out, err := client.ListProductionRolloutOutcomes(context.Background(), slug, options)
	if err != nil {
		return printErr("Read production rollout history", err)
	}
	if out.App != slug || out.Scope != api.DefaultEnvScope || out.AppID == "" {
		return printErr("Read production rollout history", errors.New("server returned a different app or scope"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printProductionRolloutHistory(out, options)
	return 0
}

func printProductionRolloutHistory(out api.ProductionRolloutHistory, options api.ProductionRolloutHistoryOptions) {
	_, _ = fmt.Fprintf(osStdout, "Production rollout history for %s\n", out.App)
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  No matching rollout outcomes.")
	}
	for _, row := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%s · %s · deployment %s\n", row.FinishedAt.UTC().Format(time.RFC3339), row.Status, row.DeploymentID)
		_, _ = fmt.Fprintf(osStdout, "  Promotion attempt %s · %s\n", row.PromotionAttemptID, row.AttemptPath)
		printProductionRolloutOutcomeEvidence(out.App, row.ProductionRolloutOutcome)
		if investigation := row.Investigation; investigation != nil {
			_, _ = fmt.Fprintf(osStdout, "  Investigation %s · %s\n", investigation.ID, investigation.Status)
			if baseline := investigation.LastPassing; baseline != nil {
				_, _ = fmt.Fprintf(osStdout, "  Last passing canary check · HTTP %d from %s\n", baseline.HTTPStatus, baseline.DeploymentID)
				_, _ = fmt.Fprintf(osStdout, "  Compare releases with gregale release diff %s --against %s\n",
					safetext.ShellSingleQuote(row.DeploymentID), safetext.ShellSingleQuote(baseline.DeploymentID))
			}
			if telemetry := investigation.Telemetry; telemetry != nil {
				if telemetry.DashboardPath != "" {
					_, _ = fmt.Fprintf(osStdout, "  Failed request · %d log lines and %d trace spans found · %s\n",
						telemetry.LogCount, telemetry.SpanCount, telemetry.DashboardPath)
				} else {
					_, _ = fmt.Fprintf(osStdout, "  Request telemetry · %s\n", strings.ReplaceAll(telemetry.Status, "_", " "))
				}
			}
		}
		if row.SavedPreviewRepairFailure() != nil {
			repair := previewrepro.ProductionRepair{App: out.App, PromotionAttemptID: row.PromotionAttemptID}
			_, _ = fmt.Fprintf(osStdout, "  Start repair · %s\n", configuredPreviewRepairCommand(repair.Handoff().StartRepairCommand))
			_, _ = fmt.Fprintf(osStdout, "  Resume draft · gregale release submit-fix --app %s --from-promotion %s --status\n",
				safetext.ShellSingleQuote(out.App), row.PromotionAttemptID)
		}
	}
	printCurrentProductionTraffic(out.CurrentTraffic)
	if out.NextBefore != "" {
		filter := ""
		if options.Status != "" {
			filter = " --status " + safetext.ShellSingleQuote(options.Status)
		}
		_, _ = fmt.Fprintf(osStdout, "Next page: gregale rollouts history %s%s --limit %d --before %s\n",
			safetext.ShellSingleQuote(out.App), filter, options.Limit, safetext.ShellSingleQuote(out.NextBefore))
	}
}
