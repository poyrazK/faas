package main

// `gregale sandbox preview policy` reads, replaces and clears the account's
// default IP allowlist of sandbox ports (ADR-20261224140700 §2): a client
// must be on it to reach any preview, live view, desktop or public TCP port.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxPreviewPolicyUsage      = "usage: gregale sandbox preview policy <get|set|clear>"
	sandboxPreviewPolicyGetUsage   = "usage: gregale sandbox preview policy get"
	sandboxPreviewPolicySetUsage   = "usage: gregale sandbox preview policy set --allow-ip RANGE [--allow-ip RANGE]..."
	sandboxPreviewPolicyClearUsage = "usage: gregale sandbox preview policy clear"
	sandboxPreviewPolicyDoc        = "sandbox-preview-policy"
)

func cmdSandboxPreviewPolicy(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxPreviewPolicyUsage, sandboxPreviewPolicyDoc)
		return 1
	}
	switch args[0] {
	case subGet:
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxPreviewPolicyGetUsage, sandboxPreviewPolicyDoc)
			return 1
		}
		return sandboxPreviewPolicyRun(nil)
	case "set":
		return cmdSandboxPreviewPolicySet(args[1:])
	case "clear":
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxPreviewPolicyClearUsage, sandboxPreviewPolicyDoc)
			return 1
		}
		return sandboxPreviewPolicyRun(&api.SandboxPreviewPolicy{})
	}
	PrintUsage(os.Stderr, sandboxPreviewPolicyUsage, sandboxPreviewPolicyDoc)
	return 1
}

func cmdSandboxPreviewPolicySet(args []string) int {
	fs := newFlagSet("sandbox preview policy set", flag.ContinueOnError)
	var allow multiFlag
	fs.Var(&allow, "allow-ip", "an IPv4 or IPv6 address or CIDR range that may reach sandbox ports (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || fs.NArg() != 0 {
		PrintUsage(os.Stderr, sandboxPreviewPolicySetUsage, sandboxPreviewPolicyDoc)
		return 1
	}
	if len(allow) == 0 {
		printCommandValidation(os.Stderr, "give --allow-ip; `gregale sandbox preview policy clear` removes the restriction\n")
		return 1
	}
	if _, err := api.ParseSandboxAllowedIPs(allow); err != nil {
		printCommandValidation(os.Stderr, "--allow-ip %v\n", err)
		return 1
	}
	return sandboxPreviewPolicyRun(&api.SandboxPreviewPolicy{AllowedIPs: allow})
}

// sandboxPreviewPolicyRun reads the policy, or replaces it with put.
func sandboxPreviewPolicyRun(put *api.SandboxPreviewPolicy) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxPreviewPolicy
	if put == nil {
		if out, err = client.SandboxPreviewPolicy(context.Background()); err != nil {
			return printErr("Could not read the sandbox preview policy", err)
		}
	} else if out, err = client.PutSandboxPreviewPolicy(context.Background(), *put); err != nil {
		return printErr("Could not change the sandbox preview policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if put != nil {
		PrintOK(osStdout, "Sandbox preview policy saved; running sessions take it within seconds")
	}
	if len(out.AllowedIPs) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No account IP allowlist: each sandbox port's own list, if any, decides who reaches it.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "  allow %s\n", strings.Join(out.AllowedIPs, ", "))
	return 0
}
