package main

// gregalectl waf-emergency stats (ADR-20261202210153 amendment 2): what each
// emergency rule matched across the fleet, from GET
// /v1/admin/obs/waf-emergency. Read it before switching a rule to block: a
// rule whose matches look like an app's real traffic needs its examples
// opened first.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdWAFEmergencyStats(args []string) int {
	fs := flagsFlagSet("waf-emergency stats")
	window := fs.Duration("window", api.ObsWAFEmergencyWindowDefault, "window to report, 5m to 168h")
	id := fs.String("id", "", "show one rule only")
	token := fs.String("admin-token", "", obsAdminTokenUsage)
	timeout := fs.Duration("timeout", 30*time.Second, "HTTP timeout")
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "stats") {
		return 2
	}
	if *window < api.ObsWAFEmergencyWindowMin || *window > api.ObsWAFEmergencyWindowMax || *timeout <= 0 {
		_, _ = fmt.Fprintln(osStderr, "usage: gregalectl waf-emergency stats [--window 5m..168h] [--id GM-NNNN] [--json]")
		return 2
	}
	if *id != "" {
		if _, ok := api.EdgeWAFEmergencyNumber(*id); !ok {
			_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency stats: --id %q must be GM-0001 to GM-9999\n", *id)
			return 2
		}
	}
	cred, ok := resolveObsCredential("waf-emergency stats", *token)
	if !ok {
		return 2
	}
	var out api.ObsWAFEmergencyResponse
	address := apidBase() + "/v1/admin/obs/waf-emergency?window=" + url.QueryEscape(window.String())
	if err := fetchObsBundleSection(context.Background(), &http.Client{Timeout: *timeout}, address, cred, "waf-emergency", &out); err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency stats: %v\n", err)
		return 1
	}
	if *id != "" {
		var keep []api.ObsWAFEmergencyRuleStat
		for _, r := range out.Rules {
			if r.ID == *id {
				keep = append(keep, r)
			}
		}
		out.Rules = keep
	}
	if jsonEnabled() {
		return emitOperatorJSON(out)
	}
	writeWAFEmergencyStats(osStdout, out)
	return 0
}

func writeWAFEmergencyStats(w io.Writer, s api.ObsWAFEmergencyResponse) {
	_, _ = fmt.Fprintf(w, "window=%s version=%d source=%s\n", s.Window, s.Version, s.Source)
	for _, q := range s.Failed {
		_, _ = fmt.Fprintf(w, "failed query: %s\n", q)
	}
	c := s.Checks
	_, _ = fmt.Fprintf(w, "checks clean=%d matched=%d skipped=%d refused=%d errors=%d p95=%.3fms", c.Clean, c.Matched, c.Skipped, c.Refused, c.Errors, c.P95Ms)
	for _, reason := range []string{"budget", "network_budget", "busy", "account_share"} {
		if n := c.SkippedBy[reason]; n > 0 {
			_, _ = fmt.Fprintf(w, " skipped_%s=%d", reason, n)
		}
	}
	_, _ = fmt.Fprintln(w)
	if len(s.Rules) == 0 {
		_, _ = fmt.Fprintln(w, "no emergency rules")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "RULE\tMODE\tOBSERVED\tBLOCKED\tAPPS\tTITLE")
	for _, r := range s.Rules {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%s\n", r.ID, r.Mode, r.Observed, r.Blocked, r.Apps, r.Title)
	}
	_ = tw.Flush()
	for _, r := range s.Rules {
		if len(r.TopApps) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(w, "\n%s top apps\n", r.ID)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "APP\tMATCHES\tEXCLUDED\tHINT\tWHY")
		for _, a := range r.TopApps {
			app := a.Slug
			if app == "" {
				app = a.AppID
			}
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%v\t%s\t%s\n", app, a.Matches, a.Excluded, a.Hint, a.HintReason)
		}
		_ = tw.Flush()
	}
}
