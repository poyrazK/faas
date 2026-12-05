package main

// ADR-20261202210153: `gregale edge rule emergency list|exclude|include`
// shows the Gregale WAF emergency rules that check an app's requests and
// excludes or includes one for that app.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	edgeWAFEmergencyListUsage      = "usage: gregale edge rule emergency list [--app <slug>] [--window 1h|24h|7d]"
	edgeWAFEmergencyExclusionUsage = "usage: gregale edge rule emergency <disable|enable> <GM-NNNN> [--app <slug>]"
)

func cmdEdgeRulesWAFEmergency(args []string) int {
	fs := newFlagSet("edge-rules waf-emergency", flag.ContinueOnError)
	appFlag := fs.String("app", "", "app slug (defaults to linked project context)")
	window := fs.String("window", "24h", "count each rule's matches over 1h, 24h or 7d")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || !slices.Contains([]string{"1h", "24h", "7d"}, *window) {
		PrintUsage(os.Stderr, edgeWAFEmergencyListUsage, "edge-rules")
		return 1
	}
	slug, code := edgeWAFEmergencyApp(*appFlag)
	if code != 0 {
		return code
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetEdgeWAFEmergency(context.Background(), slug, *window)
	if err != nil {
		return printErr("Could not read WAF emergency rules", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printEdgeWAFEmergency(slug, out)
	return 0
}

func cmdEdgeRulesWAFEmergencyExclusion(args []string, exclude bool) int {
	flags, positional := splitArgsForFlags(args)
	args = append(flags, positional...)
	name := "edge-rules waf-emergency-include"
	if exclude {
		name = "edge-rules waf-emergency-exclude"
	}
	fs := newFlagSet(name, flag.ContinueOnError)
	appFlag := fs.String("app", "", "app slug (defaults to linked project context)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, edgeWAFEmergencyExclusionUsage, "edge-rules")
		return 1
	}
	rule := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))
	if _, ok := api.EdgeWAFEmergencyNumber(rule); !ok {
		return printErr("Invalid rule", fmt.Errorf("%q is not a Gregale WAF emergency rule id (GM-0001 to GM-9999)", fs.Arg(0)))
	}
	slug, code := edgeWAFEmergencyApp(*appFlag)
	if code != 0 {
		return code
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.SetEdgeWAFEmergencyExclusion(context.Background(), slug, rule, exclude)
	if err != nil {
		return printErr("Could not change the exclusion", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if exclude {
		_, _ = fmt.Fprintf(osStdout, "%s no longer checks %s's requests (gateways apply it within seconds).\n", rule, slug)
	} else {
		_, _ = fmt.Fprintf(osStdout, "%s checks %s's requests again (gateways apply it within seconds).\n", rule, slug)
	}
	return 0
}

func edgeWAFEmergencyApp(flagValue string) (string, int) {
	slug, err := resolveAppFlagOrContext(strings.TrimSpace(flagValue))
	if err != nil {
		return "", printErr("Could not resolve app slug", fmt.Errorf("pass --app <slug> or run inside a linked project: %w", err))
	}
	if !validCLISlug(slug) {
		return "", printErr("Invalid app slug", fmt.Errorf("%q is not a valid app slug", slug))
	}
	return slug, 0
}

func printEdgeWAFEmergency(slug string, out api.EdgeWAFEmergencyAppResponse) {
	if len(out.Rules) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no Gregale WAF emergency rules are active)")
	} else {
		counted := out.Matches == api.EdgeWAFEmergencyMatchesObserved
		_, _ = fmt.Fprintf(osStdout, "%-8s %-8s %-9s %-9s %-8s %-18s %s\n", "RULE", "MODE", "FOR APP", "OBSERVED", "BLOCKED", "REFERENCE", "TITLE")
		for _, r := range out.Rules {
			state := "checked"
			if r.Excluded {
				state = "excluded"
			}
			observed, blocked := "-", "-"
			if counted {
				observed, blocked = fmt.Sprint(r.Observed), fmt.Sprint(r.Blocked)
			}
			_, _ = fmt.Fprintf(osStdout, "%-8s %-8s %-9s %-9s %-8s %-18s %s\n", r.ID, r.Mode, state, observed, blocked,
				terminalSafe(truncate(r.Reference, 18)), terminalSafe(truncate(r.Title, 80)))
		}
		printEdgeWAFEmergencyMatchesNote(slug, out)
	}
	active := map[string]bool{}
	for _, r := range out.Rules {
		active[r.ID] = true
	}
	var retired []string
	for _, id := range out.Exclusions {
		if !active[id] {
			retired = append(retired, id)
		}
	}
	if len(retired) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Also excluded (no longer active): %s\n", strings.Join(retired, ", "))
	}
	if len(out.Rules) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Exclude one for %s: gregale edge rule emergency disable GM-NNNN --app %s\n", slug, slug)
	}
}

// printEdgeWAFEmergencyMatchesNote says what the OBSERVED and BLOCKED
// columns count, or why they are empty, and where a matched rule's example
// requests are.
func printEdgeWAFEmergencyMatchesNote(slug string, out api.EdgeWAFEmergencyAppResponse) {
	switch out.Matches {
	case api.EdgeWAFEmergencyMatchesObserved:
		_, _ = fmt.Fprintf(osStdout, "Matches on %s's requests over the last %s.\n", slug, out.Window)
	case api.EdgeWAFEmergencyMatchesUnavailable:
		_, _ = fmt.Fprintln(osStdout, "Match counts are unavailable right now; try again shortly.")
		return
	default:
		return
	}
	for _, r := range out.Rules {
		if r.Observed+r.Blocked > 0 {
			_, _ = fmt.Fprintf(osStdout, "Example requests for %s: gregale edge rule waf review --app %s --rule %s\n", r.ID, slug, r.ID)
		}
	}
}
