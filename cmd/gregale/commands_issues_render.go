package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// renderIssueDetail is `debug issue get` without --json. It printed the raw
// response on production (2026-11-09) although every sibling command reads
// as text (ADR-20261110090000).
func renderIssueDetail(w io.Writer, d api.IssueDetail) {
	i := d.Issue
	_, _ = fmt.Fprintf(w, "%s\n", terminalSafe(i.Title))
	_, _ = fmt.Fprintf(w, "  ID:          %s (%s, %s)\n", i.ID, i.State, i.Environment)
	_, _ = fmt.Fprintf(w, "  Events:      %d, %d regressions\n", i.EventCount, i.RegressionCount)
	_, _ = fmt.Fprintf(w, "  Seen:        %s to %s\n", i.FirstSeenAt.UTC().Format(time.RFC3339), i.LastSeenAt.UTC().Format(time.RFC3339))
	if i.Impact24h != nil {
		if count := issueCustomerCount(*i.Impact24h); count == "unavailable" {
			_, _ = fmt.Fprintln(w, "  Customers:   attribution unavailable (no verified API consumers or tenants; https://gregale.dev/docs/issues#customer-impact)")
		} else {
			_, _ = fmt.Fprintf(w, "  Customers:   %s identified in 24h\n", count)
		}
	}
	// r118: an HTTP issue spans every route that returned its status.
	if len(d.Routes) > 1 || (len(d.Routes) == 1 && len(d.Events) > 0 && d.Events[0].SourceKind == "http") {
		_, _ = fmt.Fprintln(w, "  Routes:")
		for _, r := range d.Routes {
			_, _ = fmt.Fprintf(w, "    %-30s %d events\n", terminalSafe(r.Route), r.Events)
		}
	}
	if len(d.Events) > 0 {
		e := d.Events[0]
		_, _ = fmt.Fprintf(w, "\nLatest event %s at %s (deployment %s)\n", e.EventID, e.OccurredAt.UTC().Format(time.RFC3339), e.DeploymentID)
		_, _ = fmt.Fprintf(w, "  %s: %s\n", terminalSafe(e.ExceptionType), terminalSafe(e.Message))
		if e.DebugRequestID != "" {
			_, _ = fmt.Fprintf(w, "  Request:     %s\n", e.DebugRequestID)
		}
		for _, line := range strings.Split(strings.TrimRight(e.StackTrace, "\n"), "\n") {
			if line != "" {
				_, _ = fmt.Fprintf(w, "    %s\n", terminalSafe(line))
			}
		}
		// r144: the cause chain was only visible with --json.
		for _, cause := range e.Causes {
			_, _ = fmt.Fprintf(w, "  Caused by %s: %s\n", terminalSafe(cause.ExceptionType), terminalSafe(cause.Message))
			if len(cause.Frames) > 0 {
				f := cause.Frames[0]
				_, _ = fmt.Fprintf(w, "    at %s (%s:%d)\n", terminalSafe(f.Function), terminalSafe(f.File), f.Line)
			}
		}
		if e.CausesIncomplete {
			_, _ = fmt.Fprintln(w, "  (cause chain truncated)")
		}
		renderIssueRuntimeLogs(w, e.RuntimeLogs)
	}
	if len(d.Releases) > 0 {
		_, _ = fmt.Fprintln(w, "\nReleases:")
		for _, r := range d.Releases {
			ref := r.CommitSHA
			if ref == "" {
				ref = r.DeploymentID
			}
			_, _ = fmt.Fprintf(w, "  %s  %d events, last %s\n", ref, r.EventCount, r.LastSeenAt.UTC().Format(time.RFC3339))
		}
	}
	if d.NextEventCursor != "" {
		_, _ = fmt.Fprintf(w, "\nOlder events: --cursor %s (or --json for every field)\n", d.NextEventCursor)
	}
}

// renderIssueRuntimeLogs prints a runtime occurrence's last log lines
// (ADR-20261215205834).
func renderIssueRuntimeLogs(w io.Writer, logs *api.IssueRuntimeLogs) {
	if logs == nil {
		return
	}
	switch logs.Status {
	case api.IssueRuntimeLogsPending:
		_, _ = fmt.Fprintln(w, "  Last log lines: waiting for the log archive (a few minutes after the failure)")
	case api.IssueRuntimeLogsNone:
		_, _ = fmt.Fprintln(w, "  Last log lines: none were archived")
	default:
		_, _ = fmt.Fprintln(w, "  Last log lines:")
		for _, l := range logs.Lines {
			_, _ = fmt.Fprintf(w, "    %s %-6s %s\n", l.At.UTC().Format("15:04:05.000"), l.Stream, terminalSafe(l.Line))
		}
	}
}
