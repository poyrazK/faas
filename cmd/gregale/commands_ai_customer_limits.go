// commands_ai_customer_limits.go — `gregale ai customer-limits`: one
// customer's own daily AI limits on an integration (ADR-20261212122309).

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const aiCustomerLimitsUsage = "usage: gregale ai customer-limits <integration-id> [--set CUSTOMER:tokens=N|CUSTOMER:cost=USD]... " +
	"[--remove CUSTOMER]...  (CUSTOMER is a tenant UUID or ref:EXTERNAL_REF)"

// cmdAICustomerLimits sets or removes customers' own limits, then lists
// them with the integration's per-customer defaults.
func cmdAICustomerLimits(args []string) int {
	fs := newFlagSet("ai customer-limits", flag.ContinueOnError)
	var set, remove stringListFlag
	fs.Var(&set, "set", "give a customer its own UTC-day limit: CUSTOMER:tokens=N or CUSTOMER:cost=USD (repeatable)")
	fs.Var(&remove, "remove", "remove a customer's own limits (repeatable)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid ai customer-limits arguments", errors.New(aiCustomerLimitsUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, integrationID := context.Background(), fs.Arg(0)
	current, err := client.ListOutboundAICustomerLimits(ctx, integrationID)
	if err != nil {
		return printErr("Could not read the customer limits", err)
	}
	changes, err := customerLimitChanges(current.Limits, set)
	if err != nil {
		return printErr("Invalid customer limit", err)
	}
	for _, change := range changes {
		if _, err := client.SetOutboundAICustomerLimit(ctx, integrationID, change.customer, change.req); err != nil {
			return printErr("Could not set "+change.customer+"'s limits", err)
		}
	}
	for _, customer := range remove {
		if err := client.DeleteOutboundAICustomerLimit(ctx, integrationID, customer); err != nil {
			return printErr("Could not remove "+customer+"'s limits", err)
		}
	}
	if len(changes) > 0 || len(remove) > 0 {
		if current, err = client.ListOutboundAICustomerLimits(ctx, integrationID); err != nil {
			return printErr("Could not read the customer limits", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(current))
	}
	printCustomerLimits(integrationID, current)
	return 0
}

// customerLimitChange is one customer's PUT.
type customerLimitChange struct {
	customer string
	req      api.PutOutboundAICustomerLimitRequest
}

// customerLimitChanges merges --set values per customer onto the
// customer's current own limits, since a PUT replaces both kinds.
func customerLimitChanges(current []api.OutboundAICustomerLimit, set []string) ([]customerLimitChange, error) {
	var changes []customerLimitChange
	index := map[string]int{}
	for _, spec := range set {
		cut := strings.LastIndex(spec, ":")
		if cut < 0 || api.ValidateIssueCustomerName(spec[:cut]) != nil {
			return nil, fmt.Errorf("%q is not CUSTOMER:tokens=N or CUSTOMER:cost=USD", spec)
		}
		customer, setting := spec[:cut], spec[cut+1:]
		i, ok := index[customer]
		if !ok {
			i, index[customer] = len(changes), len(changes)
			change := customerLimitChange{customer: customer}
			if own := findCustomerLimit(current, customer); own != nil {
				change.req = api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: own.DailyTokenLimit,
					DailyCostLimitMillicents: own.DailyCostLimitMillicents}
			}
			changes = append(changes, change)
		}
		kind, value, _ := strings.Cut(setting, "=")
		var err error
		switch kind {
		case "tokens":
			var n int64
			n, err = parseTokenCount(value)
			changes[i].req.DailyTokenLimit = &n
		case "cost":
			var n int64
			n, err = parseUSDMillicents(value)
			changes[i].req.DailyCostLimitMillicents = &n
		default:
			err = errors.New("kind must be tokens or cost")
		}
		if err != nil || !changes[i].req.Valid() {
			return nil, fmt.Errorf("%q needs tokens=N (positive) or cost=USD (positive)", spec)
		}
	}
	return changes, nil
}

func findCustomerLimit(limits []api.OutboundAICustomerLimit, customer string) *api.OutboundAICustomerLimit {
	ref, byRef := strings.CutPrefix(customer, api.IssueCustomerRefPrefix)
	for i := range limits {
		if (byRef && limits[i].ExternalRef == ref) || (!byRef && limits[i].PlatformTenantID == customer) {
			return &limits[i]
		}
	}
	return nil
}

func printCustomerLimits(integrationID string, limits api.OutboundAICustomerLimits) {
	tokens, cost := "none", "none"
	if limits.CustomerDailyTokenLimit != nil {
		tokens = fmt.Sprint(*limits.CustomerDailyTokenLimit)
	}
	if limits.CustomerDailyCostLimitMillicents != nil {
		cost = financialMoney(*limits.CustomerDailyCostLimitMillicents)
	}
	_, _ = fmt.Fprintf(osStdout, "Every customer: %s tokens, %s per UTC day (gregale ai policy %s --customer-daily-tokens/--customer-daily-cost)\n",
		tokens, cost, integrationID)
	if len(limits.Limits) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No customer has limits of its own")
		return
	}
	_, _ = fmt.Fprintln(osStdout)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CUSTOMER\tREF\tDAILY TOKENS\tDAILY COST")
	for _, limit := range limits.Limits {
		own, ownCost := "default", "default"
		if limit.DailyTokenLimit != nil {
			own = fmt.Sprint(*limit.DailyTokenLimit)
		}
		if limit.DailyCostLimitMillicents != nil {
			ownCost = financialMoney(*limit.DailyCostLimitMillicents)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", firstNonEmpty(limit.Name, limit.PlatformTenantID), firstNonEmpty(limit.ExternalRef, "-"), own, ownCost)
	}
	_ = tw.Flush()
}
