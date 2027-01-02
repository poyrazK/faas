package main

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// The customers behind product analytics: why a funnel loses them
// (`insight funnel explain`), what they do after an event (`insight path
// get`) and who they are (`insight account`). All of it counts verified
// customers; an event with only a subject belongs to none.

// insightNextNone is how --next spells "sent nothing more".
const insightNextNone = "none"

type insightAccountsFlags struct {
	project, environment, from, until, after *string
}

func newInsightAccountsFlags(fs *flag.FlagSet) *insightAccountsFlags {
	return &insightAccountsFlags{
		project:     fs.String("project", "", "project slug"),
		environment: fs.String("environment", "production", "named project environment"),
		from:        fs.String("from", "", "start: an RFC 3339 time or a duration ago such as 36h (default 7 days)"),
		until:       fs.String("until", "", "end: an RFC 3339 time or a duration ago (default now)"),
		after:       fs.String("after", "", "the cursor a longer list ended with"),
	}
}

// insightAccountsArgs parses a command and returns its positionals, range and
// client. ok is false when it already printed why not.
func insightAccountsArgs(fs *flag.FlagSet, f *insightAccountsFlags, args []string, usage string, valid func(n int) bool) (positionals []string, from, until *time.Time, client *api.Client, ok bool) {
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return nil, nil, nil, nil, false
	}
	defaultLinkedProject(f.project)
	if *f.project == "" || !valid(len(positionals)) {
		PrintUsage(os.Stderr, "gregale "+usage+" --project SLUG", "insights")
		return nil, nil, nil, nil, false
	}
	now := time.Now().UTC()
	if from, err = insightsTime(*f.from, now); err == nil {
		until, err = insightsTime(*f.until, now)
	}
	if err != nil {
		printCommandValidation(os.Stderr, "gregale: %v\n", err)
		return nil, nil, nil, nil, false
	}
	if client, err = authedClient(); err != nil {
		printErr("Not logged in", err)
		return nil, nil, nil, nil, false
	}
	return positionals, from, until, client, true
}

// insightExactly is the positional check of a command that takes n.
func insightExactly(n int) func(int) bool { return func(got int) bool { return got == n } }

func cmdInsightDropOff(args []string) int {
	fs := newFlagSet("insights-drop-off", flag.ContinueOnError)
	f := newInsightAccountsFlags(fs)
	fs.Lookup("from").Usage = "start: an RFC 3339 time or a duration ago such as 14d (default: 7 days and the window)"
	window := fs.String("window", "", "conversion window, 1h to 720h (default 168h)")
	step := fs.Int("step", 0, "explain the loss after this step, from 1 (default: the largest loss)")
	next := fs.String("next", "", "list the customers whose next event was this one; none for no further event")
	steps, from, until, client, ok := insightAccountsArgs(fs, f, args, "insight funnel explain STEP STEP [STEP...]", func(n int) bool { return n >= 2 })
	if !ok {
		return 1
	}
	if flagWasSet(fs, "step") && (*step < 1 || *step >= len(steps)) {
		printCommandValidation(os.Stderr, "gregale insight funnel explain: --step takes 1 to %d, a step with one after it\n", len(steps)-1)
		return 1
	}
	if *f.after != "" && (*next == "" || *step == 0) {
		printCommandValidation(os.Stderr, "gregale insight funnel explain: --cursor needs the --next and --step of the list it continues\n")
		return 1
	}
	req := api.InsightFunnelDropOffRequest{Funnel: api.InsightFunnelRequest{From: from, Until: until, Window: *window}, Step: *step, After: *f.after}
	for _, s := range steps {
		req.Funnel.Steps = append(req.Funnel.Steps, api.InsightStepRequest{Event: s})
	}
	if *next != "" {
		event := *next
		if event == insightNextNone {
			event = ""
		}
		req.AccountsFor = &event
	}
	at, out, err := client.ProjectInsightFunnelDropOff(context.Background(), *f.project, *f.environment, req)
	return insightsOut(struct {
		Step int `json:"step"`
		api.InsightFunnelDropOffResult
	}{at, out}, err, func() { printInsightDropOff(steps, at, out, *next) })
}

func printInsightDropOff(steps []string, at int, out api.InsightFunnelDropOffResult, next string) {
	if at == 0 {
		_, _ = fmt.Fprintf(osStdout, "No customer was lost between these steps, %s to %s.\n", out.From.Format(time.RFC3339), out.Until.Format(time.RFC3339))
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%d customers did %s (step %d) but not %s in time, %s to %s\n", out.Total, steps[at-1], at, steps[at],
		out.From.Format(time.RFC3339), out.Until.Format(time.RFC3339))
	if out.OpenWindows > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d more have not done it yet but still have time.\n", out.OpenWindows)
		if out.Total == 0 {
			_, _ = fmt.Fprintln(osStdout, "To see who was lost, start earlier with --from or shorten --window.")
		}
	}
	if out.AccountPage != nil {
		_, _ = fmt.Fprintf(osStdout, "%d of them: next event %s\n", out.AccountPage.Total, next)
		printInsightDropOffAccounts(out)
	} else if len(out.Paths) > 0 {
		tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NEXT EVENT\tCUSTOMERS\tSHARE")
		for _, p := range out.Paths {
			event := p.Event
			if event == "" {
				event = insightNextNone
			}
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%.1f%%\n", event, p.Accounts, 100*float64(p.Accounts)/float64(max(out.Total, 1)))
		}
		_ = tw.Flush()
		_, _ = fmt.Fprintf(osStdout, "List the customers behind a row with --step %d --next EVENT.\n", at)
	}
	if out.Truncated {
		_, _ = fmt.Fprintf(osStdout, "Only the first %d units were read; narrow the range.\n", api.AnalyticsQueryMaxUnits)
	}
}

func printInsightDropOffAccounts(out api.InsightFunnelDropOffResult) {
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CUSTOMER ID\tNAME\tREF\tLAST STEP AT\tNEXT EVENT AT")
	for _, a := range out.AccountPage.Accounts {
		last, following := "-", "-"
		if n := len(a.Events); n > 0 {
			last = a.Events[n-1].At.Format(time.RFC3339)
		}
		if a.NextEvent != nil {
			following = a.NextEvent.At.Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.CustomerID, insightDash(a.Name), insightDash(a.ExternalRef), last, following)
	}
	_ = tw.Flush()
	printInsightNextPage(out.AccountPage.NextCursor, out.From, out.Until)
}

// insightDash prints a customer's or a page's own text: a browser key can put
// anything in it, control codes included.
func insightDash(s string) string {
	if s == "" {
		return "-"
	}
	return terminalSafe(s)
}

// printInsightNextPage says how to read on. The range is spelled out: "7 days
// ago" has moved by the time the next page is read.
func printInsightNextPage(cursor string, from, until time.Time) {
	if cursor != "" {
		_, _ = fmt.Fprintf(osStdout, "More: add --cursor %s --from %s --until %s\n", cursor, from.Format(time.RFC3339Nano), until.Format(time.RFC3339Nano))
	}
}

func cmdInsightPaths(args []string) int {
	fs := newFlagSet("insights-paths", flag.ContinueOnError)
	f := newInsightAccountsFlags(fs)
	var then []string
	fs.Func("then", "list the customers who did this next (repeatable, up to 3)", func(v string) error {
		then = append(then, v)
		return nil
	})
	stopped := fs.Bool("stopped", false, "only customers who did nothing after that")
	positionals, from, until, client, ok := insightAccountsArgs(fs, f, args, "insight path get EVENT", insightExactly(1))
	if !ok {
		return 1
	}
	now := time.Now().UTC()
	req := api.InsightEventPathsRequest{Event: positionals[0], From: now.AddDate(0, 0, -7), Until: now}
	if until != nil {
		req.Until = *until
		req.From = until.AddDate(0, 0, -7)
	}
	if from != nil {
		req.From = *from
	}
	listing := len(then) > 0 || *stopped
	if *f.after != "" && !listing {
		printCommandValidation(os.Stderr, "gregale insight path get: --cursor needs the --then or --stopped of the list it continues\n")
		return 1
	}
	ctx := context.Background()
	out, err := client.QueryProjectEventPaths(ctx, *f.project, *f.environment, req)
	if err != nil || !listing {
		return insightsOut(out, err, func() { printInsightPaths(out) })
	}
	// The accounts of a branch are read over the exact range the paths had.
	page, err := client.ListProjectEventPathAccounts(ctx, *f.project, *f.environment, api.InsightEventPathAccountsRequest{
		Query: out.Query, Prefix: append([]string{}, then...), Terminal: *stopped, After: *f.after})
	return insightsOut(page, err, func() { printInsightPathAccounts(page) })
}

func printInsightPaths(out api.InsightEventPaths) {
	_, _ = fmt.Fprintf(osStdout, "What %d customers did within %s of their first %s, %s to %s\n", out.Root.Accounts, insightPathWindow(), out.Query.Event,
		out.Query.From.Format(time.RFC3339), out.Query.Until.Format(time.RFC3339))
	if out.OpenWindows > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d more sent it less than %s before the end and are left out.\n", out.OpenWindows, insightPathWindow())
	}
	if out.Root.Accounts == 0 {
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PATH\tCUSTOMERS\tSHARE")
	printInsightPathBranch(tw, out.Root, 0, out.Root.Accounts)
	_ = tw.Flush()
}

func insightPathWindow() string {
	return fmt.Sprintf("%.0f minutes", api.AnalyticsPathWindow.Minutes())
}

// printInsightPathBranch prints a branch and, indented below it, what its
// customers did next.
func printInsightPathBranch(tw *tabwriter.Writer, b api.InsightEventPathBranch, depth int, total int64) {
	row := func(depth int, name string, accounts int64) {
		_, _ = fmt.Fprintf(tw, "%s%s\t%d\t%.1f%%\n", strings.Repeat("  ", depth), name, accounts, 100*float64(accounts)/float64(total))
	}
	row(depth, b.Event, b.Accounts)
	for _, child := range b.Children {
		printInsightPathBranch(tw, child, depth+1, total)
	}
	if b.OtherAccounts > 0 {
		row(depth+1, api.InsightsOther, b.OtherAccounts)
	}
	if b.StoppedAccounts > 0 {
		row(depth+1, "(stopped)", b.StoppedAccounts)
	}
}

func printInsightPathAccounts(page api.InsightEventPathAccountsPage) {
	_, _ = fmt.Fprintf(osStdout, "%d customers, %s to %s\n", page.Total, page.From.Format(time.RFC3339), page.Until.Format(time.RFC3339))
	if len(page.Accounts) > 0 {
		tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CUSTOMER ID\tNAME\tREF\tSTARTED\tTHEN")
		for _, a := range page.Accounts {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.CustomerID, insightDash(a.Name), insightDash(a.ExternalRef), a.StartedAt.Format(time.RFC3339), insightDash(strings.Join(a.Events, ", ")))
		}
		_ = tw.Flush()
	}
	printInsightNextPage(page.NextCursor, page.From, page.Until)
}

func cmdInsightAccounts(args []string) int {
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	switch verb {
	case "list", "ls":
		return cmdInsightAccountList(args[1:])
	case "get":
		return cmdInsightAccountGet(args[1:])
	}
	PrintUsage(os.Stderr, "gregale insight account list|get", "insights")
	return 1
}

func cmdInsightAccountList(args []string) int {
	fs := newFlagSet("insights-accounts-list", flag.ContinueOnError)
	f := newInsightAccountsFlags(fs)
	where := map[string]string{}
	fs.Func("where", "property filter KEY:VALUE (repeatable)", func(v string) error {
		key, value, ok := strings.Cut(v, ":")
		if !ok || key == "" {
			return fmt.Errorf("%q is not KEY:VALUE", v)
		}
		where[key] = value
		return nil
	})
	positionals, from, until, client, ok := insightAccountsArgs(fs, f, args, "insight account list EVENT", insightExactly(1))
	if !ok {
		return 1
	}
	req := api.InsightEventAccountsRequest{Event: positionals[0], Where: where, After: *f.after}
	if from != nil {
		req.From = *from
	}
	if until != nil {
		req.Until = *until
	}
	if from != nil && until != nil && until.Sub(*from) > api.InsightEventAccountsMaxRange {
		printCommandValidation(os.Stderr, "gregale insight account list: the range is at most 7 days; use gregale insight event list for longer trends\n")
		return 1
	}
	out, err := client.ProjectInsightEventAccounts(context.Background(), *f.project, *f.environment, req)
	return insightsOut(out, err, func() { printInsightEventAccounts(positionals[0], out) })
}

func printInsightEventAccounts(event string, out api.InsightEventAccountsPage) {
	_, _ = fmt.Fprintf(osStdout, "%d customers sent %s %d times, %s to %s\n", out.Total, event, out.Events, out.From.Format(time.RFC3339), out.Until.Format(time.RFC3339))
	if len(out.Accounts) > 0 {
		tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CUSTOMER ID\tNAME\tREF\tEVENTS\tFIRST\tLAST")
		for _, a := range out.Accounts {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", a.CustomerID, insightDash(a.Name), insightDash(a.ExternalRef), a.Events, a.FirstAt.Format(time.RFC3339), a.LastAt.Format(time.RFC3339))
		}
		_ = tw.Flush()
	}
	printInsightNextPage(out.NextCursor, out.From, out.Until)
}

func cmdInsightAccountGet(args []string) int {
	fs := newFlagSet("insights-accounts-get", flag.ContinueOnError)
	f := newInsightAccountsFlags(fs)
	event := fs.String("event", "", "only this event")
	positionals, from, until, client, ok := insightAccountsArgs(fs, f, args, "insight account get CUSTOMER_ID", insightExactly(1))
	if !ok {
		return 1
	}
	now := time.Now().UTC()
	if until == nil {
		until = &now
	}
	if from == nil {
		t := until.AddDate(0, 0, -7)
		from = &t
	}
	q := url.Values{}
	setTimes(q, from, until)
	if *event != "" {
		q.Set("event", *event)
	}
	if *f.after != "" {
		q.Set("cursor", *f.after)
	}
	out, err := client.GetProjectInsightAccountActivity(context.Background(), *f.project, *f.environment, positionals[0], q)
	return insightsOut(out, err, func() { printInsightActivity(out) })
}

func printInsightActivity(out api.InsightAccountActivityPage) {
	if len(out.Events) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No events from this customer, %s to %s.\n", out.From.Format(time.RFC3339), out.Until.Format(time.RFC3339))
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "AT\tEVENT\tPROPERTIES")
	for _, e := range out.Events {
		props := make([]string, 0, len(e.Properties))
		for _, k := range slices.Sorted(maps.Keys(e.Properties)) {
			props = append(props, k+"="+e.Properties[k])
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", e.At.Format(time.RFC3339), e.Event, insightDash(strings.Join(props, " ")))
	}
	_ = tw.Flush()
	printInsightNextPage(out.NextCursor, out.From, out.Until)
}
