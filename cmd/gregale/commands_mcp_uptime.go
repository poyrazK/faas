package main

// adr: 20261209184217 — `gregale mcp server uptime`: a sold MCP server's
// availability, error rate and latency from its consumers' real calls.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdMCPUptime(args []string) int {
	fs := newFlagSet("mcp-uptime", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug")
	days := fs.Int("days", api.APIStatusDefaultDays, fmt.Sprintf("UTC days to read, 1-%d, today included", api.APIStatusRetentionDays))
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *slug == "" {
		return printErr("MCP uptime", errors.New("--app is required"))
	}
	if *days < 1 || *days > api.APIStatusRetentionDays {
		return printErr("MCP uptime", fmt.Errorf("--days must be from 1 to %d", api.APIStatusRetentionDays))
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := c.GetMCPServerStatus(context.Background(), *slug, *days)
	if err != nil {
		return printErr("Could not fetch MCP uptime", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderMCPUptime(osStdout, resp, true)
	return 0
}

// renderMCPUptime prints the window and, with byDay, one row per day.
func renderMCPUptime(w io.Writer, r api.MCPServerStatusResponse, byDay bool) {
	_, _ = fmt.Fprintf(w, "Uptime, last %d days: %s\n", r.Days, uptimeLine(r.Window))
	if !byDay || len(r.ByDay) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DAY\tCALLS\tAVAILABILITY\tERRORS\tREFUSED\tP50\tP95")
	for _, d := range r.ByDay {
		avail, errs := "-", "-"
		if d.EnoughCalls {
			avail, errs = fmt.Sprintf("%.2f%%", d.AvailabilityPercent), fmt.Sprintf("%.2f%%", d.ErrorPercent)
		}
		if d.MaintenanceHours > 0 {
			avail += fmt.Sprintf(" (%dh maint)", d.MaintenanceHours)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%d\t%s\t%s\n", d.Start.Format("2006-01-02"), d.Calls, avail, errs, d.Refusals, uptimeMS(d.P50MS), uptimeMS(d.P95MS))
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintf(w, "From real calls; refusals (auth, limits, spend caps) are not errors. A day with under %d calls shows -.\n", api.APIStatusMinDailyCalls)
}

func uptimeLine(w api.MCPServerStatusWindow) string {
	if !w.EnoughCalls {
		return fmt.Sprintf("not enough calls (%d)", w.Calls)
	}
	line := fmt.Sprintf("%.2f%% available, %.2f%% errors, p50 %s, p95 %s over %d calls",
		w.AvailabilityPercent, w.ErrorPercent, uptimeMS(w.P50MS), uptimeMS(w.P95MS), w.Calls)
	if w.MaintenanceHours > 0 {
		line += fmt.Sprintf(" (%d maintenance hours left out of availability)", w.MaintenanceHours)
	}
	return line
}

func uptimeMS(ms int) string {
	if ms <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d ms", ms)
}
