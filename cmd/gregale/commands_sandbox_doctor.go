package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/sandboxdoctor"
)

const sandboxDoctorUsage = "usage: gregale sandbox session doctor <id> [--probe anthropic]"

func cmdSandboxSessionDoctor(args []string) int {
	fs := newFlagSet("sandbox session doctor", flag.ContinueOnError)
	probe := fs.String("probe", "", "check Anthropic HTTPS reachability from the guest")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*probe != "" && *probe != sandboxdoctor.ProviderAnthropic) {
		PrintUsage(os.Stderr, sandboxDoctorUsage, "sandbox-sessions")
		return 1
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := sandboxdoctor.Inspect(ctx, client, id.String(), *probe)
	if err != nil {
		return printErr("Could not diagnose the sandbox", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		printSandboxDoctor(report)
	}
	if report.Ready() {
		return 0
	}
	return 1
}

func printSandboxDoctor(r sandboxdoctor.Report) {
	_, _ = fmt.Fprintf(osStdout, "Sandbox %s is %s\n", r.Session.ID, r.Session.State)
	if r.Session.Availability != r.Session.State {
		_, _ = fmt.Fprintf(osStdout, "Availability %s\n", r.Session.Availability)
	}
	if r.Session.ExpiresAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Expiry %s\n", r.Session.ExpiresAt.Format(time.RFC3339))
	}
	if r.Session.Outcome != nil {
		_, _ = fmt.Fprintf(osStdout, "Outcome %s %s\n", r.Session.Outcome.Code, r.Session.Outcome.Message)
	}
	if r.Session.Next != "" {
		_, _ = fmt.Fprintln(osStdout, r.Session.Next)
	}
	_, _ = fmt.Fprintf(osStdout, "Egress mode %s\n", r.Egress.Mode)
	if len(r.Egress.Allow) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Allowed domains %s\n", strings.Join(r.Egress.Allow, ", "))
	}
	if len(r.Egress.Deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Denied domains %s\n", strings.Join(r.Egress.Deny, ", "))
	}
	for _, entry := range r.Egress.RecentDenials {
		_, _ = fmt.Fprintf(osStdout, "Refused %s (%s) at %s\n", entry.Domain, entry.Refused, entry.FirstSeen.Format(time.RFC3339))
	}
	if r.Egress.Note != "" {
		_, _ = fmt.Fprintln(osStdout, r.Egress.Note)
	}
	if r.Docker != nil {
		printSandboxDoctorDocker(*r.Docker)
	}
	if r.Probe != nil {
		_, _ = fmt.Fprintln(osStdout, r.Probe.Summary)
		if r.Probe.Next != "" {
			_, _ = fmt.Fprintln(osStdout, r.Probe.Next)
		}
	}
}

func printSandboxDoctorDocker(d sandboxdoctor.Docker) {
	_, _ = fmt.Fprintln(osStdout, d.Summary)
	if d.Next != "" {
		_, _ = fmt.Fprintln(osStdout, d.Next)
	}
	if len(d.LogTail) > 0 {
		_, _ = fmt.Fprintln(osStdout, "End of dockerd.log:")
		for _, line := range d.LogTail {
			_, _ = fmt.Fprintf(osStdout, "  %s\n", line)
		}
	}
}
