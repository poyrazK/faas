package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdRoutesSavedReviews(args []string) int {
	const usage = "usage: gregale api route reviews <prepare|list|show> APP --candidate UUID (--environment ENV | --scope default | --environment-id UUID for show) [--before CURSOR for list | --digest SHA256 for show]"
	if len(args) == 0 || (args[0] != "prepare" && args[0] != "list" && args[0] != "show") {
		PrintUsage(osStderr, usage, "cli")
		return 1
	}
	show := args[0] == "show"
	flags, positional := splitArgsForFlags(routesAppFlagAsPositional(args[1:]))
	fs := newFlagSet("routes reviews "+args[0], flag.ContinueOnError)
	candidate := fs.String("candidate", "", "candidate deployment UUID")
	environment := fs.String("environment", "", "registered environment slug")
	scope := fs.String("scope", "", "default lane for a standalone app")
	var before, digest, environmentID string
	if show {
		fs.StringVar(&digest, "digest", "", "exact saved SHA256 evidence digest")
		fs.StringVar(&environmentID, "environment-id", "", "original environment UUID for archived evidence")
	} else if args[0] == "list" {
		fs.StringVar(&before, "before", "", "cursor from the previous page")
	}
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || !validCLISlug(positional[0]) || rejectUnexpectedFlagArgs(fs) {
		PrintUsage(osStderr, usage, "cli")
		return 1
	}
	if args[0] == "prepare" && len(*candidate) == 32 {
		// The deploy Action emits the compact form of the same UUID.
		if id, err := uuid.Parse(*candidate); err == nil {
			*candidate = id.String()
		}
	}
	if !canonicalRouteHealthID(*candidate) || *candidate == uuid.Nil.String() {
		return printErr("Invalid candidate", errors.New("provide --candidate with a canonical deployment UUID"))
	}
	if environmentID != "" {
		if *environment != "" || *scope != "" || !canonicalRouteHealthID(environmentID) || environmentID == uuid.Nil.String() {
			return printErr("Invalid route review scope", errors.New("use a canonical --environment-id UUID without --environment or --scope"))
		}
	} else if (*environment == "" && *scope != "default") ||
		(*environment != "" && (*scope != "" || !api.ValidProjectEnvironmentSlug(*environment))) {
		return printErr("Invalid route review scope", errors.New("use --environment with a registered environment slug or --scope default"))
	}
	if show && !validSavedRouteReviewDigest(digest) {
		return printErr("Invalid review digest", errors.New("provide --digest with the exact lowercase SHA256 evidence digest"))
	}
	if before != "" && !validSavedRouteReviewDigest(before) {
		return printErr("Invalid review cursor", errors.New("use --before with the cursor from the previous page"))
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.RouteCheckTimeout)
	defer cancel()
	app := positional[0]
	selectedScope := *scope
	if *environment != "" {
		selectedScope = *environment
	}
	if args[0] == "prepare" {
		return prepareRouteReview(ctx, client, app, *candidate, *environment, *scope, selectedScope)
	}
	matchesScope := func(snapshot api.RouteReleaseReviewSnapshot) bool {
		evidence := snapshot.Evidence
		if !validSavedRouteReviewDigest(snapshot.EvidenceSHA256) || snapshot.SavedAt.IsZero() ||
			evidence.AppID == "" || evidence.CandidateDeployment != *candidate {
			return false
		}
		if environmentID != "" {
			return evidence.EnvironmentID == environmentID
		}
		return evidence.Scope == selectedScope && (evidence.EnvironmentID != "") == (*environment != "")
	}
	if show {
		var snapshot *api.RouteReleaseReviewSnapshot
		var err error
		if environmentID != "" {
			snapshot, err = client.GetSavedAppRouteReleaseReviewByEnvironmentID(ctx, app, *candidate, environmentID, digest)
		} else {
			snapshot, err = client.GetSavedAppRouteReleaseReview(ctx, app, *candidate, *environment, *scope, digest)
		}
		if err != nil {
			return printErr("Could not read saved route review", err)
		}
		if snapshot == nil {
			return printErr("Saved route review not found", errors.New("check the candidate, scope, and digest from the saved review"))
		}
		if !matchesScope(*snapshot) {
			return printErr("Invalid saved route review", errors.New("response did not match the selected release and scope"))
		}
		if jsonOutput {
			return jsonOut(writeJSON(*snapshot))
		}
		renderRouteReleaseReview(app, snapshot.Evidence, "")
		_, _ = fmt.Fprintf(osStdout, "\nSaved review  %s\nSaved at      %s\n", snapshot.EvidenceSHA256, snapshot.SavedAt.Format(time.RFC3339Nano))
		return 0
	}
	fetch := func(ctx context.Context, cursor string) ([]api.RouteReleaseReviewSnapshot, string, error) {
		page, err := client.ListAppRouteReleaseReviews(ctx, app, *candidate, *environment, *scope, cursor)
		if err != nil {
			return nil, "", err
		}
		for _, snapshot := range page.Items {
			if !matchesScope(snapshot) {
				return nil, "", errors.New("response did not contain valid saved reviews for the selected release and scope")
			}
		}
		if page.NextBefore != "" && (len(page.Items) == 0 || page.NextBefore != page.Items[len(page.Items)-1].EvidenceSHA256) {
			return nil, "", errors.New("response did not contain a valid saved review cursor")
		}
		return page.Items, page.NextBefore, nil
	}
	items, next, err := collectListPages(ctx, before, false, fetch)
	if err != nil {
		return printErr("Could not list saved route reviews", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(api.RouteReleaseReviewSnapshotPage{Items: items, NextBefore: next}))
	}
	renderSavedRouteReviewList(app, selectedScope, *candidate, items, next)
	return 0
}

func prepareRouteReview(ctx context.Context, client *api.Client, app, candidate, environment, scope, selectedScope string) int {
	window, err := client.GetAppRouteReleaseReviewWindow(ctx, app, candidate, environment, scope)
	if err != nil {
		return printErr("Could not prepare route review", err)
	}
	if window.AppID == "" || window.Scope != selectedScope || window.CandidateDeployment != candidate ||
		(window.EnvironmentID != "") != (environment != "") {
		return printErr("Invalid route review window", errors.New("response did not match the selected release and scope"))
	}
	var detail string
	switch window.Status {
	case api.RouteReleaseWindowReady:
		if !canonicalRouteHealthID(window.BaselineDeployment) || window.BaselineDeployment == uuid.Nil.String() ||
			window.BaselineDeployment == candidate || window.From == nil || window.Until == nil || !window.Until.After(*window.From) {
			return printErr("Invalid route review window", errors.New("response did not include a valid release pair and closed window"))
		}
		detail = fmt.Sprintf("Baseline  %s\nWindow    %s to %s", window.BaselineDeployment,
			window.From.Format(time.RFC3339Nano), window.Until.Format(time.RFC3339Nano))
	case api.RouteReleaseWindowOpen:
		detail = "The rollout window is open or its telemetry is still settling."
	case api.RouteReleaseWindowUnavailable:
		detail = "The release needs a closed rollout window with whole minutes and complete retained telemetry."
	case api.RouteReleaseWindowMissingBaseline:
		detail = "Retained telemetry could not establish a baseline that served alongside the candidate."
	case api.RouteReleaseWindowAmbiguousBaseline:
		detail = "Multiple releases served alongside the candidate. Supply an explicit baseline and window."
	case api.RouteReleaseWindowInsufficientOverlap:
		detail = fmt.Sprintf("The release pair needs at least %d shared minutes for a route verdict.", api.RouteHealthWindows)
	case api.RouteReleaseWindowBudgetsUnconfigured:
		detail = "The selected environment has no enabled route budgets."
	default:
		return printErr("Invalid route review window", errors.New("response included an unrecognized window status"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(window))
	}
	_, _ = fmt.Fprintf(osStdout, "Route review window on %s (%s)\nCandidate %s\n%s\n", app, selectedScope, candidate, detail)
	return 0
}

func validSavedRouteReviewDigest(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func renderSavedRouteReviewList(app, scope, candidate string, items []api.RouteReleaseReviewSnapshot, next string) {
	_, _ = fmt.Fprintf(osStdout, "Saved route reviews on %s (%s)\nCandidate %s\n", app, scope, candidate)
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No saved reviews on this page.")
	}
	for _, snapshot := range items {
		evidence := snapshot.Evidence
		var withinPolicy, regressed int
		for _, row := range evidence.Routes {
			switch row.Verdict.Status {
			case "within_policy":
				withinPolicy++
			case "regressed":
				regressed++
			}
		}
		_, _ = fmt.Fprintf(osStdout, "\nEvidence  %s\nSaved at  %s\nBaseline  %s\nWindow    %s to %s\nVerdicts  %d within policy, %d regressed, %d unknown\n",
			snapshot.EvidenceSHA256, snapshot.SavedAt.Format(time.RFC3339Nano), previewReportText(evidence.BaselineDeployment),
			evidence.From.Format(time.RFC3339Nano), evidence.Until.Format(time.RFC3339Nano),
			withinPolicy, regressed, len(evidence.Routes)-withinPolicy-regressed)
	}
	if next != "" {
		_, _ = fmt.Fprintf(osStdout, "\nNext page  --before %s\n", next)
	}
}
