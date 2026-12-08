package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

type sandboxJobPatchExport struct {
	api.SandboxJobPatch
	Output string `json:"output,omitempty"`
}

func cmdSandboxJobPatch(args []string) int {
	const usage = "usage: gregale sandbox job patch export <id> --out PATH"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job patch", flag.ContinueOnError)
	out := fs.String("out", "", "save the Git patch to a new local file")
	flags, ids := splitArgsForFlags(args)
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 || *out == "" {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	id, err := uuid.Parse(ids[0])
	if err != nil {
		return printErr("Invalid sandbox job ID", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := client.GetSandboxJobPatch(ctx, id.String(), false)
	if err != nil {
		return printErr("Could not compare the sandbox job sources", err)
	}
	if result.JobID != id.String() || result.Preview {
		return printErr("Could not export the sandbox job patch", errors.New("the patch receipt did not match the requested job"))
	}
	return exportSandboxJobPatch(ctx, *out, result)
}

func exportSandboxJobPatch(ctx context.Context, output string, report api.SandboxJobPatch) int {
	patch := report.Patch
	report.Patch = ""
	view := sandboxJobPatchExport{SandboxJobPatch: report}
	if !report.Complete {
		if jsonOutput {
			if code := jsonOut(writeJSON(view)); code != 0 {
				return code
			}
			return 1
		}
		for _, change := range report.Files {
			if change.Format != "text" {
				_, _ = fmt.Fprintf(osStderr, "  %q  %s\n", change.Path, change.Format)
			}
		}
		if report.PatchTruncated {
			_, _ = fmt.Fprintln(osStderr, "The diff exceeds the patch size limit.")
		}
		return printErr("Could not export a complete patch", fmt.Errorf("%d changed files, %d unsupported", report.ChangedFiles, report.UnsupportedFiles))
	}
	if report.ChangedFiles > 0 {
		if patch == "" {
			return printErr("Could not export the sandbox job patch", errors.New("the server returned changed files without a patch"))
		}
		if err := ctx.Err(); err != nil {
			return printErr("Could not save the sandbox job patch", err)
		}
		root, err := os.OpenRoot(filepath.Dir(output))
		if err != nil {
			return printErr("Could not open the patch destination", err)
		}
		defer func() { _ = root.Close() }()
		if err := linkPrivateFileAt(root, filepath.Base(output), ".gregale-sandbox-patch-", []byte(patch)); err != nil {
			return printErr("Could not save the sandbox job patch", err)
		}
		view.Output = output
	}
	if jsonOutput {
		return jsonOut(writeJSON(view))
	}
	if view.Output == "" {
		_, _ = fmt.Fprintln(osStdout, "No source file changes.")
	} else {
		_, _ = fmt.Fprintf(osStdout, "Saved patch for %d changed files to %q.\n", report.ChangedFiles, output)
		if report.BaseCommit != "" {
			_, _ = fmt.Fprintf(osStdout, "Base commit %q.\n", report.BaseCommit)
		} else if report.BaseSnapshotID != "" {
			_, _ = fmt.Fprintf(osStdout, "Base snapshot %q.\n", report.BaseSnapshotID)
		}
	}
	return 0
}
