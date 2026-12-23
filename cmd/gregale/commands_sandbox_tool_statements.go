package main

// `gregale sandbox tool statements|finalize|invoice` (ADR-20261218142233
// §9): what grantees owe for priced calls, per month; freeze a month that
// has ended; export a statement to your own Stripe, Paddle or Lago.

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxToolStatementsUsage = "usage: gregale sandbox tool statements [--period YYYY-MM]"
	sandboxToolFinalizeUsage   = "usage: gregale sandbox tool finalize --period YYYY-MM"
	sandboxToolInvoiceUsage    = "usage: gregale sandbox tool statement export <statement-id> --customer REF [--provider stripe|paddle|lago]"
)

func cmdSandboxToolStatements(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool statements", flag.ContinueOnError)
	period := fs.String("period", "", "the month, as YYYY-MM (default: this month)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 {
		PrintUsage(os.Stderr, sandboxToolStatementsUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxToolStatements(context.Background(), *period)
	if err != nil {
		return printErr("Could not list sandbox tool statements", err)
	}
	return printSandboxToolStatements(out.Statements)
}

func cmdSandboxToolFinalize(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool finalize", flag.ContinueOnError)
	period := fs.String("period", "", "the month to finalize, as YYYY-MM; it must have ended")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *period == "" {
		PrintUsage(os.Stderr, sandboxToolFinalizeUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.FinalizeSandboxToolStatements(context.Background(), *period)
	if err != nil {
		return printErr("Could not finalize the month's sandbox tool statements", err)
	}
	return printSandboxToolStatements(out.Statements)
}

func cmdSandboxToolInvoice(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox tool invoice", flag.ContinueOnError)
	customer := fs.String("customer", "", "the grantee's customer in your billing provider (a Stripe cus_… ID, a Paddle ctm_… ID or a Lago external ID)")
	provider := fs.String("provider", "", "your connected billing provider: stripe (default), paddle or lago")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *customer == "" {
		PrintUsage(os.Stderr, sandboxToolInvoiceUsage, "sandbox-tools")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	st, err := client.InvoiceSandboxToolStatement(context.Background(), positional[0],
		api.InvoiceSandboxToolStatementRequest{Provider: *provider, Customer: *customer})
	if err != nil {
		return printErr("Could not invoice the sandbox tool statement", err)
	}
	return printSandboxToolStatements([]api.SandboxToolStatement{st})
}

func printSandboxToolStatements(statements []api.SandboxToolStatement) int {
	if jsonOutput {
		return jsonOut(writeNDJSON(statements))
	}
	if len(statements) == 0 {
		printEmptyResult("sandbox tool statements", "", "")
		return 0
	}
	for _, st := range statements {
		id := st.ID
		if id == "" {
			id = "-"
		}
		_, _ = fmt.Fprintf(osStdout, "%-36s %s %-9s %-7s %-32s %s\n", id, st.Period, st.Status, st.Grantee.Kind, st.Grantee.Label,
			formatMillicents("USD", st.TotalMillicents))
		for _, l := range st.Lines {
			_, _ = fmt.Fprintf(osStdout, "    %s@%d  %d × %s = %s\n", l.Tool, l.Version, l.Calls, formatMillicents("USD", l.PriceMillicents),
				formatMillicents("USD", l.AmountMillicents))
		}
		if inv := st.Invoice; inv != nil {
			_, _ = fmt.Fprintf(osStdout, "    invoice: %s %s %s", inv.Provider, inv.Status, inv.InvoiceID)
			if inv.PaymentStatus != "" {
				_, _ = fmt.Fprintf(osStdout, " (%s)", inv.PaymentStatus)
			}
			_, _ = fmt.Fprintln(osStdout)
		}
	}
	return 0
}
