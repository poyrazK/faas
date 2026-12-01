package main

// `gregale apps routes <slug>` — operator shell entry point for
// ADR-093's per-route observability surface. Lists the admitted
// route label set (the bounded "METHOD /raw/path" array the
// gatewayd-internal control listener emits) plus the cap_hit flag
// so the operator can tell "5 routes + __route_other__ (one
// over-cap request)" from "50 routes + __route_other__ (cap
// saturated)" without counting the array.
//
// Reachable two ways:
//   - gregale apps routes <slug>       (dispatchApps arm in main.go:175-184)
//   - gregale app <slug> routes        (cmdAppDispatch arm in commands5.go:607)
//
// Both dispatchers thread (slug, args[2:]) so the leaf signature
// matches cmdAppSecurity (commands_app_security.go:72) — same
// (slug, args) shape, no flag parsing, single authed round-trip.
//
// Out of scope: anything that would need a server change (per-plan
// cap override, route_label_count metric, etc.) — those are Tier C.

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdAppsRoutes implements `gregale apps routes <slug>` /
// `gregale app <slug> routes`. Reads the bounded per-route label
// snapshot for one app via the SDK-shaped GET /v1/apps/{slug}/routes
// endpoint (apid reverse-proxies the gatewayd-internal control
// listener). The flag set is intentionally empty — the surface is
// read-only and the customer can render the response as text or JSON
// via the package-level --json toggle already wired by every other
// leaf.
//
// Why no flags: --cap-only / --sort / --filter would each be a
// future-shape-change that the existing per-app routes endpoint
// can't honour without a server patch. Punting keeps the leaf
// honest with the wire shape and lets the dashboard do any
// client-side filtering.
func cmdAppsRoutes(slug string, args []string) int {
	_ = args // no flags yet; future flags land here alongside a server DTO bump
	if slug == "" {
		PrintUsage(os.Stderr, "usage: gregale app list routes <slug>", "apps")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppRoutes(context.Background(), slug)
	if err != nil {
		return printErr("Could not list routes", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	return renderAppsRoutesText(osStdout, slug, resp)
}

// renderAppsRoutesText prints the observed and retained routes with coverage.
func renderAppsRoutesText(w io.Writer, slug string, resp api.AppRoutesResponse) int {
	_, _ = fmt.Fprintf(w, "Routes for %s\n", slug)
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
