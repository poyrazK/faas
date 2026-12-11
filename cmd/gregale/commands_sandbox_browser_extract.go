package main

// Structured extraction (ADR-20261210083758): `gregale sandbox browser
// extract` has a model read the session's page through one of the account's
// AI gateway integrations and prints the JSON it answered, which matches the
// caller's schema.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBrowserExtractUsage = "usage: gregale sandbox browser data extract <sandbox-id> --integration ID --model MODEL " +
	"--schema JSON|@FILE|- [--instruction TEXT] [--selector CSS]"

func cmdSandboxBrowserExtract(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser extract", flag.ContinueOnError)
	var e api.SandboxBrowserExtract
	fs.StringVar(&e.IntegrationID, "integration", "", "the AI gateway integration the model is called through (gregale ai integration list)")
	fs.StringVar(&e.Model, "model", "", "the model to ask, as the integration's provider names it")
	schema := fs.String("schema", "", "the answer's JSON Schema: inline JSON, @FILE, or - for stdin; its top level is an object")
	fs.StringVar(&e.Instruction, "instruction", "", "what to extract, in words (default: the schema's descriptions)")
	fs.StringVar(&e.Selector, "selector", "", "read only the elements this CSS selector matches (default: the whole page)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || e.IntegrationID == "" || e.Model == "" || *schema == "" {
		PrintUsage(os.Stderr, sandboxBrowserExtractUsage, "sandbox-browser")
		return 1
	}
	raw, err := readExtractSchema(*schema, os.Stdin)
	if err != nil {
		printCommandValidation(os.Stderr, "--schema: %v\n", err)
		return 1
	}
	e.Schema = raw
	if problem := api.ValidateSandboxBrowserExtract(api.SandboxBrowserActionExtract, &e); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return printSandboxExtract(context.Background(), client, positional[0], e)
}

// readExtractSchema reads --schema: inline JSON, @FILE, or - for stdin.
func readExtractSchema(value string, stdin io.Reader) (json.RawMessage, error) {
	var data []byte
	var err error
	switch {
	case value == "-":
		data, err = io.ReadAll(io.LimitReader(stdin, int64(api.SandboxBrowserExtractSchemaMaxBytes)+1))
	case strings.HasPrefix(value, "@"):
		data, err = os.ReadFile(strings.TrimPrefix(value, "@"))
	default:
		data = []byte(value)
	}
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	if !json.Valid(data) {
		return nil, errors.New("not JSON")
	}
	return json.RawMessage(data), nil
}

// printSandboxExtract runs the extract action and prints its data, or the
// whole result with --json.
func printSandboxExtract(ctx context.Context, client *api.Client, id string, e api.SandboxBrowserExtract) int {
	res, err := sandboxActionEnd(ctx, client, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionExtract, Extract: &e})
	if err != nil {
		return printErr("Could not extract from the page", extractFailure(err))
	}
	var out api.SandboxBrowserExtracted
	if err := json.Unmarshal(res.Result, &out); err != nil || len(out.Data) == 0 {
		return printErr("Could not extract from the page", errors.New("the action answered an unreadable result"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"sandbox_id": id, "seq": res.Seq, "data": out.Data, "url": out.URL, "title": out.Title,
			"page_truncated": out.PageTruncated, "integration_id": out.IntegrationID, "model": out.Model,
			"ai_request_id": out.AIRequestID, "usage": out.Usage}))
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, out.Data, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(out.Data)
	}
	_, _ = fmt.Fprintln(osStdout, pretty.String())
	if out.PageTruncated {
		_, _ = fmt.Fprintf(os.Stderr, "The page was longer than %d characters; the model read its start. Narrow it with --selector.\n",
			api.SandboxBrowserExtractPageMaxChars)
	}
	return 0
}

// extractFailure reads a failed extract's {code, detail} as its words.
func extractFailure(err error) error {
	var f api.SandboxBrowserExtractFailed
	if json.Unmarshal([]byte(err.Error()), &f) == nil && f.Code != "" {
		return fmt.Errorf("%s (%s)", f.Detail, f.Code)
	}
	return err
}
