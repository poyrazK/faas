package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdAppsRoutes lists the app-wide inventory or deployment-attributed
// observations for one selected scope.
func cmdAppsRoutes(slug string, args []string) int {
	if slug == "" {
		PrintUsage(os.Stderr, "usage: gregale app list routes <slug> [--environment ENV | --scope default]", "apps")
		return 1
	}
	fs := newFlagSet("apps routes", flag.ContinueOnError)
	environment := fs.String("environment", "", "registered project environment")
	scope := fs.String("scope", "", "default lane for a standalone app")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	scoped := fs.NFlag() != 0
	if fs.NFlag() > 1 || (scoped && *scope != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(*environment)) {
		return printErr("Invalid route inventory scope", errors.New("use --environment with a registered environment slug or --scope default"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var resp api.AppRoutesResponse
	if scoped {
		resp, err = client.GetScopedAppRoutes(ctx, slug, *environment)
	} else {
		resp, err = client.GetAppRoutes(ctx, slug)
	}
	if err != nil {
		return printErr("Could not list routes", err)
	}
	if scoped {
		selectedScope := *scope
		if *environment != "" {
			selectedScope = *environment
		}
		if resp.Scope != selectedScope || (resp.EnvironmentID != "") != (*environment != "") {
			return printErr("Invalid route inventory", errors.New("response did not match the requested scope"))
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	return renderAppsRoutesText(osStdout, slug, resp)
}

// renderAppsRoutesText prints the observed and retained routes with coverage.
func renderAppsRoutesText(w io.Writer, slug string, resp api.AppRoutesResponse) int {
	if resp.Scope == "" {
		_, _ = fmt.Fprintf(w, "Routes for %s\n", slug)
	} else {
		_, _ = fmt.Fprintf(w, "Routes for %s (%s)\n", slug, resp.Scope)
	}
	if len(resp.Routes) == 0 {
		if resp.Source == api.AppRoutesSourceUnavailable {
			_, _ = fmt.Fprintln(w, "  (observations unavailable)")
		} else {
			_, _ = fmt.Fprintln(w, "  (no routes observed)")
		}
	} else {
		retained := make(map[string]bool, len(resp.RetainedOnlyRoutes))
		for _, route := range resp.RetainedOnlyRoutes {
			retained[route] = true
		}
		for _, r := range resp.Routes {
			if retained[r] {
				_, _ = fmt.Fprintf(w, "  %s (retained)\n", r)
				continue
			}
			_, _ = fmt.Fprintf(w, "  %s\n", r)
		}
	}
	if resp.WindowStart != nil && resp.WindowEnd != nil {
		_, _ = fmt.Fprintf(w, "observation window: %s to %s\n", resp.WindowStart.Format(time.RFC3339), resp.WindowEnd.Format(time.RFC3339))
	}
	if resp.Source == api.AppRoutesSourceUnavailable {
		_, _ = fmt.Fprintf(w, "source: unavailable (collectors: %d/%d; cap_hit unknown)\n", resp.CollectorsHealthy, resp.CollectorsExpected)
	} else {
		_, _ = fmt.Fprintf(w, "source: %s\n", resp.Source)
		_, _ = fmt.Fprintf(w, "collectors: %d/%d\n", resp.CollectorsHealthy, resp.CollectorsExpected)
		_, _ = fmt.Fprintf(w, "cap_hit: %t\n", resp.CapHit)
	}
	if resp.ObservedCapHit || (resp.CapHit && !resp.RetainedCapHit) {
		_, _ = fmt.Fprintln(w, "  (observed route inventory is truncated)")
	}
	if resp.RetainedCapHit {
		_, _ = fmt.Fprintln(w, "  (retained route inventory is truncated)")
	}
	return 0
}
