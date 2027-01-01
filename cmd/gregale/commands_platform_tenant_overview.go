package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const platformTenantOverviewUsage = "usage: gregale api tenant overview (--id UUID | --external-ref REF) [--month YYYY-MM] [--user SUB]"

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
	user := fs.String("user", "", "one end user's activity: their token's sub claim (sent only as a SHA-256 hash)")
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
	out, err := client.GetCustomer360User(context.Background(), key, *month, *user)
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
	_, _ = fmt.Fprintf(osStdout, "Linked: %d consumers, %d surfaces\n", len(out.Identity.Consumers), len(out.Identity.Surfaces))
	printCustomer360Health(out.HealthScore)
	printCustomer360Upgrade(out.UpgradeSignal)
	printCustomer360Outreach(out.Outreach)
	_, _ = fmt.Fprintln(osStdout)

	_, _ = fmt.Fprintf(osStdout, "Usage: %d requests, %d errors, %d ms compute\n", out.Usage.Requests, out.Usage.Errors, out.Usage.ComputeMS)
	_, _ = fmt.Fprintf(osStdout, "Revenue: %s\n", formatMillicents(out.Billing.Currency, out.Billing.RevenueMillicents))
	_, _ = fmt.Fprintf(osStdout, "Estimated cost: %s\n", formatMillicents(out.Cost.Currency, out.Cost.CostMillicents))
	if out.Cost.AICostMillicents > 0 {
		_, _ = fmt.Fprintf(osStdout, "  compute %s, AI gateway %s\n", formatMillicents(out.Cost.Currency, out.Cost.ComputeCostMillicents),
			formatMillicents(out.AI.Currency, out.Cost.AICostMillicents))
	}
	if out.Cost.AgentAICostMillicents > 0 || out.Cost.AgentComputeCostMillicents > 0 {
		_, _ = fmt.Fprintf(osStdout, "  agent runs' models %s, memory %s\n", formatMillicents(api.BillingCurrency, out.Cost.AgentAICostMillicents),
			formatMillicents(api.BillingCurrency, out.Cost.AgentComputeCostMillicents))
	}
	if out.Cost.MarginMillicents != nil {
		_, _ = fmt.Fprintf(osStdout, "Margin: %s\n", formatMillicents(out.Cost.Currency, *out.Cost.MarginMillicents))
	}
	if len(out.Usage.Apps) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "APP\tREQUESTS\tERRORS\tUSERS (AFFECTED)\tERROR RATE (APP)\tHEALTH\tEST. COST")
		for _, a := range out.Usage.Apps {
			users := "-"
			if a.Users > 0 {
				users = fmt.Sprintf("%d (%d)", a.Users, a.AffectedUsers)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s (%s)\t%s\t%s\n", firstNonEmpty(a.AppName, a.AppID), a.Requests, a.Errors, users,
				formatBasisPoints(a.Health.ErrorRateBasisPoints), formatBasisPoints(a.Health.AppErrorRateBasisPoints), a.Health.Verdict,
				formatMillicents(out.Cost.Currency, a.CostMillicents))
		}
		_ = tw.Flush()
	}
	printCustomer360AI(out.AI)
	printCustomer360Agents(out.Agents)
	printCustomer360User(out.User)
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
		_, _ = fmt.Fprintln(tw, "ISSUE\tAPP\tSTATE\tEVENTS\tLAST\tLINKED\tTITLE")
		for _, i := range out.Issues {
			linked := "-"
			if i.Linked {
				linked = "yes"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", i.ID, firstNonEmpty(i.AppName, i.AppID), i.State, i.Events,
				i.LastEventAt.Format(time.RFC3339), linked, i.Title)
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

// printCustomer360User prints the --user section; the user is never named.
func printCustomer360User(u *api.Customer360User) {
	if u == nil {
		return
	}
	if u.LastSeenAt == nil {
		_, _ = fmt.Fprintln(osStdout, "\nUser: no requests from this user in the period")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "\nUser: %d requests, %d errors, last seen %s\n", u.Requests, u.Errors, u.LastSeenAt.Format(time.RFC3339))
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "APP\tREQUESTS\tERRORS\tLAST SEEN")
	for _, a := range u.Apps {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", firstNonEmpty(a.AppName, a.AppID), a.Requests, a.Errors, a.LastSeenAt.Format(time.RFC3339))
	}
	_ = tw.Flush()
}

// printCustomer360AI prints the customer's AI gateway spend by integration
// and app (ADR-20261212122309).
func printCustomer360AI(ai api.Customer360AI) {
	if len(ai.Usage) == 0 {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "\nAI gateway: %d requests, %d tokens, %s\n", ai.Requests, ai.Tokens, formatMillicents(ai.Currency, ai.CostMillicents))
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "INTEGRATION\tAPP\tREQUESTS\tERRORS\tTOKENS\tCOST")
	for _, u := range ai.Usage {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%s\n", firstNonEmpty(u.IntegrationName, u.IntegrationID),
			firstNonEmpty(u.AppName, u.AppID, "-"), u.Requests, u.ErrorRequests, u.Tokens, formatMillicents(ai.Currency, u.CostMillicents))
	}
	_ = tw.Flush()
}

// printCustomer360Agents prints the customer's hosted agent runs
// (ADR-20261222164500); nothing when it had none.
func printCustomer360Agents(a *api.Customer360Agents) {
	if a == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "\nAgent runs: %d finished, %d succeeded, models %s, memory %s\n", a.Runs, a.Succeeded,
		formatMillicents(a.Currency, a.AICostMillicents), formatMillicents(a.Currency, a.ComputeCostMillicents))
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "AGENT\tRUNS\tSUCCEEDED\tFAILED\tCANCELLED\tMODEL COST\tNOT SUCCEEDED\tMEMORY COST\tCHARGED")
	for _, u := range a.Usage {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\n", firstNonEmpty(u.AgentName, u.AgentID), u.Runs, u.Succeeded, u.Failed,
			u.Cancelled, formatMillicents(a.Currency, u.AICostMillicents), formatMillicents(a.Currency, u.UnsuccessfulAICostMillicents),
			formatMillicents(a.Currency, u.ComputeCostMillicents), formatMillicents(a.Currency, u.RevenueMillicents))
	}
	_ = tw.Flush()
}

// printCustomer360Health prints the health score and its reasons
// (ADR-20261220191127); nothing when the capability is off.
func printCustomer360Health(h *api.Customer360HealthScore) {
	if h == nil {
		return
	}
	if h.Band == api.CustomerHealthUnknown {
		_, _ = fmt.Fprintln(osStdout, "Health: unknown (not scored yet, or no recent activity)")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Health: %d/%d %s", h.Score, api.CustomerHealthMax, h.Band)
	if n := len(h.Trend); n > 1 {
		_, _ = fmt.Fprintf(osStdout, " (was %d on %s)", h.Trend[0].Score, h.Trend[0].Day)
	}
	_, _ = fmt.Fprintln(osStdout)
	for _, r := range h.Reasons {
		line := fmt.Sprintf("  -%d %s", r.Points, r.Code)
		if r.Observed != nil {
			line += fmt.Sprintf(" (%d)", *r.Observed)
		}
		if r.Private {
			line += " · owner only"
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
}

// printCustomer360Upgrade prints what the customer was refused and the plan
// that would help (ADR-20261223121500); nothing without refusals.
func printCustomer360Upgrade(u *api.CustomerUpgradeSignal) {
	if u == nil || len(u.Reasons) == 0 {
		return
	}
	label := "Refused"
	if u.Signal {
		label = "Wants more: refused"
	}
	_, _ = fmt.Fprintf(osStdout, "%s %d times on %d of the last %d days\n", label, u.Refusals, u.Days, api.UpgradeSignalWindowDays)
	for _, r := range u.Reasons {
		_, _ = fmt.Fprintf(osStdout, "  %s (%d)\n", strings.TrimSpace(r.Kind+" "+r.Feature), r.Refusals)
	}
	if u.SuggestedPlan != nil {
		_, _ = fmt.Fprintf(osStdout, "  Plan that would help: %s\n", u.SuggestedPlan.Name)
	} else {
		_, _ = fmt.Fprintln(osStdout, "  No self-serve plan would help")
	}
}
