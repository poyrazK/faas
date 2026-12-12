package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// cmdIssueCustomers is `gregale debug issue customers <list|link|unlink>`
// (ADR-20261209093623 slice 4): the customers linked to an issue, whom the
// issue.resolved event names when it is fixed.
func cmdIssueCustomers(args []string) int {
	usage := "usage: gregale debug issue customers <list|link|unlink> --app SLUG --issue UUID [--customer ID|ref:EXTERNAL_REF ...] [--affected]"
	if len(args) == 0 {
		PrintUsage(os.Stderr, usage, "issues")
		return 1
	}
	if args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, usage, "issues")
		return 0
	}
	action := args[0]
	fs := newFlagSet("issues customers", flag.ContinueOnError)
	app := fs.String("app", "", "app slug")
	issue := fs.String("issue", "", "issue UUID")
	var customers repeatedFlag
	fs.Var(&customers, "customer", "customer tenant UUID or ref:EXTERNAL_REF (repeatable)")
	affected := fs.Bool("affected", false, "link every verified customer the issue has hurt so far")
	flags, pos := normalizeDebugFlagArgs(args[1:], map[string]bool{"app": true, "issue": true, "customer": true})
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	id, err := uuid.Parse(*issue)
	if *app == "" || len(pos) != 0 || err != nil || id == uuid.Nil || action != "list" && action != "link" && action != "unlink" {
		PrintUsage(os.Stderr, usage, "issues")
		return 1
	}
	if err := issueCustomerFlagsFit(action, customers, *affected); err != nil {
		return printErr("Invalid issue customer flags", err)
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch action {
	case "list":
		out, err := c.ListIssueCustomers(ctx, *app, id.String())
		if err != nil {
			return printErr("Could not list issue customers", err)
		}
		return printIssueCustomers(out)
	case "link":
		out, err := c.LinkIssueCustomers(ctx, *app, id.String(), api.LinkIssueCustomersRequest{Customers: customers, Affected: *affected})
		if err != nil {
			return printErr("Could not link customers", err)
		}
		return printIssueCustomers(out)
	default:
		if err := c.UnlinkIssueCustomer(ctx, *app, id.String(), customers[0]); err != nil {
			return printErr("Could not unlink the customer", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"unlinked": true, "customer": customers[0]}))
		}
		_, _ = fmt.Fprintf(osStdout, "Unlinked %s.\n", customers[0])
	}
	return 0
}

// issueCustomerFlagsFit checks which flags an action takes.
func issueCustomerFlagsFit(action string, customers []string, affected bool) error {
	for _, name := range customers {
		if err := api.ValidateIssueCustomerName(name); err != nil {
			return err
		}
	}
	switch action {
	case "list":
		if len(customers) > 0 || affected {
			return errors.New("list takes no --customer or --affected")
		}
	case "link":
		return api.LinkIssueCustomersRequest{Customers: customers, Affected: affected}.Validate()
	case "unlink":
		if len(customers) != 1 || affected {
			return errors.New("unlink takes exactly one --customer")
		}
	}
	return nil
}

func printIssueCustomers(out api.IssueCustomerLinks) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.Added > 0 {
		_, _ = fmt.Fprintf(osStdout, "Linked %d customer(s).\n", out.Added)
	}
	if out.Skipped > 0 {
		_, _ = fmt.Fprintf(osStdout, "Skipped %d affected customer(s): the issue is at its limit of %d.\n", out.Skipped, out.Limit)
	}
	if len(out.Customers) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No customers are linked to this issue.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%d of %d customers linked to issue %s:\n", len(out.Customers), out.Limit, out.IssueID)
	for _, l := range out.Customers {
		_, _ = fmt.Fprintf(osStdout, "  %s\t%s\t%s\t%s\t%s\n", l.CustomerID, previewReportText(l.ExternalRef), previewReportText(l.Name), l.Source, l.LinkedAt.Format("2006-01-02"))
	}
	return 0
}
