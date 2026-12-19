package main

// `gregale sandbox tool grant|grants|revoke|granted` (ADR-20261218142233
// §7): let another account or org call a tool, list and revoke those
// grants, and list the tools granted to this account.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxToolGrantUsage = "usage: gregale sandbox tool grant <name> --to EMAIL|ORG --calls-per-day N [--min-version N] [--max-version N] [--expires-in-days N]"

// cmdSandboxToolGrant grants a tool to an account (by email) or an org (by
// slug); the owner pays for the grantee's calls.
func cmdSandboxToolGrant(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool grant", flag.ContinueOnError)
	to := fs.String("to", "", "the account's email or the org's slug")
	perDay := fs.Int("calls-per-day", 0, "the most calls a day the grantee may make; you pay for them")
	minVersion := fs.Int("min-version", 0, "the first version the grantee may call (default 1)")
	maxVersion := fs.Int("max-version", 0, "the last version the grantee may call (default: every later one)")
	days := fs.Int("expires-in-days", 0, fmt.Sprintf("how long the grant lasts (default %d)", api.SandboxToolGrantDaysDefault))
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *to == "" || *perDay < 1 {
		PrintUsage(os.Stderr, sandboxToolGrantUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	g, err := client.GrantSandboxTool(context.Background(), positional[0], api.GrantSandboxToolRequest{Grantee: *to,
		MinVersion: *minVersion, MaxVersion: *maxVersion, CallsPerDay: *perDay, ExpiresInDays: *days})
	if err != nil {
		return printErr("Could not grant the sandbox tool", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(g))
	}
	printSandboxToolGrant(g)
	return 0
}

func printSandboxToolGrant(g api.SandboxToolGrant) {
	_, _ = fmt.Fprintf(osStdout, "%-36s %-7s %-32s versions %-8s %6d/day  until %s\n", g.ID, g.Grantee.Kind, g.Grantee.Label,
		sandboxToolGrantRange(g.MinVersion, g.MaxVersion), g.CallsPerDay, g.ExpiresAt.UTC().Format(time.RFC3339))
}

func sandboxToolGrantRange(lo, hi int) string {
	if hi == 0 {
		return fmt.Sprintf("%d+", lo)
	}
	return fmt.Sprintf("%d-%d", lo, hi)
}

func cmdSandboxToolGrants(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool grants <name>", "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxToolGrants(context.Background(), args[0])
	if err != nil {
		return printErr("Could not list the sandbox tool's grants", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Grants))
	}
	if len(out.Grants) == 0 {
		printEmptyResult("grants", "", "gregale sandbox tool grant "+args[0]+" --to EMAIL --calls-per-day 100")
		return 0
	}
	for _, g := range out.Grants {
		printSandboxToolGrant(g)
	}
	return 0
}

func cmdSandboxToolRevoke(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool revoke <name> <grant-id>", "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.RevokeSandboxToolGrant(context.Background(), args[0], args[1]); err != nil {
		return printErr("Could not revoke the grant", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "revoked grant %s of %s; calls already queued still run\n", args[1], args[0])
	}
	return 0
}

func cmdSandboxToolGranted(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox tool granted", "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListGrantedSandboxTools(context.Background())
	if err != nil {
		return printErr("Could not list granted sandbox tools", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Tools))
	}
	if len(out.Tools) == 0 {
		printEmptyResult("granted sandbox tools", "", "")
		return 0
	}
	for _, t := range out.Tools {
		latest := "-"
		if t.Version > 0 {
			latest = fmt.Sprintf("@%d", t.Version)
		}
		_, _ = fmt.Fprintf(osStdout, "%-48s %-6s versions %-8s %6d/day  until %s\n", t.Name, latest,
			sandboxToolGrantRange(t.MinVersion, t.MaxVersion), t.CallsPerDay, t.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return 0
}
