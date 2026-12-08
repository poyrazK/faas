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

	"github.com/onebox-faas/faas/pkg/sandboxreport"
)

func cmdSandboxJobCompare(args []string) int {
	const usage = "usage: gregale sandbox job compare <before-id> <after-id> [--junit PATH]"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job compare", flag.ContinueOnError)
	path := fs.String("junit", "", "compare this JUnit XML path in both saved artifacts")
	flags, ids := splitArgsForFlags(args)
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 2 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	if flagSet(fs, "junit") {
		if err := sandboxreport.ValidatePath(*path); err != nil {
			return printErr("Invalid JUnit report path", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	comparison, err := sandboxreport.CompareJobs(ctx, ids[0], ids[1], *path, client.GetSandboxJob, sandboxJobReportArchiveReader(client))
	if err != nil {
		return printErr("Could not compare the sandbox jobs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(comparison))
	}
	printComparedSandboxJob("Before", comparison.Before)
	printComparedSandboxJob("After", comparison.After)
	if len(comparison.SetupChanges) > 0 {
		_, _ = fmt.Fprintln(osStdout, "Recorded setup differences  "+strings.Join(comparison.SetupChanges, ", "))
	}
	if comparison.JUnit != nil {
		printSandboxJUnitComparison(comparison.JUnit)
	}
	return 0
}

func printComparedSandboxJob(label string, job sandboxreport.ComparedJob) {
	_, _ = fmt.Fprintf(osStdout, "%s  %q  %q", label, job.JobID, job.State)
	if job.ExitCode != nil {
		_, _ = fmt.Fprintf(osStdout, "  exit %d", *job.ExitCode)
	}
	if job.Signal != 0 {
		_, _ = fmt.Fprintf(osStdout, "  signal %d", job.Signal)
	}
	_, _ = fmt.Fprintln(osStdout)
	switch {
	case job.Source.SnapshotID != "":
		_, _ = fmt.Fprintf(osStdout, "  Snapshot  %q\n", job.Source.SnapshotID)
	case job.Source.Repository != "" || job.Source.CommitSHA != "":
		_, _ = fmt.Fprintf(osStdout, "  Source  %q", job.Source.Repository)
		if job.Source.CommitSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "  commit %q", job.Source.CommitSHA)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if job.Template != "" || job.TemplateBuildID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Template  %q  build %q\n", job.Template, job.TemplateBuildID)
	}
	if network := job.Network; network != nil {
		_, _ = fmt.Fprintf(osStdout, "  Network  %q", network.Mode)
		if len(network.Allow) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  allow %q", network.Allow)
		}
		if len(network.Deny) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  deny %q", network.Deny)
		}
		if network.EgressProxy != "" {
			_, _ = fmt.Fprintf(osStdout, "  proxy %q", network.EgressProxy)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if job.Failure != nil {
		_, _ = fmt.Fprintf(osStdout, "  Failure  %q in %q\n", job.Failure.Code, job.Failure.Phase)
	}
	for _, phase := range job.Phases {
		_, _ = fmt.Fprintf(osStdout, "  %q", phase.Name)
		if phase.DurationMS != nil {
			_, _ = fmt.Fprintf(osStdout, "  %s", time.Duration(*phase.DurationMS)*time.Millisecond)
		} else {
			_, _ = fmt.Fprint(osStdout, "  duration unavailable")
		}
		if phase.Outcome != "" {
			_, _ = fmt.Fprintf(osStdout, "  %q", phase.Outcome)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}

func printSandboxJUnitComparison(report *sandboxreport.JUnitComparison) {
	_, _ = fmt.Fprintf(osStdout, "JUnit  %q\n", report.Path)
	printComparedSandboxReport("Before", report.Before)
	printComparedSandboxReport("After", report.After)
	if report.Delta == nil {
		return
	}
	d := report.Delta
	_, _ = fmt.Fprintf(osStdout, "  Change  %+d tests, %+d passed, %+d failed, %+d errored, %+d skipped\n",
		d.Tests, d.Passed, d.Failed, d.Errors, d.Skipped)
	_, _ = fmt.Fprintf(osStdout, "  Test identities  %s\n", report.CaseSet)
	for _, test := range report.CaseChanges {
		_, _ = fmt.Fprintf(osStdout, "  %q", test.Name)
		if test.Class != "" {
			_, _ = fmt.Fprintf(osStdout, "  class %q", test.Class)
		}
		if test.Suite != "" {
			_, _ = fmt.Fprintf(osStdout, "  suite %q", test.Suite)
		}
		_, _ = fmt.Fprintf(osStdout, "  %s → %s\n", test.Before, test.After)
	}
	if report.CaseChangesTruncated {
		_, _ = fmt.Fprintln(osStdout, "  Additional test changes were omitted.")
	}
}

func printComparedSandboxReport(label string, report sandboxreport.ComparedReport) {
	if report.Counts == nil {
		_, _ = fmt.Fprintf(osStdout, "  %s  %s (%q)\n", label, report.Status, report.Code)
		return
	}
	counts := report.Counts
	_, _ = fmt.Fprintf(osStdout, "  %s  %d tests, %d passed, %d failed, %d errored, %d skipped\n",
		label, counts.Tests, counts.Passed, counts.Failed, counts.Errors, counts.Skipped)
}
