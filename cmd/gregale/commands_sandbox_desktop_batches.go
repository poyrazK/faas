package main

// `gregale sandbox desktop batches` and `schedules` (ADR-20261215080439
// amendment 10): one desktop run for each of a list of inputs, or at set
// times. They read and print as a browser run's do.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxDesktopBatchesUsage     = "usage: gregale sandbox desktop batches <create|list|get|download|cancel> [args]"
	sandboxDesktopBatchCreateUsage = "usage: gregale sandbox desktop batches create --goal TEXT --integration ID --model MODEL " +
		"--inputs JSON|@FILE|- [the flags of sandbox desktop run]"
	sandboxDesktopBatchDownloadUsage = "usage: gregale sandbox desktop batches download <batch-id> [--output-dir DIR]"
	sandboxDesktopSchedulesUsage     = "usage: gregale sandbox desktop schedules <set|list|get|rm> [args]"
	sandboxDesktopScheduleSetUsage   = "usage: gregale sandbox desktop schedules set <name> --goal TEXT --integration ID --model MODEL " +
		"--cron EXPR [--timezone ZONE] [--paused] [the flags of sandbox desktop run]"
)

var desktopRunBatches = runBatchCommands{group: "sandbox-desktop", command: "gregale sandbox desktop",
	list: (*api.Client).ListSandboxDesktopRunBatches, get: (*api.Client).GetSandboxDesktopRunBatch, cancel: (*api.Client).CancelSandboxDesktopRunBatch,
	schedules: (*api.Client).ListSandboxDesktopRunSchedules, schedule: (*api.Client).GetSandboxDesktopRunSchedule,
	deleteSchedule: (*api.Client).DeleteSandboxDesktopRunSchedule}

func cmdSandboxDesktopBatches(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case subCreate:
			return cmdSandboxDesktopBatchCreate(args[1:])
		case "download":
			return cmdSandboxDesktopBatchDownload(args[1:])
		}
		if code, ok := desktopRunBatches.read(args); ok {
			return code
		}
	}
	PrintUsage(os.Stderr, sandboxDesktopBatchesUsage, "sandbox-desktop")
	return 1
}

func cmdSandboxDesktopSchedules(args []string) int {
	if len(args) > 0 {
		if args[0] == "set" {
			return cmdSandboxDesktopScheduleSet(args[1:])
		}
		if code, ok := desktopRunBatches.readSchedules(args); ok {
			return code
		}
	}
	PrintUsage(os.Stderr, sandboxDesktopSchedulesUsage, "sandbox-desktop")
	return 1
}

// sandboxDesktopLaterRun fills req from the flags that need work, for a run
// that starts later. The caller validates it.
func sandboxDesktopLaterRun(req *api.SandboxDesktopOneCallRunRequest, f sandboxDesktopRunFlags) (err error) {
	if f.schema != "" {
		if req.Schema, err = readExtractSchema(f.schema, os.Stdin); err != nil {
			return fmt.Errorf("--schema: %w", err)
		}
	}
	return sandboxDesktopRunSession(req, f)
}

func cmdSandboxDesktopBatchCreate(args []string) int {
	flags, positional := splitArgsForFlags(args, "record")
	var req api.SandboxDesktopRunBatchRequest
	var f sandboxDesktopRunFlags
	fs := newFlagSet("sandbox desktop batches create", flag.ContinueOnError)
	addSandboxDesktopRunFlags(fs, &req.Run, &f)
	inputs := fs.String("inputs", "", "a JSON array with an object for each run: inline, @FILE, or - for stdin. Their values fill {{name}} in the goal")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *inputs == "" || req.Run.Goal == "" || req.Run.IntegrationID == "" || req.Run.Model == "" {
		PrintUsage(os.Stderr, sandboxDesktopBatchCreateUsage, "sandbox-desktop")
		return 1
	}
	if f.schema == "-" && *inputs == "-" {
		printCommandValidation(os.Stderr, "--schema and --inputs cannot both read stdin\n")
		return 1
	}
	err := sandboxDesktopLaterRun(&req.Run, f)
	if err == nil {
		if req.Inputs, err = readSandboxBrowserBatchInputs(*inputs, os.Stdin); err != nil {
			err = fmt.Errorf("--inputs: %w", err)
		} else if problem := api.ValidateSandboxDesktopRunBatchCall(req); problem != "" {
			err = errors.New(problem)
		}
	}
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	ctx := context.Background()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if _, err := uploadSandboxDesktopRunFiles(ctx, client, &req.Run, f.files); err != nil {
		return printErr("Could not upload the runs' files", err)
	}
	batch, err := client.CreateSandboxDesktopRunBatch(ctx, req)
	if err != nil {
		return printErr("Could not start the batch", err)
	}
	return desktopRunBatches.started(batch)
}

// cmdSandboxDesktopBatchDownload saves each ended run's files in a directory
// named after its place in the inputs.
func cmdSandboxDesktopBatchDownload(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox desktop batches download", flag.ContinueOnError)
	dir := fs.String("output-dir", ".", "directory to save the files in, each run's under its number; made when it is missing")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *dir == "" {
		PrintUsage(os.Stderr, sandboxDesktopBatchDownloadUsage, "sandbox-desktop")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	batch, err := desktopRunBatches.readAll(ctx, client, positional[0])
	if err != nil {
		return printErr("Could not read the batch", err)
	}
	var errs []error
	saved, going := 0, 0
	for _, item := range batch.Items {
		if item.RunID == "" || !api.SandboxDesktopRunEnded(item.State) {
			if item.State == api.SandboxBrowserRunItemWaiting || item.RunID != "" {
				going++
			}
			continue
		}
		run, err := client.GetSandboxDesktopRun(ctx, item.SandboxID, item.RunID, "", 0, false)
		if err == nil {
			err = saveSandboxDesktopRunFiles(ctx, client, run, filepath.Join(*dir, strconv.Itoa(item.N)))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("run %d: %w", item.N, err))
			continue
		}
		saved += len(run.Files)
	}
	if going > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "%d runs have not ended; run this again to save their files\n", going)
	}
	if err := errors.Join(errs...); err != nil {
		return printErr("Could not save every run's files", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": batch.ID, "files": saved, "runs_not_ended": going}))
	}
	if saved == 0 {
		printEmptyResult("files", "the batch's ended runs left none in /workspace/"+api.SandboxDesktopRunFilesDir, "")
	}
	return 0
}

func cmdSandboxDesktopScheduleSet(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "paused")
	var req api.SandboxDesktopRunScheduleRequest
	var f sandboxDesktopRunFlags
	fs := newFlagSet("sandbox desktop schedules set", flag.ContinueOnError)
	addSandboxDesktopRunFlags(fs, &req.Run, &f)
	fs.StringVar(&req.Cron, "cron", "", `when to run, as a five-field cron expression such as "0 9 * * 1-5"`)
	fs.StringVar(&req.Timezone, "timezone", "", "the IANA timezone of --cron, such as Europe/Istanbul (default UTC)")
	fs.BoolVar(&req.Paused, "paused", false, "save the schedule without starting runs")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || req.Cron == "" || req.Run.Goal == "" || req.Run.IntegrationID == "" || req.Run.Model == "" {
		PrintUsage(os.Stderr, sandboxDesktopScheduleSetUsage, "sandbox-desktop")
		return 1
	}
	name := positional[0]
	err := sandboxRunScheduleRefusal(name, req.Cron, req.Timezone)
	if err == nil {
		err = sandboxDesktopLaterRun(&req.Run, f)
	}
	if err == nil {
		if problem := api.ValidateSandboxDesktopOneCallRun(&req.Run); problem != "" {
			err = errors.New(problem)
		}
	}
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	ctx := context.Background()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	files, err := uploadSandboxDesktopRunFiles(ctx, client, &req.Run, f.files)
	if err != nil {
		return printErr("Could not upload the runs' files", err)
	}
	saved, err := client.PutSandboxDesktopRunSchedule(ctx, name, req)
	if code := printSandboxBrowserScheduleResult(saved, err); code != 0 || files.ID == "" {
		return code
	}
	_, _ = fmt.Fprintf(os.Stderr, "Its files are kept until %s; runs after that fail until you set the schedule again\n", files.ExpiresAt.UTC().Format(time.RFC3339))
	return 0
}
