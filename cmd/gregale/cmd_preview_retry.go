package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewRetry(args []string) int {
	fs := newFlagSet("preview retry", flag.ContinueOnError)
	head := fs.String("head", "", "full recorded pull request head SHA")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidPreviewAppSlug(fs.Arg(0)) {
		return printErr("Invalid preview", errors.New("supply a PR preview root slug"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	result, err := client.RetryPreviewConfiguration(ctx, fs.Arg(0), api.PreviewConfigurationRetryRequest{CommitSHA: *head})
	if err != nil {
		return printErr("Could not retry preview", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	PrintOK(osStdout, "Retry requested for %s at %s", result.RootSlug, result.CommitSHA)
	PrintProgress(osStdout, "Watch with gregale preview wait %s --commit %s", result.RootSlug, result.CommitSHA)
	return 0
}
