package main

// `gregale sandbox browser batches` and `schedules` (ADR-20261226110000): one
// browser run for each of a list of inputs, or at set times.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserBatchesUsage     = "usage: gregale sandbox browser batches <create|list|get|cancel> [args]"
	sandboxBrowserBatchCreateUsage = "usage: gregale sandbox browser batches create (<url> --goal TEXT --integration ID --model MODEL | --recipe NAME) " +
		"--inputs JSON|@FILE|- [the flags of sandbox browser run]"
	sandboxBrowserSchedulesUsage   = "usage: gregale sandbox browser schedules <set|list|get|rm> [args]"
	sandboxBrowserScheduleSetUsage = "usage: gregale sandbox browser schedules set <name> (<url> --goal TEXT --integration ID --model MODEL | --recipe NAME [--input K=V]...) " +
		"--cron EXPR [--timezone ZONE] [--paused] [the flags of sandbox browser run]"
)

// runBatchCommands is what the batches and schedules of browser runs and of
// desktop runs differ in; both read and print the same.
type runBatchCommands struct {
	// group is their command's group, and command how a caller types it.
	group, command string
	list           func(*api.Client, context.Context, string) (api.SandboxBrowserRunBatchList, error)
	get            func(*api.Client, context.Context, string, int, int) (api.SandboxBrowserRunBatch, error)
	cancel         func(*api.Client, context.Context, string) (api.SandboxBrowserRunBatch, error)
	schedules      func(*api.Client, context.Context) (api.SandboxBrowserRunScheduleList, error)
	schedule       func(*api.Client, context.Context, string) (api.SandboxBrowserRunSchedule, error)
	deleteSchedule func(*api.Client, context.Context, string) error
}

var browserRunBatches = runBatchCommands{group: "sandbox-browser", command: "gregale sandbox browser",
	list: (*api.Client).ListSandboxBrowserRunBatches, get: (*api.Client).GetSandboxBrowserRunBatch, cancel: (*api.Client).CancelSandboxBrowserRunBatch,
	schedules: (*api.Client).ListSandboxBrowserRunSchedules, schedule: (*api.Client).GetSandboxBrowserRunSchedule,
	deleteSchedule: (*api.Client).DeleteSandboxBrowserRunSchedule}

// read runs a batches subcommand that reads or cancels; ok is false for any
// other.
func (c runBatchCommands) read(args []string) (code int, ok bool) {
	switch sub, rest := args[0], args[1:]; {
	case sub == subList:
		return c.batchList(rest), true
	case sub == subGet && len(rest) == 1:
		return c.batchGet(rest[0]), true
	case sub == "cancel" && len(rest) == 1:
		return c.batchCancel(rest[0]), true
	}
	return 0, false
}

// readSchedules is read for a schedules subcommand.
func (c runBatchCommands) readSchedules(args []string) (code int, ok bool) {
	switch sub, rest := args[0], args[1:]; {
	case sub == subList && len(rest) == 0:
		return c.scheduleList(), true
	case sub == subGet && len(rest) == 1:
		return c.scheduleGet(rest[0]), true
	case sub == subRm && len(rest) == 1:
		return sandboxBrowserDelete("schedule", rest[0], c.deleteSchedule), true
	}
	return 0, false
}

func cmdSandboxBrowserBatches(args []string) int {
	if len(args) > 0 {
		if args[0] == subCreate {
			return cmdSandboxBrowserBatchCreate(args[1:])
		}
		if code, ok := browserRunBatches.read(args); ok {
			return code
		}
	}
	PrintUsage(os.Stderr, sandboxBrowserBatchesUsage, "sandbox-browser")
	return 1
}

// readSandboxBrowserBatchInputs reads --inputs: a JSON array of objects,
// inline, @FILE or - for stdin.
func readSandboxBrowserBatchInputs(value string, stdin io.Reader) ([]map[string]string, error) {
	r := io.Reader(strings.NewReader(value))
	switch {
	case value == "-":
		r = stdin
	case strings.HasPrefix(value, "@"):
		f, err := openCustomerFile(strings.TrimPrefix(value, "@"))
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, api.SandboxBrowserRunBatchMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > api.SandboxBrowserRunBatchMaxBytes {
		return nil, fmt.Errorf("more than %d bytes", api.SandboxBrowserRunBatchMaxBytes)
	}
	var out []map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf(`want a JSON array of objects whose values are strings, such as [{"sku":"41"},{"sku":"77"}]: %w`, err)
	}
	return out, nil
}

func cmdSandboxBrowserBatchCreate(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "skip-answer", "signed-requests")
	var req api.SandboxBrowserRunBatchRequest
	var f sandboxBrowserRunFlags
	fs := newFlagSet("sandbox browser batches create", flag.ContinueOnError)
	addSandboxBrowserRunFlags(fs, &req.Run, &f)
	inputs := fs.String("inputs", "", "a JSON array with an object for each run: inline, @FILE, or - for stdin. Their values fill the recipe's inputs, or {{name}} in the goal and the page; in a page's address write {{name:path}} or {{name:query}}, which encode the value")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || *inputs == "" || !sandboxBrowserRunNamed(req.Run, positional) {
		PrintUsage(os.Stderr, sandboxBrowserBatchCreateUsage, "sandbox-browser")
		return 1
	}
	err := sandboxBrowserRunRequest(&req.Run, f, positional)
	if err == nil {
		if req.Inputs, err = readSandboxBrowserBatchInputs(*inputs, os.Stdin); err != nil {
			err = fmt.Errorf("--inputs: %w", err)
		}
	}
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := api.ValidateSandboxBrowserRunBatchCall(req); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	batch, err := client.CreateSandboxBrowserRunBatch(context.Background(), req)
	if err != nil {
		return printErr("Could not start the batch", err)
	}
	return browserRunBatches.started(batch)
}

func (c runBatchCommands) started(batch api.SandboxBrowserRunBatch) int {
	if jsonOutput {
		return jsonOut(writeJSON(batch))
	}
	printSandboxBrowserBatch(batch)
	_, _ = fmt.Fprintf(os.Stderr, "Read its results with: %s batches get %s\n", c.command, batch.ID)
	return 0
}

func (c runBatchCommands) batchList(args []string) int {
	fs := newFlagSet("sandbox batches list", flag.ContinueOnError)
	schedule := fs.String("schedule", "", "only the runs this schedule started")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		PrintUsage(os.Stderr, "usage: "+c.command+" batches list [--schedule NAME]", c.group)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := c.list(client, context.Background(), *schedule)
	if err != nil {
		return printErr("Could not list batches", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Batches))
	}
	if len(out.Batches) == 0 {
		printEmptyResult("run batches", "", c.command+" batches create --help")
	}
	for _, b := range out.Batches {
		printSandboxBrowserBatch(b)
	}
	return 0
}

// sandboxBrowserBatchPage keeps a page of the largest answers under what the
// API client reads at once.
const sandboxBrowserBatchPage = 20

// readAll reads a batch with all its items.
func (c runBatchCommands) readAll(ctx context.Context, client *api.Client, id string) (api.SandboxBrowserRunBatch, error) {
	batch, err := c.get(client, ctx, id, 0, sandboxBrowserBatchPage)
	for err == nil && batch.NextAfter > 0 {
		var page api.SandboxBrowserRunBatch
		if page, err = c.get(client, ctx, id, batch.NextAfter, sandboxBrowserBatchPage); err == nil {
			page.Items = append(batch.Items, page.Items...)
			batch = page
		}
	}
	return batch, err
}

func (c runBatchCommands) batchGet(id string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	batch, err := c.readAll(context.Background(), client, id)
	if err != nil {
		return printErr("Could not read the batch", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(batch))
	}
	printSandboxBrowserBatch(batch)
	for _, item := range batch.Items {
		result := ""
		switch {
		case item.Error != nil:
			result = item.Error.Detail + " (" + item.Error.Code + ")"
		case len(item.Data) > 0:
			result = string(item.Data)
		case item.Answer != nil:
			result = *item.Answer
		}
		if item.Error == nil && item.GoalReached != nil && !*item.GoalReached {
			result = goalNotReached(item.GoalProblem)
		}
		_, _ = fmt.Fprintf(osStdout, "%4d  %-18s  %s  %s\n", item.N, item.State, oneLine(string(item.Inputs)), oneLine(result))
	}
	return 0
}

func (c runBatchCommands) batchCancel(id string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	batch, err := c.cancel(client, context.Background(), id)
	if err != nil {
		return printErr("Could not cancel the batch", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(batch))
	}
	printSandboxBrowserBatch(batch)
	return 0
}

func printSandboxBrowserBatch(b api.SandboxBrowserRunBatch) {
	_, _ = fmt.Fprintf(osStdout, "%s  %-8s  %d waiting, %d active, %d succeeded, %d failed, %d cancelled", b.ID, b.State,
		b.Runs.Waiting, b.Runs.Active, b.Runs.Succeeded, b.Runs.Failed, b.Runs.Cancelled)
	if b.Runs.GoalNotReached > 0 {
		_, _ = fmt.Fprintf(osStdout, " (%d of the succeeded did not reach the goal)", b.Runs.GoalNotReached)
	}
	if b.Schedule != "" {
		_, _ = fmt.Fprintf(osStdout, "  schedule %s", b.Schedule)
	}
	_, _ = fmt.Fprintln(osStdout)
}

func cmdSandboxBrowserSchedules(args []string) int {
	if len(args) > 0 {
		if args[0] == "set" {
			return cmdSandboxBrowserScheduleSet(args[1:])
		}
		if code, ok := browserRunBatches.readSchedules(args); ok {
			return code
		}
	}
	PrintUsage(os.Stderr, sandboxBrowserSchedulesUsage, "sandbox-browser")
	return 1
}

func cmdSandboxBrowserScheduleSet(args []string) int {
	flags, positional := splitArgsForFlags(args, "record", "skip-answer", "signed-requests", "paused")
	var req api.SandboxBrowserRunScheduleRequest
	var f sandboxBrowserRunFlags
	fs := newFlagSet("sandbox browser schedules set", flag.ContinueOnError)
	addSandboxBrowserRunFlags(fs, &req.Run, &f)
	fs.Var(&f.inputs, "input", "the recipe's input K=V (repeatable)")
	fs.StringVar(&req.Cron, "cron", "", `when to run, as a five-field cron expression such as "0 9 * * 1-5"`)
	fs.StringVar(&req.Timezone, "timezone", "", "the IANA timezone of --cron, such as Europe/Istanbul (default UTC)")
	fs.BoolVar(&req.Paused, "paused", false, "save the schedule without starting runs")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) == 0 || req.Cron == "" || !sandboxBrowserRunNamed(req.Run, positional[1:]) {
		PrintUsage(os.Stderr, sandboxBrowserScheduleSetUsage, "sandbox-browser")
		return 1
	}
	name := positional[0]
	if err := sandboxRunScheduleRefusal(name, req.Cron, req.Timezone); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if err := sandboxBrowserRunRequest(&req.Run, f, positional[1:]); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := api.ValidateSandboxBrowserRunCall(&req.Run); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return printSandboxBrowserScheduleResult(client.PutSandboxBrowserRunSchedule(context.Background(), name, req))
}

// sandboxRunScheduleRefusal says why no schedule takes the name and time.
func sandboxRunScheduleRefusal(name, cron, timezone string) error {
	if !api.ValidSandboxBrowserRunScheduleName(name) {
		return errors.New("the schedule's name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit")
	}
	if problem := api.ValidateSandboxBrowserRunCron(cron, timezone); problem != nil {
		return errors.New(problem.Detail)
	}
	return nil
}

func (c runBatchCommands) scheduleGet(name string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return printSandboxBrowserScheduleResult(c.schedule(client, context.Background(), name))
}

func printSandboxBrowserScheduleResult(s api.SandboxBrowserRunSchedule, err error) int {
	if err != nil {
		return printErr("The schedule request failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	printSandboxBrowserSchedule(s)
	return 0
}

func (c runBatchCommands) scheduleList() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := c.schedules(client, context.Background())
	if err != nil {
		return printErr("Could not list schedules", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Schedules))
	}
	if len(out.Schedules) == 0 {
		printEmptyResult("run schedules", "", c.command+" schedules set --help")
	}
	for _, s := range out.Schedules {
		printSandboxBrowserSchedule(s)
	}
	return 0
}

func printSandboxBrowserSchedule(s api.SandboxBrowserRunSchedule) {
	next := "paused"
	if s.NextRunAt != nil {
		next = "next " + s.NextRunAt.UTC().Format(time.RFC3339)
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s  %s (%s)  %s\n", s.Name, s.Cron, s.Timezone, next)
	if s.LastError != "" {
		_, _ = fmt.Fprintf(osStdout, "  the last due run did not start: %s\n", s.LastError)
	}
}
