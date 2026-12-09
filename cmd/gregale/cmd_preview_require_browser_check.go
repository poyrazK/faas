package main

import (
	"context"
	"errors"
	"flag"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewRequireBrowserCheck(args []string) int {
	fs := newFlagSet("preview require-browser-check", flag.ContinueOnError)
	id := fs.String("browser-check", "", "exact passing advisory browser check")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidPreviewAppSlug(fs.Arg(0)) || !api.ValidDeploymentResponseCheckID(*id) {
		return printErr("Invalid browser check", errors.New("supply a PR preview root slug and --browser-check with the passing check ID"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	preview, err := client.GetPreview(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not load preview", err)
	}
	if preview.App.Slug != fs.Arg(0) || !api.ValidAppSlug(preview.App.PreviewOfSlug) {
		return printErr("Invalid browser check", errors.New("supply the root of a recorded pull request preview"))
	}
	proof := &api.PreviewBrowserRequirement{Preview: preview.App.Slug, CheckID: *id}
	policy, err := client.PatchGitHubDeploymentPolicy(ctx, preview.App.PreviewOfSlug, api.GitHubDeploymentPolicyPatch{RequirePreviewBrowser: proof})
	if err != nil {
		return printErr("Could not require the browser check", err)
	}
	if policy.PreviewBrowserAdvisory || policy.PreviewBrowserSpec == "" {
		return printErr("Could not confirm the browser requirement", errors.New("read the current project policy before retrying"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	PrintProgress(osStdout, "Browser check %s is now required for PR previews in this project.", policy.PreviewBrowserSpec)
	return 0
}
