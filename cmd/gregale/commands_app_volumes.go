package main

// `gregale app volume` (ADR-20261228093500): the named volumes an app reads,
// declared in gregale.yaml, and a deploy of the live source that reads the
// newest data.

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	appVolumesUsage        = "usage: gregale app volume <list|refresh> <app> [args]"
	appVolumesListUsage    = "usage: gregale app volume list <app>"
	appVolumesRefreshUsage = "usage: gregale app volume refresh <app> [--force] [--no-wait]"
)

func cmdAppVolumes(args []string) int {
	parent, _ := lookupCliCommand("app-volumes")
	if len(args) == 0 {
		PrintUsage(os.Stderr, appVolumesUsage, "app-volumes")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdAppVolumesList(args[1:])
	case "refresh":
		return cmdAppVolumesRefresh(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown app volume subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "app-volumes", parent, args[0])
}

func cmdAppVolumesList(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, appVolumesListUsage, "app-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AppVolumes(context.Background(), args[0])
	if err != nil {
		return printErr("Could not list the app's volumes", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Volumes))
	}
	if len(out.Volumes) == 0 {
		printEmptyResult("volumes", "", "add volumes: to gregale.yaml and deploy")
		return 0
	}
	for _, v := range out.Volumes {
		_, _ = fmt.Fprintf(osStdout, "%-32s %-24s %s\n", v.Name, v.MountPath, appVolumeStatus(v))
	}
	return 0
}

func appVolumeStatus(v api.AppVolume) string {
	switch {
	case v.Version != "":
		return "pinned to " + v.Version
	case v.DeployedVersion == "":
		return "not deployed yet"
	case v.LatestVersion != "" && v.LatestVersion != v.DeployedVersion:
		return "reads " + v.DeployedVersion + "; newer data: " + v.LatestVersion
	}
	return "reads the newest version, " + v.DeployedVersion
}

func cmdAppVolumesRefresh(args []string) int {
	flags, positional := splitArgsForFlags(args, "force", "no-wait")
	fs := newFlagSet("app volume refresh", flag.ContinueOnError)
	force := fs.Bool("force", false, "deploy again even when the app reads the newest versions")
	noWait := fs.Bool("no-wait", false, "return before the deployment is live")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, appVolumesRefreshUsage, "app-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.RefreshAppVolumes(context.Background(), positional[0], api.RefreshAppVolumesRequest{Force: *force})
	if err != nil {
		return printErr("Could not refresh the app's volumes", err)
	}
	live := true
	if out.Deployment != nil && !*noWait {
		ctx, cancel := context.WithTimeout(context.Background(), defaultDeployWaitTimeout)
		defer cancel()
		dep, done := waitForDeploymentRollout(ctx, client, *out.Deployment)
		live, out.Deployment = done && dep.Status == statusLive, &dep
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 || live {
			return code
		}
		return 1
	}
	switch {
	case out.UpToDate || out.Deployment == nil:
		PrintOK(osStdout, "%s already reads the newest version of its volumes", positional[0])
	case !live:
		_, _ = fmt.Fprintf(osStderr, "Deployment %s is %s, so %s still reads the earlier data. See: gregale logs %s --build\n", out.Deployment.ID, out.Deployment.Status, positional[0], positional[0])
		return 1
	case *noWait:
		PrintOK(osStdout, "Deploying %s with the newest version of its volumes (deployment %s)", positional[0], out.Deployment.ID)
	default:
		PrintOK(osStdout, "%s reads the newest version of its volumes (deployment %s)", positional[0], out.Deployment.ID)
	}
	return 0
}
