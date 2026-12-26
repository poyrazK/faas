package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const slosUsage = "usage: gregale alert slo <list|create|status|rm> [--app <slug>]"

// cmdSLOs implements `gregale slos` (ADR-747): customer-defined SLO
// definitions. Distinct from `gregale slo <slug>`, ADR-082's fixed panel.
func cmdSLOs(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, slosUsage, "slos")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSLOsList(args[1:])
	case "create":
		return cmdSLOsCreate(args[1:])
	case subRm:
		return cmdSLOsRm(args[1:])
	case "status":
		return cmdSLOsStatus(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown slos subcommand %q\n", args[0])
	PrintUsage(os.Stderr, slosUsage, "slos")
	return 1
}

// cmdSLOsList lists an app's SLOs. --window adds the app's measured SLO
// panel for that window, what `gregale slo` shows (ADR-20261026145832:
// `alert slo list --window`).
func cmdSLOsList(args []string) int {
	fs := newFlagSet("slos list", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	window := fs.String("window", "", "also show the measured SLO panel for this window (1h, 24h, 7d)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 0 || !validSLOPanelWindow(*window) {
		PrintUsage(os.Stderr, "usage: gregale alert slo list [--app <slug>] [--window 1h|24h|7d]", "slos")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	slos, err := client.ListSLOs(context.Background(), *slug)
	if err != nil {
		return printErr("Could not list SLOs", err)
	}
	if *window == "" {
		if jsonOutput {
			return jsonOut(writeJSON(slos))
		}
		renderSLOList(osStdout, slos)
		return 0
	}
	panel, err := client.GetAppSLO(context.Background(), *slug, *window)
	if err != nil {
		return printErr("Could not fetch SLO", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"slos": slos, "panel": panel}))
	}
	renderSLOList(osStdout, slos)
	_, _ = fmt.Fprintf(osStdout, "\nMeasured over the last %s:\n", *window)
	renderAppSLO(osStdout, panel)
	return 0
}

// validSLOPanelWindow reports an empty window or one the SLO panel serves.
func validSLOPanelWindow(window string) bool {
	return window == "" || window == "1h" || window == "24h" || window == "7d"
}

func renderSLOList(w io.Writer, slos []api.SLOResponse) {
	if len(slos) == 0 {
		_, _ = fmt.Fprintln(w, "No SLOs defined. Create one with `gregale alert slo create`.")
		return
	}
	_, _ = fmt.Fprintf(w, "%-36s  %-24s  %-26s  %s\n", "ID", "NAME", "OBJECTIVE", "WINDOW")
	for _, slo := range slos {
		_, _ = fmt.Fprintf(w, "%-36s  %-24s  %-26s  %dd\n", slo.ID, slo.Name, describeSLOObjective(slo), slo.WindowDays)
	}
}

// describeSLOObjective renders "99.9% available" or "99.5% under 250ms".
func describeSLOObjective(slo api.SLOResponse) string {
	if slo.SLI == "latency" {
		return fmt.Sprintf("%g%% under %dms", slo.ObjectivePct, slo.LatencyThresholdMS)
	}
	return fmt.Sprintf("%g%% available", slo.ObjectivePct)
}

func cmdSLOsCreate(args []string) int {
	fs := newFlagSet("slos create", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	name := fs.String("name", "", "SLO name (required)")
	sli := fs.String("sli", "availability", "availability or latency")
	threshold := fs.Int("latency-threshold-ms", 0, "latency threshold in ms (latency SLI only)")
	objective := fs.Float64("objective", 0, "objective percentage, e.g. 99.9 (required)")
	window := fs.Int("window-days", 30, "rolling window in days (7 or 30)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" || *name == "" || *objective == 0 || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale alert slo create [--app <slug>] --name <name> --objective <pct> [--sli availability|latency --latency-threshold-ms N] [--window-days 7|30]", "slos")
		return 1
	}
	req := api.CreateSLORequest{Name: *name, SLI: *sli, LatencyThresholdMS: *threshold, ObjectivePct: *objective, WindowDays: *window}
	if _, prob := api.ValidateCreateSLO(req); prob != nil {
		return printErr("Invalid SLO", fmt.Errorf("%s", prob.Detail))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	slo, err := client.CreateSLO(context.Background(), *slug, req)
	if err != nil {
		return printErr("Could not create SLO", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(slo))
	}
	_, _ = fmt.Fprintf(osStdout, "Created SLO %s (%s): %s over %d days\n", slo.Name, slo.ID, describeSLOObjective(slo), slo.WindowDays)
	_, _ = fmt.Fprintf(osStdout, "If it burns its budget %.1fx too fast, Gregale emails the app's owner (at most daily). To route it yourself instead:\n  gregale alert create --app %s --metric %s --slo %s ...\n",
		api.PlatformAlertSLOBurnRate, *slug, api.AlertRuleMetricSLOBudgetBurn, slo.ID)
	return 0
}

func cmdSLOsRm(args []string) int {
	fs := newFlagSet("slos rm", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	// rm never prompts; --yes is accepted like webhooks rm (Hunt 12 H12-37).
	fs.Bool("yes", false, "accepted for consistency; rm does not prompt")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// <slo-id> or <app> <slo-id>, as `slo create <app>` and `check delete
	// <app> <check>` take it (prod hunt r63).
	ref, ok := syntheticCheckArgs(slug, fs.Args())
	if fs.NArg() != 1 && fs.NArg() != 2 {
		ok = false
	}
	if !ok {
		PrintUsage(os.Stderr, "usage: gregale alert slo delete [<slug>|--app <slug>] <slo-id|name> [--yes]", "slos")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	id, err := resolveSLORef(context.Background(), client, *slug, ref)
	if err != nil {
		return printErr("Could not delete SLO", err)
	}
	if err := client.DeleteSLO(context.Background(), *slug, id); err != nil {
		return printErr("Could not delete SLO", err)
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted SLO %s\n", ref)
	return 0
}
