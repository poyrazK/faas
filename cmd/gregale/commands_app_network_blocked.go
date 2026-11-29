package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const appNetworkBlockedUsage = "usage: gregale app <slug> network blocked [--since 24h] [--limit N]"

// cmdAppNetworkBlocked lists the destinations the app tried to reach and the
// egress policy blocked, with why and how to allow each.
func cmdAppNetworkBlocked(slug string, args []string) int {
	fs := newFlagSet("app network blocked", flag.ContinueOnError)
	since := fs.String("since", "24h", "how far back to look, such as 1h, 24h or 7d")
	limit := fs.Int("limit", 0, "most destinations to list")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, appNetworkBlockedUsage, "apps")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	window := strings.TrimSpace(*since)
	if window == "" {
		window = "24h"
	}
	out, err := client.GetAppBlockedEgress(ctx, slug, window, *limit)
	if err != nil {
		return printErr("Could not load blocked connections", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	renderAppBlockedEgress(osStdout, slug, window, out)
	return 0
}

func renderAppBlockedEgress(w io.Writer, slug, since string, out api.AppBlockedEgressResponse) {
	if len(out.Destinations) == 0 {
		_, _ = fmt.Fprintf(w, "No blocked outbound connections for %s in the last %s.\n", slug, since)
		return
	}
	_, _ = fmt.Fprintf(w, "Blocked outbound connections for %s in the last %s (most recent first):\n", slug, since)
	for _, d := range out.Destinations {
		_, _ = fmt.Fprintf(w, "\n%s  %s  attempts=%d  last=%s\n", blockedEgressTarget(d), d.Reason, d.Attempts, d.LastSeen.UTC().Format(time.RFC3339))
		_, _ = fmt.Fprintf(w, "  why: %s\n", d.Detail)
		_, _ = fmt.Fprintf(w, "  fix: %s\n", d.Fix)
		if d.FixCommand != "" {
			_, _ = fmt.Fprintf(w, "  run: %s\n", d.FixCommand)
		}
	}
	if out.Truncated {
		_, _ = fmt.Fprintf(w, "\nShowing %d of %d blocked destinations; raise --limit (at most %d) to see more.\n",
			len(out.Destinations), out.Total, api.AppBlockedEgressDestinationsMax)
	}
	_, _ = fmt.Fprintln(w, "\nReasons reflect the app's current egress settings. Repeats from one instance within 10 minutes count once.")
}

func blockedEgressTarget(d api.AppBlockedEgressDestination) string {
	host := d.RemoteIP
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return d.Protocol + " " + host + ":" + strconv.Itoa(d.RemotePort)
}

// blockedEgressCheck is the network doctor's view of the last 24 hours of
// blocked outbound connections.
func blockedEgressCheck(snapshot appNetworkSnapshot) appNetworkCheck {
	b := snapshot.BlockedEgress
	slug := snapshot.App.Slug
	switch {
	case !b.Available:
		return appNetworkCheck{Name: "blocked-egress", Status: "skipped",
			Detail: "blocked outbound connections could not be read", Observed: b.Error}
	case len(b.Destinations) == 0:
		return appNetworkCheck{Name: "blocked-egress", Status: "ok",
			Detail: "no outbound connections were blocked in the last 24h"}
	}
	shown := make([]string, 0, 3)
	for i, d := range b.Destinations {
		if i == 3 {
			break
		}
		shown = append(shown, blockedEgressTarget(d)+" ("+d.Reason+")")
	}
	total := max(b.Total, len(b.Destinations))
	more := ""
	if total > len(shown) {
		more = fmt.Sprintf(" and %d more", total-len(shown))
	}
	fix := b.Destinations[0].FixCommand
	if fix == "" {
		fix = b.Destinations[0].Fix
	} else {
		fix = "`" + fix + "`"
	}
	return appNetworkCheck{
		Name:        "blocked-egress",
		Status:      "warn",
		Detail:      fmt.Sprintf("%d destination(s) were blocked in the last 24h", total),
		Observed:    strings.Join(shown, ", ") + more,
		Remediation: fix + " See every destination with `gregale app " + slug + " network blocked`.",
	}
}
