// adr: 20261224104108 — the service marketplace: find, enable and call other
// accounts' services, and sell your own. Money is test money.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const marketUsage = "usage: gregale market <search|get|enable|disable|call|calls|usage|publisher|publish|unpublish|listings|earnings|profit|refund>"

// marketCommand is one parsed `gregale market` invocation.
type marketCommand struct {
	client *Client
	args   []string
	flags  marketFlags
}

type marketFlags struct {
	org, category, kind, limit, data, file, name, month, reason string
	sales, wait, yes                                            bool
	timeout                                                     time.Duration
}

type marketVerb struct {
	args  int
	usage string
	run   func(context.Context, marketCommand) error
}

var marketVerbs = map[string]marketVerb{
	"search":    {-1, "gregale market search [TEXT] [--category NAME] [--kind route|mcp|agent]", marketSearch},
	"get":       {1, "gregale market get PUBLISHER/SERVICE", marketGet},
	"enable":    {1, "gregale market enable PUBLISHER/SERVICE --limit USD [--org SLUG] --yes", marketEnable},
	"disable":   {1, "gregale market disable PUBLISHER/SERVICE [--org SLUG]", marketDisable},
	"call":      {1, "gregale market call PUBLISHER/SERVICE [--data JSON|@FILE] [--wait]", marketCallService},
	"calls":     {1, "gregale market calls PUBLISHER/SERVICE [--org SLUG], or gregale market calls SERVICE --sales", marketCalls},
	"usage":     {0, "gregale market usage [--org SLUG]", marketSpend},
	"publisher": {-1, "gregale market publisher [HANDLE --name NAME]", marketPublisher},
	"publish":   {1, "gregale market publish SERVICE --file service.json", marketPublish},
	"unpublish": {1, "gregale market unpublish SERVICE", marketUnpublish},
	"listings":  {0, "gregale market listings", marketListings},
	"earnings":  {0, "gregale market earnings [--month YYYY-MM]", marketEarnings},
	"profit":    {0, "gregale market profit [--month YYYY-MM]", marketProfit},
	"refund":    {1, "gregale market refund CALL_ID --reason TEXT", marketRefund},
}

func cmdMarket(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, marketUsage, "market")
		return 1
	}
	verb, ok := marketVerbs[args[0]]
	if !ok {
		printCommandValidation(os.Stderr, "unknown market subcommand %q\n", args[0])
		PrintUsage(os.Stderr, marketUsage, "market")
		return 1
	}
	fs := newFlagSet("market "+args[0], flag.ContinueOnError)
	var f marketFlags
	fs.StringVar(&f.org, "org", "", "buying organization (default: your personal one)")
	fs.StringVar(&f.category, "category", "", "service category")
	fs.StringVar(&f.kind, "kind", "", "route, mcp or agent")
	fs.StringVar(&f.limit, "limit", "", "most the organization pays for this service in a month, in US dollars")
	fs.StringVar(&f.data, "data", "", "JSON request body, or @FILE")
	fs.StringVar(&f.file, "file", "", "JSON file that describes the service")
	fs.StringVar(&f.name, "name", "", "publisher name that buyers see")
	fs.StringVar(&f.month, "month", "", "UTC month, YYYY-MM")
	fs.StringVar(&f.reason, "reason", "", "why the call is refunded")
	fs.BoolVar(&f.sales, "sales", false, "list the calls to your own service")
	fs.BoolVar(&f.wait, "wait", false, "wait for a background call's result")
	fs.BoolVar(&f.yes, "yes", false, "accept the service's data statement and price")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Minute, "longest wait with --wait")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if verb.args >= 0 && fs.NArg() != verb.args || fs.NArg() > 1 && args[0] != "search" {
		PrintUsage(os.Stderr, "usage: "+verb.usage, "market")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := verb.run(context.Background(), marketCommand{client: client, args: fs.Args(), flags: f}); err != nil {
		return printErr("Marketplace", err)
	}
	return 0
}

// marketOut prints v as JSON with --json, and otherwise as rows of cells.
func marketOut(v any, empty string, rows ...[]string) error {
	if jsonOutput {
		return writeJSON(v)
	}
	if len(rows) < 2 {
		_, err := fmt.Fprintln(osStdout, empty)
		return err
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	for _, row := range rows {
		_, _ = fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

func marketPrice(p api.MarketPrice) string {
	if p.Model == "unit" {
		return formatMillicentsUSD(p.Millicents) + "/" + p.Unit
	}
	return formatMillicentsUSD(p.Millicents) + "/call"
}

func marketSearch(ctx context.Context, c marketCommand) error {
	found, err := c.client.SearchMarketServices(ctx, strings.Join(c.args, " "), c.flags.category, c.flags.kind)
	if err != nil {
		return err
	}
	rows := [][]string{{"SERVICE", "KIND", "PRICE", "SUCCESS", "P95", "SUMMARY"}}
	for _, s := range found.Items {
		success, p95 := marketMeasures(s.Measures)
		rows = append(rows, []string{s.Address, s.Kind, marketPrice(s.Price), success, p95, s.Content.Summary})
	}
	return marketOut(found, "No services found.", rows...)
}

func marketMeasures(m *api.MarketMeasures) (success, p95 string) {
	success, p95 = "new", "-"
	if m == nil {
		return success, p95
	}
	if m.P95Millis > 0 {
		p95 = (time.Duration(m.P95Millis) * time.Millisecond).String()
	}
	return fmt.Sprintf("%d.%02d%%", m.SuccessBasisPoints/100, m.SuccessBasisPoints%100), p95
}

func (c marketCommand) service(ctx context.Context) (api.MarketService, error) {
	publisher, name, ok := strings.Cut(c.args[0], "/")
	if !ok || publisher == "" || name == "" {
		return api.MarketService{}, fmt.Errorf("%q is not a service; use PUBLISHER/SERVICE", c.args[0])
	}
	return c.client.GetMarketService(ctx, publisher, name)
}

func marketGet(ctx context.Context, c marketCommand) error {
	s, err := c.service(ctx)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(s)
	}
	printMarketService(s)
	return nil
}

func printMarketService(s api.MarketService) {
	_, _ = fmt.Fprintf(osStdout, "%s — %s, by %s\n%s\n\nPrice:      %s, at most %s for one call\n", s.Address, s.Content.Title, s.Publisher.DisplayName,
		s.Content.Summary, marketPrice(s.Price), formatMillicentsUSD(s.MostPerCall))
	if s.Measures != nil {
		success, p95 := marketMeasures(s.Measures)
		_, _ = fmt.Fprintf(osStdout, "Last 30 days: %d calls, %s succeeded, p95 %s\n", s.Measures.Calls, success, p95)
	}
	_, _ = fmt.Fprintf(osStdout, "Your data:  %s\n            The publisher says this; Gregale does not verify it.\n", s.Content.DataStatement)
	if s.URL != "" {
		_, _ = fmt.Fprintf(osStdout, "URL:        %s\n", s.URL)
	}
	if s.Agent != "" {
		_, _ = fmt.Fprintf(osStdout, "Hand off:   agent %q, skill %q\n", s.Agent, s.Content.Skill)
	}
	if len(s.Content.ExampleInput) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Example:    %s\n", s.Content.ExampleInput)
	}
}

// organization is the --org slug, or the account's personal organization.
func (c marketCommand) organization(ctx context.Context) (string, error) {
	if c.flags.org != "" {
		return c.flags.org, nil
	}
	orgs, err := c.client.ListOrgs(ctx)
	if err != nil {
		return "", err
	}
	for _, o := range orgs.Orgs {
		if o.Personal {
			return o.Slug, nil
		}
	}
	return "", errors.New("name the buying organization with --org")
}

// subscription finds the organization's enabled service, or nil.
func (c marketCommand) subscription(ctx context.Context) (string, *api.MarketSubscription, error) {
	org, err := c.organization(ctx)
	if err != nil {
		return "", nil, err
	}
	enabled, err := c.client.ListMarketSubscriptions(ctx, org)
	if err != nil {
		return "", nil, err
	}
	for _, s := range enabled.Items {
		if s.Service == c.args[0] {
			return org, &s, nil
		}
	}
	return org, nil, nil
}

// marketEnable enables a service, or changes the limit of an enabled one.
func marketEnable(ctx context.Context, c marketCommand) error {
	if c.flags.limit == "" {
		return errors.New("--limit is required: the most the organization pays for this service in a month, such as --limit 5")
	}
	limit, err := parseUSDMillicents(c.flags.limit)
	if err != nil {
		return fmt.Errorf("--limit: %w", err)
	}
	org, current, err := c.subscription(ctx)
	if err != nil {
		return err
	}
	var sub api.MarketSubscription
	if current != nil {
		sub, err = c.client.UpdateMarketSubscription(ctx, org, current.ID, api.UpdateMarketSubscriptionRequest{MonthlyLimitMillicents: &limit})
	} else {
		if !c.flags.yes {
			s, err := c.service(ctx)
			if err != nil {
				return err
			}
			printMarketService(s)
			return errors.New("nothing was enabled; add --yes to accept this price and data statement")
		}
		sub, err = c.client.CreateMarketSubscription(ctx, org, api.CreateMarketSubscriptionRequest{Service: c.args[0], MonthlyLimitMillicents: &limit})
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(sub)
	}
	_, err = fmt.Fprintf(osStdout, "%s is enabled for %s, up to %s a month (test money).\n", sub.Service, org, formatMillicentsUSD(sub.MonthlyLimitMillicents))
	return err
}

func marketDisable(ctx context.Context, c marketCommand) error {
	org, sub, err := c.subscription(ctx)
	if err != nil {
		return err
	}
	if sub == nil {
		return fmt.Errorf("%s does not use %s", org, c.args[0])
	}
	if err := c.client.DeleteMarketSubscription(ctx, org, sub.ID); err != nil {
		return err
	}
	return marketDone("%s is disabled for %s.", c.args[0], org)
}

func marketDone(format string, args ...any) error {
	if jsonOutput {
		return writeJSON(map[string]bool{"ok": true})
	}
	_, err := fmt.Fprintf(osStdout, format+"\n", args...)
	return err
}

// marketCallService calls a route with the CLI's own key.
func marketCallService(ctx context.Context, c marketCommand) error {
	s, err := c.service(ctx)
	if err != nil {
		return err
	}
	switch s.Kind {
	case "agent":
		return fmt.Errorf("an agent takes handoffs: let your agent call gregale_handoff with agent %q and skill %q", s.Agent, s.Content.Skill)
	case "mcp":
		return fmt.Errorf("connect an MCP client to %s with a Gregale API key that has the market:call scope", s.URL)
	}
	body := []byte(c.flags.data)
	if path, ok := strings.CutPrefix(c.flags.data, "@"); ok {
		if body, err = readJSONFile("--data", path); err != nil {
			return err
		}
	} else if len(body) > 0 && !json.Valid(body) {
		return errors.New("--data is not JSON")
	}
	answer, status, err := c.send(ctx, s.Content.Method, s.URL, body)
	if refused := (*marketRefusal)(nil); errors.As(err, &refused) {
		return fmt.Errorf("the call failed and was not charged: %w", err)
	}
	if err != nil {
		return err
	}
	var accepted api.MarketCallAccepted
	if status == http.StatusAccepted && c.flags.wait && json.Unmarshal(answer, &accepted) == nil && accepted.StatusURL != "" {
		if answer, err = c.await(ctx, accepted.StatusURL); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(osStdout, strings.TrimRight(string(answer), "\n"))
	return err
}

// marketRefusal is an answer of the market host that is not 2xx.
type marketRefusal struct {
	status, body string
	code         int
}

func (e *marketRefusal) Error() string { return e.status + ": " + e.body }

// passing reports a refusal that a later try may not get.
func (e *marketRefusal) passing() bool {
	return e.code == http.StatusTooManyRequests || e.code >= http.StatusInternalServerError
}

// send makes one request to the market host. The key goes nowhere without
// TLS, except to a development API that has none itself.
func (c marketCommand) send(ctx context.Context, method, target string, body []byte) ([]byte, int, error) {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || u.Scheme != "https" && strings.HasPrefix(c.client.BaseURL(), "https:") {
		return nil, 0, fmt.Errorf("the marketplace gave no usable URL: %q", target)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.client.Token())
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	// A redirect would take the key to another address.
	client := http.Client{Timeout: c.flags.timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("read the answer: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, 0, &marketRefusal{status: resp.Status, code: resp.StatusCode, body: strings.TrimSpace(string(answer))}
	}
	return answer, resp.StatusCode, nil
}

// marketPoll is how often --wait reads a call's status; tests shorten it.
var marketPoll = 2 * time.Second

// await reads a call's status until the call has ended. The call runs on
// whatever happens to a read, so a read that fails says nothing about its
// price, and a passing failure is tried again.
func (c marketCommand) await(ctx context.Context, statusURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.flags.timeout)
	defer cancel()
	for {
		answer, _, err := c.send(ctx, http.MethodGet, statusURL, nil)
		refused := (*marketRefusal)(nil)
		if errors.As(err, &refused) && !refused.passing() {
			return nil, fmt.Errorf("the call was accepted, but its status could not be read; read %s later: %w", statusURL, err)
		}
		var call api.MarketCall
		if err == nil {
			if err := json.Unmarshal(answer, &call); err != nil {
				return nil, fmt.Errorf("read the call's status at %s: %w", statusURL, err)
			}
		}
		if err == nil && call.State != "running" {
			if call.State == "failed" {
				return nil, fmt.Errorf("call %s failed and was not charged", call.ID)
			}
			return answer, nil
		}
		select {
		case <-ctx.Done():
			if err != nil {
				return nil, fmt.Errorf("the call was accepted, but its status could not be read; read %s later: %w", statusURL, err)
			}
			return nil, fmt.Errorf("call %s still runs; read %s later", call.ID, statusURL)
		case <-time.After(marketPoll):
		}
	}
}

func marketCalls(ctx context.Context, c marketCommand) error {
	var calls api.MarketCallList
	var err error
	if c.flags.sales {
		calls, err = c.client.ListMarketListingCalls(ctx, c.args[0])
	} else {
		org, sub, findErr := c.subscription(ctx)
		if findErr != nil {
			return findErr
		}
		if sub == nil {
			return fmt.Errorf("%s does not use %s; add --sales for calls to your own service", org, c.args[0])
		}
		calls, err = c.client.ListMarketSubscriptionCalls(ctx, org, sub.ID)
	}
	if err != nil {
		return err
	}
	rows := [][]string{{"CALL", "STARTED", "STATE", "TOOL", "UNITS", "PRICE"}}
	for _, call := range calls.Items {
		rows = append(rows, []string{call.ID, call.CreatedAt.UTC().Format(time.RFC3339), call.State, orDash(call.Tool), fmt.Sprint(call.Units), formatMillicentsUSD(call.ChargedMillicents)})
	}
	return marketOut(calls, "No calls yet.", rows...)
}

func marketSpend(ctx context.Context, c marketCommand) error {
	org, err := c.organization(ctx)
	if err != nil {
		return err
	}
	enabled, err := c.client.ListMarketSubscriptions(ctx, org)
	if err != nil {
		return err
	}
	balance, err := c.client.GetMarketBalance(ctx)
	if err != nil {
		return err
	}
	rows := [][]string{{"SERVICE", "THIS MONTH", "RESERVED", "LIMIT", "PRICE", "AVAILABLE"}}
	for _, s := range enabled.Items {
		rows = append(rows, []string{s.Service, formatMillicentsUSD(s.ChargedMillicents), formatMillicentsUSD(s.ReservedMillicents),
			formatMillicentsUSD(s.MonthlyLimitMillicents), marketPrice(s.Price), fmt.Sprint(s.Available)})
	}
	out := struct {
		Balance  api.MarketBalance        `json:"balance"`
		Services []api.MarketSubscription `json:"services"`
	}{balance, enabled.Items}
	if err := marketOut(out, "No services are enabled.", rows...); err != nil || jsonOutput {
		return err
	}
	_, err = fmt.Fprintf(osStdout, "\nBalance: %s available (test money)\n", formatMillicentsUSD(balance.AvailableMillicents))
	return err
}

// marketPublisher shows the account's publisher name, or sets it once.
func marketPublisher(ctx context.Context, c marketCommand) error {
	var p api.MarketPublisher
	var err error
	if len(c.args) == 0 {
		p, err = c.client.GetMarketPublisher(ctx)
	} else if c.flags.name == "" {
		return errors.New("--name is required: the publisher name that buyers see; neither can be changed later")
	} else {
		p, err = c.client.SetMarketPublisher(ctx, api.MarketPublisher{Handle: c.args[0], DisplayName: c.flags.name})
	}
	if err != nil {
		return err
	}
	return marketOut(p, "", []string{"HANDLE", "NAME"}, []string{p.Handle, p.DisplayName})
}

func marketPublish(ctx context.Context, c marketCommand) error {
	if c.flags.file == "" {
		return errors.New("--file is required: JSON with app, kind, content and price")
	}
	raw, err := readJSONFile("--file", c.flags.file)
	if err != nil {
		return err
	}
	var req api.PublishMarketListingRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&req); err != nil {
		return fmt.Errorf("--file: %w", err)
	}
	p, err := c.client.PublishMarketListing(ctx, c.args[0], req)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(p)
	}
	_, err = fmt.Fprintf(osStdout, "Published %s, revision %d. Buyers who already use it pay this price from %s.\n", p.Address, p.Revision,
		p.ExistingBuyersPayFrom.UTC().Format(time.RFC3339))
	return err
}

func marketUnpublish(ctx context.Context, c marketCommand) error {
	if err := c.client.UnpublishMarketListing(ctx, c.args[0]); err != nil {
		return err
	}
	return marketDone("%s takes no new calls.", c.args[0])
}

func marketListings(ctx context.Context, c marketCommand) error {
	own, err := c.client.ListMarketListings(ctx)
	if err != nil {
		return err
	}
	rows := [][]string{{"SERVICE", "APP", "KIND", "STATE", "PRICE", "BUYERS"}}
	for _, l := range own.Items {
		rows = append(rows, []string{l.Name, l.App, l.Kind, l.State, marketPrice(l.Price), fmt.Sprint(l.Buyers)})
	}
	return marketOut(own, "You sell nothing yet. Publish a service with `gregale market publish`.", rows...)
}

func marketEarnings(ctx context.Context, c marketCommand) error {
	e, err := c.client.GetMarketEarnings(ctx, c.flags.month)
	if err != nil {
		return err
	}
	return marketOut(e, "", []string{"MONTH", "EARNED", "GREGALE FEE", "CHARGES", "REFUNDS"},
		[]string{e.Month, formatMillicentsUSD(e.EarnedMillicents), formatMillicentsUSD(e.FeesMillicents), fmt.Sprint(e.Charges), fmt.Sprint(e.Refunds)})
}

// marketProfit shows what each service earned and cost, and what one sold
// unit cost next to its price.
func marketProfit(ctx context.Context, c marketCommand) error {
	p, err := c.client.GetMarketProfit(ctx, c.flags.month)
	if err != nil {
		return err
	}
	rows := [][]string{{"SERVICE", "CALLS", "FAILED", "SOLD", "SALES", "FEE", "GREGALE", "AI", "FAILED COST", "PROFIT", "PRICE", "COST EACH"}}
	var unmetered int64
	shared, unknown := false, false
	for _, s := range p.Services {
		unmetered += s.Unmetered
		gregale, ai, failed, profit, each := "-", "-", "-", "-", "-"
		if s.Costs != nil && s.ProfitMillicents != nil {
			gregale, ai, failed = formatMillicentsUSD(s.Costs.GregaleMillicents), formatMillicentsUSD(s.Costs.AIMillicents), formatMillicentsUSD(s.Costs.FailedMillicents)
			profit = formatMillicentsUSD(*s.ProfitMillicents)
			shared = shared || s.Costs.AIBasis == api.MarketAIShared
		} else {
			unknown = true
		}
		if s.CostEachMillicents != nil {
			each = formatMillicentsUSD(*s.CostEachMillicents)
		}
		rows = append(rows, []string{s.Name, fmt.Sprint(s.Calls), fmt.Sprint(s.Failed), fmt.Sprint(s.Sold), formatMillicentsUSD(s.SalesMillicents),
			formatMillicentsUSD(s.FeesMillicents), gregale, ai, failed, profit, marketPrice(s.Price), each})
	}
	if err := marketOut(p, "You sell nothing yet. Publish a service with `gregale market publish`.", rows...); err != nil || jsonOutput || len(p.Services) == 0 {
		return err
	}
	notes := []string{"Costs are estimates: each service's part of its app's cost, by how long its calls ran."}
	if shared {
		notes = append(notes, "AI is split the same way. Send X-Gregale-AI-Tags: "+api.MarketAITagKey+"=SERVICE with model calls to count it exactly.")
	}
	if unmetered > 0 {
		notes = append(notes, fmt.Sprintf("%d successful calls reported no units, so they were free.", unmetered))
	}
	if unknown {
		notes = append(notes, "A dash means the cost is not known.")
	}
	_, err = fmt.Fprintln(osStdout, strings.Join(notes, "\n"))
	return err
}

func marketRefund(ctx context.Context, c marketCommand) error {
	if c.flags.reason == "" {
		return errors.New("--reason is required")
	}
	r, err := c.client.RefundMarketCall(ctx, c.args[0], api.RefundMarketCallRequest{Reason: c.flags.reason})
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(r)
	}
	_, err = fmt.Fprintf(osStdout, "Refunded %s for call %s.\n", formatMillicentsUSD(r.RefundedMillicents), r.CallID)
	return err
}
