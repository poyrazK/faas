package main

// `gregale sandbox network policy` manages named network policies
// (ADR-20261230143000): egress rules the account names once and gives to web
// sessions with --policy. Saving one again reaches the sessions on it.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxNetworkPolicyUsage     = "usage: gregale sandbox network policy <list|get|set|rm>"
	sandboxNetworkPolicyListUsage = "usage: gregale sandbox network policy list"
	sandboxNetworkPolicyGetUsage  = "usage: gregale sandbox network policy get <name>"
	sandboxNetworkPolicySetUsage  = "usage: gregale sandbox network policy set <name> [--allow RULE]... [--deny RULE]... [--report-only] [--upload-limit SIZE]"
	sandboxNetworkPolicyRmUsage   = "usage: gregale sandbox network policy delete <name>"
)

func cmdSandboxNetworkPolicy(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxNetworkPolicyUsage, "sandbox-network-policy")
		return 1
	}
	rest := args[1:]
	switch args[0] {
	case subList:
		if len(rest) != 0 {
			PrintUsage(os.Stderr, sandboxNetworkPolicyListUsage, "sandbox-network-policy")
			return 1
		}
		return sandboxNetworkPolicyList()
	case subGet:
		if len(rest) != 1 {
			PrintUsage(os.Stderr, sandboxNetworkPolicyGetUsage, "sandbox-network-policy")
			return 1
		}
		return sandboxNetworkPolicyGet(rest[0])
	case "set":
		return sandboxNetworkPolicySet(rest)
	case subRm:
		if len(rest) != 1 {
			PrintUsage(os.Stderr, sandboxNetworkPolicyRmUsage, "sandbox-network-policy")
			return 1
		}
		return sandboxNetworkPolicyRm(rest[0])
	}
	PrintUsage(os.Stderr, sandboxNetworkPolicyUsage, "sandbox-network-policy")
	return 1
}

func sandboxNetworkPolicyList() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.SandboxNetworkPolicies(context.Background())
	if err != nil {
		return printErr("Could not list network policies", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No network policies. Make one with: gregale sandbox network policy set <name> --allow github.com")
		return 0
	}
	for _, p := range list.Items {
		printSandboxNetworkPolicy(p)
	}
	return 0
}

func sandboxNetworkPolicyGet(name string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.SandboxNetworkPolicy(context.Background(), name)
	if err != nil {
		return printErr("Could not read the network policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	printSandboxNetworkPolicy(p)
	return 0
}

func sandboxNetworkPolicySet(args []string) int {
	flags, positional := splitArgsForFlags(args, "report-only")
	fs := newFlagSet("sandbox network policy set", flag.ContinueOnError)
	var allow, deny multiFlag
	fs.Var(&allow, "allow", "allow a rule: a domain, domain:port, or a public range with an optional :port (repeatable)")
	fs.Var(&deny, "deny", "deny a domain or a public range on every port (repeatable)")
	reportOnly := fs.Bool("report-only", false, "do not enforce the rules: the traffic log marks what they would have refused")
	uploadLimit := fs.String("upload-limit", "", sandboxUploadLimitShort)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxNetworkPolicySetUsage, "sandbox-network-policy")
		return 1
	}
	name := positional[0]
	if !api.ValidSandboxNetworkPolicyName(name) {
		printCommandValidation(os.Stderr, "the policy name must be 1-63 lowercase letters, digits and dashes, starting with a letter or digit, and not \"none\"\n")
		return 1
	}
	if len(allow)+len(deny) == 0 && *uploadLimit == "" {
		printCommandValidation(os.Stderr, "give --allow, --deny or --upload-limit; `gregale sandbox network policy delete %s` deletes the policy\n", name)
		return 1
	}
	if problem := sandboxEgressPolicyRules(allow, deny); problem != "" && len(allow)+len(deny) > 0 {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	req := api.PutSandboxNetworkPolicyRequest{Allow: allow, Deny: deny}
	if *uploadLimit != "" {
		var err error
		if req.UploadLimitMB, err = sandboxUploadLimitFlag(*uploadLimit); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
	}
	if *reportOnly {
		req.Enforcement = api.SandboxEnforcementReport
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.PutSandboxNetworkPolicy(context.Background(), name, req)
	if err != nil {
		return printErr("Could not save the network policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	PrintOK(osStdout, "Network policy %s saved at revision %d", p.Name, p.Revision)
	printSandboxNetworkPolicy(p)
	return 0
}

func sandboxNetworkPolicyRm(name string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxNetworkPolicy(context.Background(), name); err != nil {
		return printErr("Could not delete the network policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"name": name, "deleted": true}))
	}
	PrintOK(osStdout, "Network policy %s deleted", name)
	return 0
}

func printSandboxNetworkPolicy(p api.SandboxNetworkPolicy) {
	mode := ""
	if p.Enforcement == api.SandboxEnforcementReport {
		mode = ", report only"
	}
	_, _ = fmt.Fprintf(osStdout, "%s (revision %d%s)\n", p.Name, p.Revision, mode)
	if len(p.Allow) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  allow %s\n", strings.Join(p.Allow, ", "))
	} else {
		_, _ = fmt.Fprintln(osStdout, "  allow (any name the deny rules leave)")
	}
	if len(p.Deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  deny  %s\n", strings.Join(p.Deny, ", "))
	}
	if p.UploadLimitMB > 0 {
		_, _ = fmt.Fprintf(osStdout, "  each sends at most %s to the internet\n", sandboxUploadLimitText(p.UploadLimitMB))
	}
	_, _ = fmt.Fprintf(osStdout, "  used by %d sandboxes", p.Sandboxes.Active)
	if p.Sandboxes.Pending > 0 {
		_, _ = fmt.Fprintf(osStdout, ", %d still to take these rules", p.Sandboxes.Pending)
	}
	_, _ = fmt.Fprintln(osStdout)
}
