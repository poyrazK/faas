package main

// ADR-20261225200000: release report.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentReport prints how often releases go out and how many failed.
func cmdDeploymentReport(args []string) int {
	fs := newFlagSet("deployment report", flag.ContinueOnError)
	app := fs.String("app", "", "report on one app (default: every app of the account)")
	days := fs.Int("days", api.ReleaseReportDaysDefault, "days to report, compared with the same number of days before")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *days < 1 || *days > api.ReleaseReportDaysMax {
		PrintUsage(os.Stderr, fmt.Sprintf("usage: gregale release report [--app <slug>] [--days 1-%d]", api.ReleaseReportDaysMax), "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	report, err := client.GetReleaseReport(context.Background(), *app, *days)
	if err != nil {
		return printErr("Could not read the release report", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printReleaseReport(report)
	return 0
}

func printReleaseReport(r api.ReleaseReport) {
	_, _ = fmt.Fprintf(osStdout, "Production releases, last %d days (and the %d days before)\n\n", r.Days, r.Days)
	w := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(w, "Releases\t%d\t(%d)\n", r.Current.Releases, r.Previous.Releases)
	_, _ = fmt.Fprintf(w, "Per week\t%.1f\t(%.1f)\n", r.Current.ReleasesPerWeek, r.Previous.ReleasesPerWeek)
	_, _ = fmt.Fprintf(w, "Failed\t%s\t(%s)\n", releaseReportFailed(r.Current), releaseReportFailed(r.Previous))
	_, _ = fmt.Fprintf(w, "Time to recover\t%s\t(%s)\n", releaseReportRecovery(r.Current), releaseReportRecovery(r.Previous))
	_ = w.Flush()
	if r.App == "" && len(r.Apps) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		w = tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "APP\tRELEASES\tFAILED\tTIME TO RECOVER")
		for _, a := range r.Apps {
			_, _ = fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", a.App, a.Current.Releases, releaseReportFailed(a.Current), releaseReportRecovery(a.Current))
		}
		_ = w.Flush()
	}
	if r.Truncated {
		_, _ = fmt.Fprintln(osStdout, "\nThis account released more than one report reads; the oldest releases are missing. Use --app or fewer --days.")
	}
}

func releaseReportFailed(p api.ReleaseReportPeriod) string {
	if p.FailurePercent == nil {
		return "-"
	}
	return fmt.Sprintf("%d (%.1f%%)", p.Failed, *p.FailurePercent)
}

func releaseReportRecovery(p api.ReleaseReportPeriod) string {
	if p.RecoverySeconds == nil {
		return "-"
	}
	return (time.Duration(*p.RecoverySeconds) * time.Second).String()
}
