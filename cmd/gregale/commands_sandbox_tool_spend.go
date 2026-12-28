package main

// `gregale sandbox tool spend-cap set|delete` and `billing-policy
// get|set|delete` (ADR-20261218142233 amendment 4): bound what other
// accounts' calls cost you, and refuse the ones that do not pay.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxToolSpendCapSetUsage         = "usage: gregale sandbox tool spend-cap set <name> <usd>"
	sandboxToolSpendCapDeleteUsage      = "usage: gregale sandbox tool spend-cap delete <name>"
	sandboxToolBillingPolicyUsage       = "usage: gregale sandbox tool billing-policy get"
	sandboxToolBillingPolicySetUsage    = "usage: gregale sandbox tool billing-policy set --block-overdue-after-days N"
	sandboxToolBillingPolicyDeleteUsage = "usage: gregale sandbox tool billing-policy delete"
)

func cmdSandboxToolSpendCapSet(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, sandboxToolSpendCapSetUsage, "sandbox-tools")
		return 1
	}
	amount, err := parseUSDMillicents(args[1])
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if amount == 0 {
		printCommandValidation(os.Stderr, "the cap must be above zero; revoke the tool's grants to stop its calls, or remove the cap with `gregale sandbox tool spend-cap delete %s`\n", args[0])
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	t, err := client.SetSandboxToolSpendCap(context.Background(), args[0], api.SetSandboxToolSpendCapRequest{MonthlyMillicents: amount})
	if err != nil {
		return printErr("Could not set the sandbox tool's spend cap", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(t))
	}
	printSandboxToolSpend(t)
	return 0
}

func cmdSandboxToolSpendCapDelete(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, sandboxToolSpendCapDeleteUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxToolSpendCap(context.Background(), args[0]); err != nil {
		return printErr("Could not remove the sandbox tool's spend cap", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "removed the monthly spend cap of %s\n", args[0])
	}
	return 0
}

// printSandboxToolSpend shows a tool's cap and what other accounts' calls
// cost this month.
func printSandboxToolSpend(t api.SandboxTool) {
	limit := "none"
	if t.SpendCapMillicents > 0 {
		limit = formatMillicents("USD", t.SpendCapMillicents) + "/month"
	}
	_, _ = fmt.Fprintf(osStdout, "spend cap: %s\n", limit)
	if s := t.GranteeSpend; s != nil {
		_, _ = fmt.Fprintf(osStdout, "granted calls in %s: %s", s.Period, formatMillicents("USD", s.SpentMillicents))
		if s.HeldMillicents > 0 {
			_, _ = fmt.Fprintf(osStdout, ", up to %s more for calls not measured yet", formatMillicents("USD", s.HeldMillicents))
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}

func cmdSandboxToolBillingPolicy(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, sandboxToolBillingPolicyUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.GetSandboxToolBillingPolicy(context.Background())
	if err != nil {
		return printErr("Could not read the sandbox tool billing policy", err)
	}
	return printSandboxToolBillingPolicy(p)
}

func cmdSandboxToolBillingPolicySet(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool billing-policy set", flag.ContinueOnError)
	days := fs.Int("block-overdue-after-days", -1, "days past the due date before calls are refused (0 refuses at once)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *days < 0 {
		PrintUsage(os.Stderr, sandboxToolBillingPolicySetUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.PutSandboxToolBillingPolicy(context.Background(), api.PutSandboxToolBillingPolicyRequest{BlockOverdueAfterDays: days})
	if err != nil {
		return printErr("Could not set the sandbox tool billing policy", err)
	}
	return printSandboxToolBillingPolicy(p)
}

func cmdSandboxToolBillingPolicyDelete(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, sandboxToolBillingPolicyDeleteUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxToolBillingPolicy(context.Background()); err != nil {
		return printErr("Could not remove the sandbox tool billing policy", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintln(osStdout, "removed: overdue invoices no longer refuse grantees")
	}
	return 0
}

func printSandboxToolBillingPolicy(p api.SandboxToolBillingPolicy) int {
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	_, _ = fmt.Fprintf(osStdout, "calls are refused %d days after a statement invoice's due date\n", p.BlockOverdueAfterDays)
	for _, b := range p.Blocked {
		_, _ = fmt.Fprintf(osStdout, "refused: %-7s %-32s %s due %s %s\n", b.Grantee.Kind, b.Grantee.Label, b.Period,
			b.DueAt.UTC().Format(time.DateOnly), formatMillicents("USD", b.TotalMillicents))
	}
	return 0
}
