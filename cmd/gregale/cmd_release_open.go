package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdReleaseOpen(args []string) int {
	fs := newFlagSet("release open", flag.ContinueOnError)
	rebuild := fs.String("rebuild", "", "choose a saved rebuild")
	watch := fs.Bool("watch", false, "keep watching the selected release")
	timeout := fs.Duration("timeout", 10*time.Minute, "maximum watch duration")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release open URL [--rebuild ID] [--follow [--timeout DURATION]]", "release-open")
		return 1
	}
	if fs.NArg() != 1 || (*rebuild != "" && !api.ValidDeploymentResponseCheckID(*rebuild)) || (*watch && *timeout <= 0) {
		PrintUsage(os.Stderr, "usage: gregale release open URL [--rebuild ID] [--follow [--timeout DURATION]]", "release-open")
		return printErr("Invalid release link", errors.New("supply a GitHub pull request or Gregale release URL and, when prompted, --rebuild ID"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	link := fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	match, err := client.ResolveReleaseRebuild(ctx, link, *rebuild, nil)
	if err != nil {
		return printErr("Could not look up the release", err)
	}
	if match.Preview != nil {
		if !match.Preview.Valid() || *rebuild != "" {
			return printErr("Could not confirm the exact preview", deploymentrebuild.ErrIdentity)
		}
		cancel()
		return showOpenPreview(client, match, *watch, *timeout)
	}
	if len(match.Choices) != 1 || match.More {
		return printReleaseOpenChoices(deploymentrebuild.OpenLookup(match))
	}
	choice := match.Choices[0]
	current, err := deploymentrebuild.Read(ctx, client, choice.AppID, choice.OriginalDeploymentID, choice.RebuildID, client.BaseURL(), nil)
	if err != nil {
		return printErr("Could not open the saved rebuild", err)
	}
	if !deploymentrebuild.MatchesChoice(current, choice) {
		return printErr("Could not open the saved rebuild", deploymentrebuild.ErrIdentity)
	}
	if *watch {
		if !jsonOutput {
			printRebuildObservation(current)
		}
		return watchDeploymentRebuild(client, current.OriginalDeploymentID, current.ID, *timeout, &current)
	}
	if jsonOutput {
		return jsonOut(writeJSON(current))
	}
	printRebuildObservation(current)
	return 0
}

func showOpenPreview(client *api.Client, result api.ReleaseRebuildLookup, watch bool, timeout time.Duration) int {
	if watch && !result.Preview.Terminal() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		original := *result.Preview
		for !result.Preview.Terminal() {
			select {
			case <-ctx.Done():
				return printErr("Preview watch expired", ctx.Err())
			case <-ticker.C:
			}
			next, err := client.ResolveReleaseRebuild(ctx, result.SourceURL, "", nil)
			if err != nil {
				return printErr("Could not refresh the preview", err)
			}
			if next.Preview == nil || !next.Preview.Valid() || !original.Matches(*next.Preview) {
				return printErr("Could not confirm the exact preview", deploymentrebuild.ErrIdentity)
			}
			result = next
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(deploymentrebuild.OpenLookup(result))); code != 0 {
			return code
		}
	} else {
		printOpenPreview(result.Preview, result.SourceURL)
	}
	if watch && !result.Preview.Succeeded() {
		return 1
	}
	return 0
}

func printOpenPreview(p *api.ReleasePreview, link string) {
	status := p.Status
	if p.Status == "live" && p.Readiness != api.PreviewReadinessReady {
		status = "Waiting for readiness"
		switch p.Readiness {
		case api.PreviewReadinessFailed:
			status = "Readiness failed"
		case api.PreviewReadinessSuperseded:
			status = "Superseded"
		}
	}
	PrintProgress(osStdout, "Preview %s · PR #%d · %s", p.PreviewApp, p.PRNumber, status)
	PrintProgress(osStdout, "Deployment %s · commit %s", p.DeploymentID, p.CommitSHA)
	if p.PRHeadSHA != "" {
		PrintProgress(osStdout, "PR head %s · reused deployment", p.PRHeadSHA)
	}
	if p.BuildID != "" {
		PrintProgress(osStdout, "Build %s · %s", p.BuildID, p.BuildStatus)
	}
	if proof := p.Verification; proof != nil {
		if proof.CheckedPath != "" {
			PrintProgress(osStdout, "Recorded GET %s · HTTP %d", proof.CheckedPath, proof.HTTPStatus)
		} else {
			PrintProgress(osStdout, "Recorded GET · HTTP %d", proof.HTTPStatus)
		}
		if p.FailureRequest != nil {
			printPreviewTraceCommand(*p.FailureRequest)
		} else if !proof.Verified {
			PrintProgress(osStdout, "Request evidence unavailable.")
		}
	}
	if logs := p.BuildLogs; logs != nil {
		PrintProgress(osStdout, "Build log excerpt")
		for _, line := range logs.Lines {
			PrintProgress(osStdout, "  %s", line)
		}
	}
	PrintProgress(osStdout, "%s", link)
}

func printReleaseOpenChoices(result deploymentrebuild.OpenResult) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else if result.Status == "not_found" {
		PrintProgress(osStderr, "No accessible release matched this link.")
	} else {
		PrintProgress(osStderr, "Choose the rebuild to open.")
		for _, choice := range result.Choices {
			PrintProgress(osStderr, "%s · %s · %s · %s", choice.App, choice.CacheMode, choice.Status, choice.BuildStatus)
			PrintProgress(osStderr, "Build %s · rebuild %s", choice.BuildID, choice.RebuildID)
			PrintProgress(osStderr, "gregale release open %s --rebuild %s", safetext.ShellSingleQuote(result.SourceURL), choice.RebuildID)
		}
		if result.More {
			PrintProgress(osStderr, "More rebuilds match this link. Open an exact deployment link or pass its rebuild ID.")
		}
	}
	return 1
}
