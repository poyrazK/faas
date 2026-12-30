package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdProjectReleaseStart publishes a project's first production release set
// from its running deployments (ADR-20261223170000).
func cmdProjectReleaseStart(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes", "plan", "replace-production-values")
	fs := newFlagSet("projects-environments-release-sets-start", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "start without asking")
	planOnly := fs.Bool("plan", false, "show the plan and change nothing")
	replace := fs.Bool("replace-production-values", false, "replace production values that no deployment reads today")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || rejectUnexpectedFlagArgs(fs) || !api.ValidProjectSlug(positional[0]) {
		PrintUsage(os.Stderr, "usage: gregale environment release-sets start <project> [--plan] [--replace-production-values] [--yes]", "projects environments")
		return 1
	}
	project := positional[0]
	if !*planOnly {
		if code := requireConfirmationFlag(*yes, "--yes", "the release start"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	plan, err := client.PlanProjectReleaseStart(ctx, project, *replace)
	if err != nil {
		return printErr("Could not plan the release", err)
	}
	if *planOnly && jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	if !jsonOutput {
		renderProjectReleaseStart(osStdout, plan)
	}
	if !plan.Ready {
		return printErr("Release cannot start", errors.New(projectReleaseStartBlockers(plan)))
	}
	if *planOnly {
		return 0
	}
	if !*yes {
		if code := confirmYesNo("Start releases for "+project+"? A project cannot go back to separate production deployments.", "--yes", "the release start"); code != 0 {
			return code
		}
	}
	started, err := client.StartProjectRelease(ctx, project, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash, ReplaceProductionValues: *replace})
	if err != nil {
		return printErr("Could not start the release", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(started))
	}
	_, _ = fmt.Fprintf(osStdout, "\nRelease %s serves production with %d apps.\nDeploy the next one with: gregale deploy --project --project-slug %s --atomic\n",
		started.Release.ID, len(started.Release.Members), project)
	return 0
}

func projectReleaseStartBlockers(plan api.ProjectReleaseStartPlan) string {
	lines := make([]string, 0, len(plan.Blockers))
	for _, b := range plan.Blockers {
		if b.App != "" {
			lines = append(lines, b.App+": "+b.Message)
		} else {
			lines = append(lines, b.Message)
		}
	}
	return strings.Join(lines, "; ")
}

func renderProjectReleaseStart(w io.Writer, plan api.ProjectReleaseStartPlan) {
	_, _ = fmt.Fprintf(w, "First production release of %s\n", plan.ProjectSlug)
	var unchecked []string
	for _, app := range plan.Apps {
		deployment := app.DeploymentID
		if deployment == "" {
			deployment = "no single running deployment"
		}
		_, _ = fmt.Fprintf(w, "\n  %s  (%s)\n", app.App, deployment)
		for _, line := range []struct {
			label string
			keys  []string
		}{{"copy variables", app.Variables}, {"copy secrets", app.Secrets}, {"new login on the same database", app.PostgresBindings}, {"new key on the same bucket", app.BucketBindings}, {"secret syncs that move to production", app.SecretSyncs}, {"replace variables", app.ReplacedVariables}, {"replace secrets", app.ReplacedSecrets}} {
			if len(line.keys) > 0 {
				_, _ = fmt.Fprintf(w, "    %s: %s\n", line.label, strings.Join(line.keys, ", "))
			}
		}
		if !app.Checked {
			unchecked = append(unchecked, app.App)
		}
	}
	_, _ = fmt.Fprintln(w, "\nEach app gets a copy of its running deployment, without a build. Traffic moves to all copies at once, after they answer a request.")
	if len(unchecked) > 0 {
		_, _ = fmt.Fprintf(w, "Not checked before the switch (workers and internal services): %s\n", strings.Join(unchecked, ", "))
	}
	_, _ = fmt.Fprintln(w, "After it, a variable or secret saved without --env goes to production.")
}
