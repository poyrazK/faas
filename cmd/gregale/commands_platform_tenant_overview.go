package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const platformTenantOverviewUsage = "usage: gregale api tenant overview (--id UUID | --external-ref REF) [--month YYYY-MM]"

// cmdPlatformTenantOverview prints one customer's Customer 360 view
// (ADR-20261209093623).
func cmdPlatformTenantOverview(verb string, args []string) (handled bool, code int) {
	if verb == "ranking" {
		return true, cmdPlatformTenantRanking(args)
	}
	if verb != "overview" {
		return false, 0
	}
	fs := newFlagSet("platform-tenants overview", flag.ContinueOnError)
	id := fs.String("id", "", "platform tenant UUID")
	ref := fs.String("external-ref", "", "the customer's external reference, instead of --id")
	month := fs.String("month", "", "UTC month (default: this month)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 1
	}
	if fs.NArg() != 0 || (*id == "") == (*ref == "") {
		PrintUsage(osStderr, platformTenantOverviewUsage, "platform-tenants")
		return true, 1
	}
	if *month != "" {
		if _, err := time.Parse("2006-01", *month); err != nil {
			PrintUsage(osStderr, platformTenantOverviewUsage, "platform-tenants")
			return true, 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return true, printErr("Not logged in", err)
	}
	key := *id
	if *ref != "" {
		key = "ref:" + *ref
	}
	out, err := client.GetCustomer360(context.Background(), key, *month)
	if err != nil {
		return true, printErr("Customer overview failed", err)
	}
	if jsonOutput {
		return true, jsonOut(writeJSON(out))
	}
	printCustomer360(out)
	return true, 0
}

func printCustomer360(out api.Customer360Response) {
	c := out.Customer
	_, _ = fmt.Fprintf(osStdout, "%s (%s) · %s · ref %s\n", c.Name, c.ID, c.Status, c.ExternalRef)
	_, _ = fmt.Fprintf(osStdout, "Period %s – %s\n", out.PeriodStart.Format(time.DateOnly), out.PeriodEnd.Format(time.RFC3339))
	if p := out.Identity.Plan; p != nil {
		_, _ = fmt.Fprintf(osStdout, "Plan %s since %s\n", firstNonEmpty(p.Name, p.PlanID), p.EffectiveFrom.Format(time.DateOnly))
	}
	_, _ = fmt.Fprintf(osStdout, "Linked: %d consumers, %d surfaces\n\n", len(out.Identity.Consumers), len(out.Identity.Surfaces))

	_, _ = fmt.Fprintf(osStdout, "Usage: %d requests, %d errors, %d ms compute\n", out.Usage.Requests, out.Usage.Errors, out.Usage.ComputeMS)
	_, _ = fmt.Fprintf(osStdout, "Revenue: %s\n", formatMillicents(out.Billing.Currency, out.Billing.RevenueMillicents))
	_, _ = fmt.Fprintf(osStdout, "Estimated cost: %s\n", formatMillicents(out.Cost.Currency, out.Cost.CostMillicents))
	if out.Cost.MarginMillicents != nil {
		_, _ = fmt.Fprintf(osStdout, "Margin: %s\n", formatMillicents(out.Cost.Currency, *out.Cost.MarginMillicents))
	}
	if len(out.Usage.Apps) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "APP\tREQUESTS\tERRORS\tERROR RATE (APP)\tHEALTH\tEST. COST")
		for _, a := range out.Usage.Apps {
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s (%s)\t%s\t%s\n", firstNonEmpty(a.AppName, a.AppID), a.Requests, a.Errors,
				formatBasisPoints(a.Health.ErrorRateBasisPoints), formatBasisPoints(a.Health.AppErrorRateBasisPoints), a.Health.Verdict,
				formatMillicents(out.Cost.Currency, a.CostMillicents))
		}
		_ = tw.Flush()
	}
	if len(out.Flags) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "FLAG\tPROJECT/ENV\tVALUE\tREASON")
		for _, f := range out.Flags {
			key := f.Key
			if f.Experiment {
				key += " (experiment)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s/%s\t%v\t%s\n", key, f.Project, f.Environment, f.Value, firstNonEmpty(f.RuleID, f.Reason))
		}
		_ = tw.Flush()
	}
	if len(out.Issues) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ISSUE\tAPP\tSTATE\tEVENTS\tLAST\tTITLE")
		for _, i := range out.Issues {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", i.ID, firstNonEmpty(i.AppName, i.AppID), i.State, i.Events,
				i.LastEventAt.Format(time.RFC3339), i.Title)
		}
		_ = tw.Flush()
	}
	if len(out.Timeline) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nTimeline:")
		for _, e := range out.Timeline {
			_, _ = fmt.Fprintf(osStdout, "  %s  %-18s %s\n", e.At.Format(time.RFC3339), e.Kind, e.Summary)
		}
	}
	if len(out.Unavailable) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nUnavailable: %v\n", out.Unavailable)
	}
}
