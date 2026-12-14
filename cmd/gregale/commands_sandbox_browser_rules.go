package main

// `gregale sandbox browser rules` (ADR-20261214102716 §3, §6): read, set or
// clear a browser session's request rules (block, modify, mock).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBrowserRulesUsage = "usage: gregale sandbox browser rules <get|set|clear> <sandbox-id> [--file FILE|-] [--block TYPES]"

func cmdSandboxBrowserRules(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser rules", flag.ContinueOnError)
	file := fs.String("file", "", "set: the rules, a JSON list or {request_rules, block_resource_types} (- reads stdin)")
	block := fs.String("block", "", "set: block these resource types, comma-separated (e.g. image,media,font)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || !slices.Contains([]string{"get", "set", "clear"}, positional[0]) {
		PrintUsage(os.Stderr, sandboxBrowserRulesUsage, "sandbox-browser")
		return 1
	}
	op, id := positional[0], positional[1]
	if op != "set" && (*file != "" || *block != "") {
		printCommandValidation(os.Stderr, "--file and --block go with set\n")
		return 1
	}
	var rules api.SandboxBrowserRequestRules
	if op == "set" {
		var err error
		if rules, err = sandboxRequestRulesInput(*file, *block, os.Stdin); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
		if rules.Empty() {
			printCommandValidation(os.Stderr, "set needs --file or --block; use clear to remove every rule\n")
			return 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var view api.SandboxBrowserRequestRulesView
	switch op {
	case "get":
		view, err = client.GetSandboxBrowserRequestRules(ctx, id)
	default:
		view, err = client.SetSandboxBrowserRequestRules(ctx, id, rules)
	}
	if err != nil {
		return printErr("Could not "+op+" the request rules", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(view))
	}
	printRequestRules(op, view)
	return 0
}

// sandboxRequestRulesInput reads --file (a JSON rule list, or the whole
// {request_rules, block_resource_types} object) and --block.
func sandboxRequestRulesInput(file, block string, stdin io.Reader) (api.SandboxBrowserRequestRules, error) {
	var out api.SandboxBrowserRequestRules
	if file != "" {
		var raw []byte
		var err error
		if file == "-" {
			raw, err = io.ReadAll(io.LimitReader(stdin, int64(2*api.SandboxBrowserRequestRulesMaxBytes+1)))
		} else {
			raw, err = os.ReadFile(file)
		}
		if err != nil {
			return out, fmt.Errorf("read the rules: %w", err)
		}
		trimmed := strings.TrimSpace(string(raw))
		switch {
		case strings.HasPrefix(trimmed, "["):
			err = json.Unmarshal(raw, &out.RequestRules)
		case strings.HasPrefix(trimmed, "{"):
			err = json.Unmarshal(raw, &out)
		default:
			err = errors.New("not JSON")
		}
		if err != nil {
			return out, fmt.Errorf("the rules file is a JSON list of rules or {request_rules, block_resource_types}: %w", err)
		}
	}
	if block != "" {
		for _, t := range strings.Split(block, ",") {
			if t = strings.TrimSpace(t); t != "" {
				out.BlockResourceTypes = append(out.BlockResourceTypes, t)
			}
		}
	}
	if p := api.ValidateSandboxBrowserRequestRules(out); p != nil {
		return out, errors.New(strings.ReplaceAll(p.Detail, "block_resource_types", "--block"))
	}
	return out, nil
}

func printRequestRules(op string, v api.SandboxBrowserRequestRulesView) {
	hits := map[string]int64{}
	for _, h := range v.Hits {
		hits[h.ID] = h.Hits
	}
	if v.Empty() {
		_, _ = fmt.Fprintln(osStdout, "No request rules.")
	}
	for _, r := range v.Effective() {
		target := r.URL
		if len(r.ResourceTypes) > 0 {
			target = strings.TrimSpace(target + " [" + strings.Join(r.ResourceTypes, ",") + "]")
		}
		line := fmt.Sprintf("%-16s %-6s %s", r.ID, r.Action, target)
		if n, ok := hits[r.ID]; ok {
			line += fmt.Sprintf("  (%d hits)", n)
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	if op != "get" && v.AppliedRevision < v.Revision {
		_, _ = fmt.Fprintln(osStdout, "Stored; the browser takes them once its queued actions are done.")
	}
}
