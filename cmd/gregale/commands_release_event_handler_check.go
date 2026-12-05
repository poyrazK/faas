package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdReleaseEventHandlerCheck(args []string) int {
	const usage = "usage: gregale release event check {start|status} <id|vN> [--app SLUG]"
	if len(args) == 0 || args[0] != "start" && args[0] != "status" {
		PrintUsage(os.Stderr, usage, "deployment")
		return 1
	}
	fs := newFlagSet("release event check "+args[0], flag.ContinueOnError)
	app := fs.String("app", "", "app slug for release revisions")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, usage, "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	check := client.GetReleaseEventHandlerCheck
	if args[0] == "start" {
		check = client.StartReleaseEventHandlerCheck
	}
	report, err := check(ctx, id)
	if err != nil {
		return printErr("Could not "+args[0]+" the release event handler check", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	for _, line := range releaseEventHandlerCheckLines(&report) {
		_, _ = fmt.Fprintln(osStdout, line)
	}
	return 0
}

func releaseEventHandlerCheckLines(report *api.ReleaseEventHandlerCheck) []string {
	if report == nil {
		return nil
	}
	state := report.Status
	if report.Code != "" {
		state += " (" + report.Code + ")"
	}
	lines := []string{"Event handler check " + state, "  Fixture revision " + report.FixturesSHA256}
	if report.ArtifactSHA256 != "" {
		lines = append(lines, "  Artifact fingerprint "+report.ArtifactSHA256)
	}
	if sub := report.Subscriber; sub != nil {
		lines = append(lines, "  Subscriber "+oneLine(sub.App)+" · "+sub.DeploymentID)
	}
	for _, fixture := range report.Fixtures {
		line := fmt.Sprintf("  %s · %s · %d attempts", oneLine(fixture.Name), fixture.Status, fixture.Attempts)
		if fixture.Acknowledged {
			line += " · acknowledged"
		}
		if fixture.Code != "" {
			line += " · " + fixture.Code
		}
		lines = append(lines, line)
		if event := fixture.EventAssertion; event != nil {
			lines = append(lines, fmt.Sprintf("    Expected event %s %s · %d accepted · %s",
				oneLine(event.Source), oneLine(event.Type), event.AcceptedCount, event.Status))
		}
		if delivery := fixture.Delivery; delivery != nil {
			line := fmt.Sprintf("    Subscriber %s · %s", delivery.Stage, delivery.Status)
			if delivery.InvocationID != "" {
				line += fmt.Sprintf(" · %d attempts · %s", delivery.Attempts, delivery.InvocationID)
			}
			if delivery.SubscriptionSHA256 != "" {
				line += " · subscription " + delivery.SubscriptionSHA256
			}
			if delivery.Acknowledged {
				line += " · acknowledged"
			}
			if delivery.Code != "" && delivery.Code != fixture.Code {
				line += " · " + delivery.Code
			}
			lines = append(lines, line)
		}
	}
	return lines
}
