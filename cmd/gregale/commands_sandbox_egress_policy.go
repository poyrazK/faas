package main

// `gregale sandbox egress policy` reads, replaces and clears the account's
// default web-mode egress policy (ADR-20261117091026 §1, rule forms
// ADR-20261211105334): the rules every web session admitted afterwards
// starts under, and the bound its own rules must stay inside.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxEgressPolicyUsage      = "usage: gregale sandbox egress policy <get|set|clear>"
	sandboxEgressPolicyGetUsage   = "usage: gregale sandbox egress policy get"
	sandboxEgressPolicySetUsage   = "usage: gregale sandbox egress policy set [--allow RULE]... [--deny RULE]..."
	sandboxEgressPolicyClearUsage = "usage: gregale sandbox egress policy clear"
)

func cmdSandboxEgressPolicy(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxEgressPolicyUsage, "sandbox-egress-policy")
		return 1
	}
	switch args[0] {
	case subGet:
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxEgressPolicyGetUsage, "sandbox-egress-policy")
			return 1
		}
		return sandboxEgressPolicyRun(nil)
	case "set":
		return cmdSandboxEgressPolicySet(args[1:])
	case "clear":
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxEgressPolicyClearUsage, "sandbox-egress-policy")
			return 1
		}
		return sandboxEgressPolicyRun(&api.SandboxEgressPolicy{})
	}
	PrintUsage(os.Stderr, sandboxEgressPolicyUsage, "sandbox-egress-policy")
	return 1
}

func cmdSandboxEgressPolicySet(args []string) int {
	fs := newFlagSet("sandbox egress policy set", flag.ContinueOnError)
	var allow, deny multiFlag
	fs.Var(&allow, "allow", "allow a rule: a domain, domain:port, or a public range with an optional :port (repeatable)")
	fs.Var(&deny, "deny", "deny a domain or a public range on every port (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || fs.NArg() != 0 {
		PrintUsage(os.Stderr, sandboxEgressPolicySetUsage, "sandbox-egress-policy")
		return 1
	}
	if len(allow)+len(deny) == 0 {
		printCommandValidation(os.Stderr, "give --allow or --deny; `gregale sandbox egress policy clear` removes the policy\n")
		return 1
	}
	if problem := sandboxEgressPolicyRules(allow, deny); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	return sandboxEgressPolicyRun(&api.SandboxEgressPolicy{Allow: allow, Deny: deny})
}

// sandboxEgressPolicyRules checks the rules' forms before the request; the
// server still decides the plan gate and the platform's refusals.
func sandboxEgressPolicyRules(allow, deny []string) string {
	for _, set := range []struct {
		flag  string
		rules []string
	}{{"--allow", allow}, {"--deny", deny}} {
		if len(set.rules) > api.SandboxEgressRulesMax {
			return fmt.Sprintf("%s takes at most %d rules", set.flag, api.SandboxEgressRulesMax)
		}
		for _, s := range set.rules {
			r, err := api.ParseSandboxEgressRule(s)
			if err != nil {
				return fmt.Sprintf("%s %q: %v", set.flag, s, err)
			}
			if set.flag == "--deny" && r.Port != 0 {
				return fmt.Sprintf("--deny %q names a port; a deny rule closes its name or range on every port", s)
			}
		}
	}
	return ""
}

// sandboxEgressPolicyRun reads the policy, or replaces it with put.
func sandboxEgressPolicyRun(put *api.SandboxEgressPolicy) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxEgressPolicy
	if put == nil {
		out, err = client.SandboxEgressPolicy(context.Background())
	} else {
		out, err = client.PutSandboxEgressPolicy(context.Background(), *put)
	}
	if err != nil {
		if put == nil {
			return printErr("Could not read the sandbox egress policy", err)
		}
		return printErr("Could not change the sandbox egress policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if put != nil {
		PrintOK(osStdout, "Sandbox egress policy saved; web sessions started from now on take it")
	}
	printSandboxEgressPolicy(out)
	return 0
}

func printSandboxEgressPolicy(p api.SandboxEgressPolicy) {
	if len(p.Allow)+len(p.Deny) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No account egress policy: each web session's own rules decide what it reaches.")
		return
	}
	if len(p.Allow) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  allow %s\n", strings.Join(p.Allow, ", "))
	} else {
		_, _ = fmt.Fprintln(osStdout, "  allow (any name the deny rules leave)")
	}
	if len(p.Deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  deny  %s\n", strings.Join(p.Deny, ", "))
	}
}
