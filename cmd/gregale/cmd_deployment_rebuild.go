package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

func cmdDeploymentRebuild(args []string) int {
	fs := newFlagSet("release rebuild", flag.ContinueOnError)
	cacheMode := fs.String("cache", "", "reuse or bypass the build cache")
	id := fs.String("rebuild", "", "review or receipt ID")
	apply := fs.Bool("apply", false, "apply the saved rebuild review")
	watch := fs.Bool("watch", false, "follow the exact build and its staged checks")
	timeout := fs.Duration("timeout", 10*time.Minute, "maximum watch duration")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release rebuild DEPLOYMENT [--cache reuse|bypass | --rebuild ID [--apply] [--watch [--timeout DURATION]]]", "release-rebuild")
		return 1
	}
	deployment := fs.Arg(0)
	if *watch && (*id == "" || *timeout <= 0) {
		return printErr("Invalid rebuild watch", errors.New("--watch requires --rebuild ID and a positive timeout"))
	}
	if fs.NArg() != 1 || !api.ValidDeploymentResponseCheckID(deployment) ||
		(*id == "" && (*apply || *cacheMode != "" && !api.ValidDeploymentRebuildCache(*cacheMode))) ||
		(*id != "" && (*cacheMode != "" || !api.ValidDeploymentResponseCheckID(*id))) {
		PrintUsage(os.Stderr, "usage: gregale release rebuild DEPLOYMENT (--cache reuse|bypass | --rebuild ID [--apply] [--watch [--timeout DURATION]])", "release-rebuild")
		return printErr("Invalid deployment rebuild", errors.New("supply the deployment ID and either --cache reuse|bypass or --rebuild ID [--apply]"))
	}
	if *cacheMode == "" {
		*cacheMode = api.DeploymentRebuildCacheReuse
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *watch && !*apply {
		return watchDeploymentRebuild(client, deployment, *id, *timeout, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	var out api.DeploymentRebuild
	switch {
	case *apply:
		out, err = deploymentrebuild.Apply(ctx, client, deployment, *id)
	case *id != "":
		out, err = client.GetDeploymentRebuild(ctx, deployment, *id)
	default:
		out, err = client.PlanDeploymentRebuild(ctx, deployment, *cacheMode)
	}
	if err != nil {
		return printErr("Could not review or resume the deployment rebuild", err)
	}
	if *watch {
		previous := &deploymentrebuild.Watch{DeploymentRebuild: out}
		return watchDeploymentRebuild(client, deployment, *id, *timeout, previous)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintProgress(osStdout, "Rebuild %s · %s", out.ID, strings.ReplaceAll(out.Status, "_", " "))
	root := out.SourceRoot
	if root == "" {
		root = "."
	}
	PrintProgress(osStdout, "%s · %s · build root %s", out.Repository, out.CommitSHA, root)
	PrintProgress(osStdout, "Build cache %s · stage at 0%% traffic · GET %s · policy revision %d", out.CacheMode, out.ProbePath, out.PolicyRevision)
	for _, check := range out.RequiredChecks {
		PrintProgress(osStdout, "Required job: %s", check)
	}
	if out.BrowserCheckSpec != "" {
		PrintProgress(osStdout, "Required browser check: %s", out.BrowserCheckSpec)
	}
	if out.DeploymentID != "" {
		PrintProgress(osStdout, "Deployment %s · %s", out.DeploymentID, out.DeploymentStatus)
	}
	if out.BuildID != "" {
		PrintProgress(osStdout, "Build %s · %s", out.BuildID, out.BuildStatus)
		if out.BuildCacheStatus != "" {
			PrintProgress(osStdout, "Builder cache result: %s", out.BuildCacheStatus)
		}
	}
	if out.Status != "expired" {
		command := "gregale release rebuild " + deployment + " --rebuild " + out.ID
		if out.Status == "planned" || out.Status == "resume_available" {
			PrintProgress(osStdout, "%s --apply", command)
		}
		PrintProgress(osStdout, "%s", command)
	}
	return 0
}
