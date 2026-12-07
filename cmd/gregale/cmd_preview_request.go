package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdPreviewRequest(args []string) int {
	fs := newFlagSet("preview request", flag.ContinueOnError)
	head := fs.String("head", "", "full PR head SHA for a verified-path request")
	pr := fs.Int("pr", 0, "select the exact ready deployment of a pull request")
	app := fs.String("app", "", "production parent app (defaults to linked app)")
	workload := fs.String("workload", "", "recorded workload name (defaults to the root)")
	method := fs.String("method", "", "GET or HEAD for inspection")
	deployment := fs.String("deployment", "", "exact deployment UUID")
	path := fs.String("path", "", "app-relative route for a dashboard deployment link or verified preview slug")
	trace := fs.Bool("trace", false, "capture request diagnostics for this preview response")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	prProvided := false
	fs.Visit(func(option *flag.Flag) {
		prProvided = prProvided || option.Name == "pr"
	})
	if prProvided && *pr <= 0 {
		return printErr("Invalid pull request", errors.New("--pr must be positive"))
	}
	urlTarget := fs.NArg() == 1 && previewInspectionURLTarget(fs.Arg(0))
	if urlTarget && (prProvided || *app != "" || *workload != "" || *deployment != "" || *head != "") {
		return printErr("Invalid inspection", errors.New("use the preview URL as the only target"))
	}
	if urlTarget || prProvided || *trace || *app != "" || *method != "" || *workload != "" || fs.NArg() == 1 && strings.HasPrefix(fs.Arg(0), "/") {
		if *head != "" || fs.NArg() != 1 || !urlTarget && *path != "" {
			return printErr("Invalid inspection", errors.New("use preview request /path --pr NUMBER [--app APP] or --deployment UUID"))
		}
		return cmdPreviewInspection(fs.Arg(0), *app, api.PreviewInspection{PRNumber: *pr, DeploymentID: *deployment, Method: *method, Path: *path, Workload: *workload, Trace: *trace})
	}
	if fs.NArg() != 1 || !api.ValidPreviewAppSlug(fs.Arg(0)) {
		return printErr("Invalid preview", errors.New("supply a PR preview root slug"))
	}
	request := api.PreviewRequest{CommitSHA: *head, DeploymentID: *deployment, Path: *path}
	if err := request.Validate(); err != nil {
		return printErr("Invalid preview request", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, api.DeploymentResponseCheckTimeout+10*time.Second)
	defer cancel()
	result, err := client.RequestPreview(ctx, fs.Arg(0), request)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return printErr("Preview request failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	PrintProgress(osStdout, "GET %s → HTTP %d · commit %s · deployment %s", startResponseText(result.Path), result.HTTPStatus, result.CommitSHA, result.DeploymentID)
	_, _ = fmt.Fprintln(osStdout, startResponseText(result.Body))
	if result.BodyTruncated {
		PrintProgress(osStdout, "Response body truncated.")
	}
	return 0
}

func previewInspectionURLTarget(target string) bool {
	return !strings.HasPrefix(target, "/") && strings.Contains(target, "://")
}

func cmdPreviewInspection(path, app string, req api.PreviewInspection) int {
	urlTarget := previewInspectionURLTarget(path)
	urlRequest := api.PreviewURLInspection{URL: path, Method: req.Method, Path: req.Path, Trace: req.Trace}
	var parent string
	if urlTarget {
		if _, _, err := urlRequest.Target(); err != nil {
			return printErr("Invalid preview inspection", err)
		}
	} else {
		req.Path = path
		if err := req.Validate(); err != nil {
			return printErr("Invalid preview inspection", err)
		}
		var err error
		parent, err = previewParentFilter(app)
		if err != nil {
			return printErr("Could not resolve preview scope", err)
		}
		if parent == "" {
			return printErr("No linked app", errors.New("run from a linked checkout or pass --app SLUG"))
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, api.DeploymentResponseCheckTimeout+10*time.Second)
	defer cancel()
	var result api.PreviewInspectionResult
	var output any
	if urlTarget {
		var urlResult api.PreviewURLInspectionResult
		urlResult, err = client.InspectPreviewURL(ctx, urlRequest)
		result, output = urlResult.PreviewInspectionResult, urlResult
	} else {
		result, err = client.InspectPreview(ctx, parent, req)
		output = result
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return printErr("Preview inspection failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(output))
	}
	if result.Workload != "" {
		PrintProgress(osStdout, "%s %s → HTTP %d · workload %s · PR head %s · release commit %s · deployment %s",
			result.Method, startResponseText(result.Path), result.HTTPStatus, startResponseText(result.Workload), result.PRHeadSHA, result.CommitSHA, result.DeploymentID)
	} else {
		PrintProgress(osStdout, "%s %s → HTTP %d · commit %s · deployment %s", result.Method, startResponseText(result.Path), result.HTTPStatus, result.CommitSHA, result.DeploymentID)
	}
	if t := result.Trace; t != nil {
		PrintProgress(osStdout, "Request %s · trace %s · evidence %s", t.RequestID, t.TraceID, t.Status)
		if t.EvidenceURL != "" {
			PrintProgress(osStdout, "View request evidence · %s", t.EvidenceURL)
			PrintProgress(osStdout, "gregale preview trace %s", safetext.ShellSingleQuote(t.EvidenceURL))
		} else if lookup := t.Lookup; lookup != nil {
			printPreviewTraceCommand(*lookup)
		}
	}
	if result.Body != "" {
		_, _ = fmt.Fprintln(osStdout, startResponseText(result.Body))
	}
	if result.BodyTruncated {
		PrintProgress(osStdout, "Response body truncated.")
	}
	return 0
}

func printPreviewTraceCommand(lookup api.PreviewRequestLookup) {
	PrintProgress(osStdout, "gregale preview trace %s --app %s --workload-app %s --deployment %s",
		lookup.RequestID, lookup.App, lookup.WorkloadApp, lookup.DeploymentID)
}
