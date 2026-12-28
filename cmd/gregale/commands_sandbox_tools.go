package main

// `gregale sandbox tool` (ADR-20261218142233): publish a sandbox session's
// disk as a versioned tool other agents call, call it, then list, read and
// delete tools.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxToolsUsage       = "usage: gregale sandbox tool <publish|call|history|list|get|rm|price|spend-cap-set|spend-cap-delete|grant|grants|revoke|granted|statements|finalize|invoice|billing-policy|billing-policy-set|billing-policy-delete> [args]"
	sandboxToolPublishUsage = "usage: gregale sandbox tool publish <session-id> --name NAME (--entrypoint FILE | --command CMD) --description TEXT --schema FILE --example NAME=FILE... [--output-schema FILE] [--timeout D] [--price USD] [--no-wait] [--wait-timeout D]"
	sandboxToolWaitDefault  = 30 * time.Minute
	sandboxToolCallUsage    = "usage: gregale sandbox tool call <name|owner.name>[@N] (--input FILE | --input-json JSON | --input - ) [--key KEY] [--no-wait] [--wait-timeout D]"
	// sandboxToolCallWait is the server-side wait of each poll, below the
	// client's request timeout.
	sandboxToolCallWait = 20
)

func cmdSandboxTools(args []string) int {
	parent, _ := lookupCliCommand("sandbox-tools")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxToolsUsage, "sandbox-tools")
		return 1
	}
	switch args[0] {
	case "publish":
		return cmdSandboxToolPublish(args[1:])
	case "call":
		return cmdSandboxToolCall(args[1:])
	case "history":
		return cmdSandboxToolHistory(args[1:])
	case subList:
		return cmdSandboxToolList(args[1:])
	case subGet:
		return cmdSandboxToolGet(args[1:])
	case subRm:
		return cmdSandboxToolRm(args[1:])
	case "price":
		return cmdSandboxToolPrice(args[1:])
	case "spend-cap-set":
		return cmdSandboxToolSpendCapSet(args[1:])
	case "spend-cap-delete":
		return cmdSandboxToolSpendCapDelete(args[1:])
	case "billing-policy":
		return cmdSandboxToolBillingPolicy(args[1:])
	case "billing-policy-set":
		return cmdSandboxToolBillingPolicySet(args[1:])
	case "billing-policy-delete":
		return cmdSandboxToolBillingPolicyDelete(args[1:])
	case "grant":
		return cmdSandboxToolGrant(args[1:])
	case "grants":
		return cmdSandboxToolGrants(args[1:])
	case "revoke":
		return cmdSandboxToolRevoke(args[1:])
	case "granted":
		return cmdSandboxToolGranted(args[1:])
	case "statements":
		return cmdSandboxToolStatements(args[1:])
	case "finalize":
		return cmdSandboxToolFinalize(args[1:])
	case "invoice":
		return cmdSandboxToolInvoice(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox tool subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-tools", parent, args[0])
}

// cmdSandboxToolPublish publishes the session's disk as the tool's next
// version and, unless --no-wait, waits until it is ready or failed.
func cmdSandboxToolPublish(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("sandbox tool publish", flag.ContinueOnError)
	name := fs.String("name", "", "the tool's name: a lowercase letter, then lowercase letters, digits, '-' or '_'")
	entrypoint := fs.String("entrypoint", "", "the file under /workspace a call runs; its extension picks the interpreter")
	command := fs.String("command", "", "the command a call runs in /workspace, split on spaces (instead of --entrypoint)")
	description := fs.String("description", "", "what the tool does, for the agents that choose it")
	schema := fs.String("schema", "", "JSON Schema file of the tool's input (an object)")
	outputSchema := fs.String("output-schema", "", "JSON Schema file of the tool's result (an object)")
	timeout := fs.Duration("timeout", 0, "how long one call may run (default 60s, within the plan)")
	price := fs.String("price", "", "US dollars another account pays you per succeeded call (default free)")
	noWait := fs.Bool("no-wait", false, "return once publishing starts")
	waitTimeout := fs.Duration("wait-timeout", sandboxToolWaitDefault, "maximum time to wait")
	var exampleArgs multiFlag
	fs.Var(&exampleArgs, "example", "NAME=FILE: an input publishing runs (repeatable, at least one)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *name == "" || *schema == "" || len(exampleArgs) == 0 {
		PrintUsage(os.Stderr, sandboxToolPublishUsage, "sandbox-tools")
		return 1
	}
	req, err := sandboxToolPublishRequest(positional[0], *name, *entrypoint, *command, *description, *schema, *outputSchema,
		exampleArgs, *timeout)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if *price != "" {
		if req.PriceMillicents, err = parseUSDMillicents(*price); err != nil {
			printCommandValidation(os.Stderr, "--price: %v\n", err)
			return 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	res, err := client.PublishSandboxTool(ctx, req)
	if err != nil {
		return printErr("Could not publish the sandbox tool", err)
	}
	v := res.Version
	if !*noWait {
		if v, err = waitSandboxToolVersion(ctx, client, *name, v.N, *waitTimeout); err != nil {
			printSandboxToolVersion(*name, v)
			return printErr("The tool version did not become ready", err)
		}
	}
	return printSandboxToolVersion(*name, v)
}

// sandboxToolPublishRequest reads the schema and example files into a
// publish request.
func sandboxToolPublishRequest(session, name, entrypoint, command, description, schemaPath, outputPath string,
	exampleArgs []string, timeout time.Duration) (api.PublishSandboxToolRequest, error) {
	req := api.PublishSandboxToolRequest{SandboxID: session, Name: name, Entrypoint: entrypoint, Description: description,
		TimeoutSec: int(timeout / time.Second), Command: strings.Fields(command)}
	if timeout%time.Second != 0 {
		return req, errors.New("--timeout must be whole seconds")
	}
	var err error
	if req.InputSchema, err = readJSONFile("--schema", schemaPath); err != nil {
		return req, err
	}
	if outputPath != "" {
		if req.OutputSchema, err = readJSONFile("--output-schema", outputPath); err != nil {
			return req, err
		}
	}
	for _, arg := range exampleArgs {
		exName, file, ok := strings.Cut(arg, "=")
		if !ok || exName == "" || file == "" {
			return req, fmt.Errorf("--example %q: give NAME=FILE", arg)
		}
		input, err := readJSONFile("--example "+exName, file)
		if err != nil {
			return req, err
		}
		req.Examples = append(req.Examples, api.SandboxToolExample{Name: exName, Input: input})
	}
	return req, nil
}

func readJSONFile(flagName, path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the caller names the file.
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagName, err)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("%s: %s is not JSON", flagName, path)
	}
	return json.RawMessage(data), nil
}

// sandboxToolPoll is how often a publish waits; tests shorten it.
var sandboxToolPoll = 2 * time.Second

// waitSandboxToolVersion polls a version until it is no longer publishing.
func waitSandboxToolVersion(ctx context.Context, client *api.Client, name string, n int, timeout time.Duration) (api.SandboxToolVersion, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		v, err := client.GetSandboxToolVersion(ctx, name, n)
		if err != nil {
			return v, err
		}
		switch v.State {
		case api.SandboxToolReady:
			return v, nil
		case api.SandboxToolFailed:
			msg := "failed"
			if v.Error != nil {
				msg = v.Error.Code + ": " + v.Error.Message
			}
			return v, errors.New(msg)
		}
		select {
		case <-ctx.Done():
			return v, fmt.Errorf("still publishing (%s) after %s; read it later with gregale sandbox tool get %s", v.Step, timeout, name)
		case <-time.After(sandboxToolPoll):
		}
	}
}

func printSandboxToolVersion(name string, v api.SandboxToolVersion) int {
	if jsonOutput {
		return jsonOut(writeJSON(v))
	}
	_, _ = fmt.Fprintf(osStdout, "tool:     %s@%d\nstate:    %s\n", name, v.N, v.State)
	if v.Step != "" {
		_, _ = fmt.Fprintf(osStdout, "step:     %s\n", v.Step)
	}
	_, _ = fmt.Fprintf(osStdout, "command:  %s\ntimeout:  %ds\nprice:    %s\nsource:   %s\n", strings.Join(v.Command, " "), v.TimeoutSec,
		sandboxToolPrice(v.PriceMillicents), v.SourceID)
	for _, r := range v.Results {
		status := "passed"
		if !r.Passed {
			status = "FAILED: " + r.Error
		}
		_, _ = fmt.Fprintf(osStdout, "example:  %s %s (%d ms)\n", r.Name, status, r.DurationMS)
		if !r.Passed && r.StderrTail != "" {
			_, _ = fmt.Fprintf(osStdout, "  stderr: %s\n", strings.ReplaceAll(strings.TrimSpace(r.StderrTail), "\n", "\n          "))
		}
	}
	if v.Error != nil {
		_, _ = fmt.Fprintf(osStdout, "error:    %s %s\n", v.Error.Code, v.Error.Message)
	}
	return 0
}

func cmdSandboxToolList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool list", "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxTools(context.Background())
	if err != nil {
		return printErr("Could not list sandbox tools", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Tools))
	}
	if len(out.Tools) == 0 {
		printEmptyResult("sandbox tools", "", "gregale sandbox tool publish <session-id> --name NAME --entrypoint main.py ...")
		return 0
	}
	for _, t := range out.Tools {
		latest := "-"
		if t.LatestN > 0 {
			latest = fmt.Sprintf("@%d", t.LatestN)
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %-6s %s\n", t.Name, latest, t.CreatedAt.UTC().Format(time.RFC3339))
	}
	return 0
}

func cmdSandboxToolGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool get <name>", "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	t, err := client.GetSandboxTool(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the sandbox tool", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(t))
	}
	for i, v := range t.Versions {
		if i > 0 {
			_, _ = fmt.Fprintln(osStdout)
		}
		printSandboxToolVersion(t.Name, v)
	}
	if len(t.Versions) == 0 {
		_, _ = fmt.Fprintf(osStdout, "tool:     %s (no versions)\n", t.Name)
	}
	if t.SpendCapMillicents > 0 || t.GranteeSpend != nil {
		printSandboxToolSpend(t)
	}
	return 0
}

func cmdSandboxToolRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool delete <name>[@N]", "sandbox-tools")
		return 1
	}
	name, n, err := sandboxToolRef(args[0])
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if n > 0 {
		// One version goes; the tool, its grants and its other versions stay.
		if err := client.DeleteSandboxToolVersion(context.Background(), name, n); err != nil {
			return printErr("Could not delete the sandbox tool version", err)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "deleted sandbox tool %s version %d\n", name, n)
		}
		return 0
	}
	if err := client.DeleteSandboxTool(context.Background(), name); err != nil {
		return printErr("Could not delete the sandbox tool", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "deleted sandbox tool %s and its versions\n", name)
	}
	return 0
}

// cmdSandboxToolCall calls a tool with one input and, unless --no-wait,
// prints its result: the output object, or the tool's error (exit 1).
func cmdSandboxToolCall(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("sandbox tool call", flag.ContinueOnError)
	inputFile := fs.String("input", "", "JSON file of the input; - reads stdin")
	inputJSON := fs.String("input-json", "", "the input as inline JSON")
	key := fs.String("key", "", "Idempotency-Key: a repeated call with the same key answers with the first call")
	noWait := fs.Bool("no-wait", false, "return once the call is queued")
	waitTimeout := fs.Duration("wait-timeout", 15*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*inputFile == "") == (*inputJSON == "") {
		PrintUsage(os.Stderr, sandboxToolCallUsage, "sandbox-tools")
		return 1
	}
	name, version, err := sandboxToolRef(positional[0])
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	input, err := sandboxToolCallInput(*inputFile, *inputJSON)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout)
	defer cancel()
	wait := sandboxToolCallWait
	if *noWait {
		wait = 0
	}
	call, err := client.CallSandboxTool(ctx, name, api.CallSandboxToolRequest{Input: input, Version: version}, *key, wait)
	if err != nil {
		return printErr("Could not call the sandbox tool", err)
	}
	for !*noWait && !call.Done() {
		if call, err = client.GetSandboxToolCall(ctx, name, call.ID, sandboxToolCallWait); err != nil {
			return printErr("Could not read the sandbox tool call", err)
		}
	}
	return printSandboxToolCall(client.BaseURL(), call)
}

// sandboxToolRef splits name[@N].
func sandboxToolRef(ref string) (string, int, error) {
	name, n, pinned := strings.Cut(ref, "@")
	if !pinned {
		return name, 0, nil
	}
	version, err := strconv.Atoi(n)
	if err != nil || version < 1 {
		return "", 0, fmt.Errorf("%q: give a tool as NAME or NAME@N with N a version from 1", ref)
	}
	return name, version, nil
}

func sandboxToolCallInput(file, inline string) (json.RawMessage, error) {
	var data []byte
	switch {
	case inline != "":
		data = []byte(inline)
	case file == "-":
		var err error
		if data, err = io.ReadAll(io.LimitReader(os.Stdin, int64(api.SandboxToolInputMaxBytes)+1)); err != nil {
			return nil, fmt.Errorf("--input -: %w", err)
		}
	default:
		raw, err := readJSONFile("--input", file)
		return raw, err
	}
	if !json.Valid(data) {
		return nil, errors.New("the input is not JSON")
	}
	return json.RawMessage(data), nil
}

func printSandboxToolCall(base string, c api.SandboxToolCall) int {
	if c.Files != nil && c.Files.URL != "" && strings.HasPrefix(c.Files.URL, "/") {
		c.Files.URL = strings.TrimRight(base, "/") + c.Files.URL
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(c)); code != 0 || c.State != api.SandboxToolCallFailed {
			return code
		}
		return 1
	}
	switch c.State {
	case api.SandboxToolCallSucceeded:
		var pretty bytes.Buffer
		if json.Indent(&pretty, c.Output, "", "  ") != nil {
			pretty.Reset()
			pretty.Write(c.Output)
		}
		_, _ = fmt.Fprintln(osStdout, pretty.String())
		printSandboxToolCallFiles(c.Files)
		if c.Charged {
			_, _ = fmt.Fprintf(osStderr, "charged: %s\n", formatMillicents("USD", c.PriceMillicents))
		}
		return 0
	case api.SandboxToolCallFailed:
		msg := "failed"
		if c.Error != nil {
			msg = c.Error.Code + ": " + c.Error.Message
		}
		if c.StderrTail != "" {
			msg += "\nstderr:\n" + strings.TrimRight(c.StderrTail, "\n")
		}
		return printErr(fmt.Sprintf("%s@%d failed", c.Tool, c.Version), errors.New(msg))
	}
	_, _ = fmt.Fprintf(osStdout, "call:     %s\ntool:     %s@%d\nstate:    %s\n", c.ID, c.Tool, c.Version, c.State)
	return 0
}

// printSandboxToolCallFiles names the call's file archive on stderr, so
// stdout stays the result object.
func printSandboxToolCallFiles(f *api.SandboxToolCallFiles) {
	if f == nil {
		return
	}
	link := f.URL
	if link == "" {
		link = "(expired)"
	}
	_, _ = fmt.Fprintf(os.Stderr, "files: %d bytes (tar of %s), until %s\n  %s\n", f.Bytes, api.SandboxToolFilesDir,
		f.ExpiresAt.UTC().Format(time.RFC3339), link)
}
