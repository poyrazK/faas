// commands_ai_customers.go — `gregale ai customers`: one UTC day of AI
// usage by customer (platform tenant) (ADR-20261212122309).

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const aiCustomersUsage = "usage: gregale ai customers <integration-id> [--date YYYY-MM-DD] [--customer UUID|ref:EXTERNAL_REF] [--limit N]"

// cmdAICustomers lists one UTC day's customers by cost, then tokens.
func cmdAICustomers(args []string) int {
	fs := newFlagSet("ai customers", flag.ContinueOnError)
	date := fs.String("date", "", "UTC day within the last 90 days (default today)")
	customer := fs.String("customer", "", "show only this customer: tenant UUID or ref:EXTERNAL_REF")
	limit := fs.Int("limit", 50, "customers to show, 1 to 1000")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || *limit < 1 || *limit > api.OutboundAICustomerUsagePageMax ||
		(*customer != "" && api.ValidateIssueCustomerName(*customer) != nil) {
		return printErr("Invalid ai customers arguments", errors.New(aiCustomersUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	usage, err := client.GetOutboundAICustomerUsage(context.Background(), fs.Arg(0), *date, *customer, *limit)
	if err != nil {
		return printErr("Could not read AI usage by customer", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(usage))
	}
	_, _ = fmt.Fprintf(osStdout, "Day: %s   Customers: %d\n", usage.UsageDate, usage.TrackedCustomers)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CUSTOMER\tTENANT\tREQUESTS\tERRORS\tINPUT\tOUTPUT\tCOST")
	for _, item := range usage.Items {
		name := item.ExternalRef
		if name == "" {
			name = "(deleted)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t%s\n", name, item.PlatformTenantID, item.Requests, item.ErrorRequests,
			item.InputTokens, item.OutputTokens, financialMoney(item.CostMillicents))
	}
	_ = tw.Flush()
	return 0
}
