package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxreport"
)

func cmdSandboxJobReport(args []string) int {
	const usage = "usage: gregale sandbox job report <id> --junit PATH"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job report", flag.ContinueOnError)
	path := fs.String("junit", "", "JUnit XML file relative to the saved artifact directory")
	flags, ids := splitArgsForFlags(args)
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	if err := sandboxreport.ValidatePath(*path); err != nil {
		return printErr("Invalid JUnit report path", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	job, err := client.GetSandboxJob(ctx, ids[0])
	if err != nil {
		return printErr("Could not read the sandbox job", err)
	}
	summary, err := sandboxreport.SummarizeJUnit(ctx, job, *path, sandboxJobReportArchiveReader(client))
	if err != nil {
		return printErr("Could not summarize the JUnit report", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(summary))
	}
	_, _ = fmt.Fprintf(osStdout, "Job %q  %q", summary.JobID, summary.JobState)
	if summary.ExitCode != nil {
		_, _ = fmt.Fprintf(osStdout, "  exit %d", *summary.ExitCode)
	}
	if summary.Signal != 0 {
		_, _ = fmt.Fprintf(osStdout, "  signal %d", summary.Signal)
	}
	_, _ = fmt.Fprintln(osStdout)
	counts := summary.Counts
	_, _ = fmt.Fprintf(osStdout, "JUnit %q  %d tests, %d passed, %d failed, %d errored, %d skipped\n",
		summary.Path, counts.Tests, counts.Passed, counts.Failed, counts.Errors, counts.Skipped)
	for _, failure := range summary.Failures {
		_, _ = fmt.Fprintf(osStdout, "  %s  %q", failure.Kind, failure.Name)
		if failure.Class != "" {
			_, _ = fmt.Fprintf(osStdout, "  class %q", failure.Class)
		}
		if failure.Suite != "" {
			_, _ = fmt.Fprintf(osStdout, "  suite %q", failure.Suite)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if summary.Truncated {
		_, _ = fmt.Fprintln(osStdout, "Some failure details were shortened or omitted.")
	}
	return 0
}

func sandboxJobReportArchiveReader(client *Client) sandboxreport.VerifiedArchiveReader {
	return func(ctx context.Context, receipt api.PersistSandboxWorkspaceResponse, read func(io.Reader, int64) error) error {
		link, err := sandboxArchiveLink(ctx, client, &receipt)
		if err != nil {
			return err
		}
		return readCLISandboxArchive(ctx, client, link, func(r io.Reader) error {
			return read(r, sandboxTransferMaxBytes())
		})
	}
}
