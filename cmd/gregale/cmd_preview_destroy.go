// cmd/gregale/cmd_preview_destroy.go — `gregale preview destroy
// <slug>` (issue #961 Mega-C PR-1, leaf 3).
//
// Thin CLI wrapper around the new SDK method
// api.Client.DestroyPreview, which POSTs to
// /v1/preview/{slug}/destroy. Same posture as
// cmd_domains_verify.go: auth via the standard
// authedClient() helper, 10s timeout, friendly error on
// non-2xx.
//
// cmdPreview is the dispatcher for preview discovery and lifecycle commands.

package main

import (
	"context"
	"fmt"
	"os"
	"time"
)

// cmdPreview dispatches the `gregale preview` sub-commands.
func cmdPreview(args []string) int {
	if len(args) == 0 {
		return cmdPreviewList(nil)
	}
	switch args[0] {
	case "first":
		return cmdPreviewFirst(args[1:])
	case "create":
		return cmdPreviewCreate(args[1:])
	case "list":
		return cmdPreviewList(args[1:])
	case "show":
		return cmdPreviewShow(args[1:])
	case "report":
		return cmdPreviewReport(args[1:])
	case "review":
		return cmdPreviewReview(args[1:])
	case "customers":
		return cmdPreviewCustomers(args[1:])
	case "wait":
		return cmdPreviewWait(args[1:])
	case "verify":
		return cmdPreviewVerify(args[1:])
	case "retry-browser-check":
		return cmdPreviewBrowserRetry(args[1:])
	case "require-browser-check":
		return cmdPreviewRequireBrowserCheck(args[1:])
	case "checkout":
		return cmdPreviewCheckout(args[1:])
	case "check-build":
		return cmdPreviewCheckBuild(args[1:])
	case "comments":
		return cmdPreviewComments(args[1:])
	case "tester":
		return cmdPreviewTester(args[1:])
	case "test":
		return cmdPreviewTest(args[1:])
	case "verify-fix":
		return cmdPreviewVerifyFix(args[1:])
	case "track-fix":
		return cmdPreviewTrackFix(args[1:])
	case "submit-fix":
		return cmdPreviewSubmitFix(args[1:])
	case "regression":
		return cmdPreviewRegression(args[1:])
	case "request":
		return cmdPreviewRequest(args[1:])
	case "trace":
		return cmdPreviewTrace(args[1:])
	case "compare-route":
		return cmdPreviewCompareRoute(args[1:])
	case "retry":
		return cmdPreviewRetry(args[1:])
	case "destroy":
		return cmdPreviewDestroy(args[1:])
	default:
		printCommandValidation(os.Stderr, "unknown preview subcommand %q (try: first, create, list, show, report, review, customers, wait, verify, require-browser-check, retry-browser-check, checkout, check-build, submit-fix, track-fix, verify-fix, regression, request, trace, compare-route, retry, destroy)\n", args[0])
		return 1
	}
}

// cmdPreviewDestroy is the `gregale preview destroy <slug>`
// handler. Returns 0 on success (204 No Content from apid),
// 1 on any error.
func cmdPreviewDestroy(args []string) int {
	if len(args) != 1 {
		printCommandValidation(os.Stderr, "usage: gregale preview delete <preview-slug>\n")
		return 1
	}
	slug := args[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.DestroyPreview(ctx, slug); err != nil {
		// Surface the API problem verbatim (the dashboard's
		// preview-list page renders the same code, so the
		// customer can grep one identifier in two surfaces).
		return printErr("Destroy preview failed", err)
	}
	fmt.Printf("Preview %s torn down.\n", slug)
	return 0
}
