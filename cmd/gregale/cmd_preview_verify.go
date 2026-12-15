package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewVerify(args []string) int {
	fs := newFlagSet("preview verify", flag.ContinueOnError)
	head := fs.String("head", "", "full pull request head SHA")
	path := fs.String("path", "/", "app-relative GET path")
	deployment := fs.String("deployment", "", "require this exact deployment UUID")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !validCLISlug(fs.Arg(0)) {
		return printErr("Invalid preview", errors.New("supply a PR preview root slug"))
	}
	request := api.PreviewVerificationRequest{CommitSHA: *head, Path: *path, DeploymentID: *deployment}
	if err := request.Validate(); err != nil {
		return printErr("Invalid preview verification", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, api.DeploymentResponseCheckTimeout+10*time.Second)
	defer cancel()
	result, err := client.VerifyPreview(ctx, fs.Arg(0), request)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return printErr("Could not verify preview", err)
	}
	if jsonOutput {
		request.DeploymentID = result.DeploymentID
		if code := jsonOut(writeJSON(struct {
			api.PreviewVerificationResponse
			Recheck api.PreviewVerificationRequest `json:"recheck"`
		}{result, request})); code != 0 {
			return code
		}
	} else if result.Verified {
		PrintOK(osStdout, "%s verified at %s · HTTP %d · deployment %s", result.RootSlug, result.CommitSHA, result.HTTPStatus, result.DeploymentID)
		if result.ReviewURL != "" {
			PrintOK(osStdout, "Open verified deployment %s", result.ReviewURL)
		}
	} else {
		PrintFail(osStderr, "%s returned HTTP %d at %s · deployment %s", result.RootSlug, result.HTTPStatus, result.CommitSHA, result.DeploymentID)
	}
	if !result.Verified {
		return 1
	}
	return 0
}
