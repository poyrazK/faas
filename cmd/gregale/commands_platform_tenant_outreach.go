package main

// `gregale api tenant outreach` (dispatched as `platform-tenants outreach`;
// ADR-20261224150000): email customers when a trial ends, a statement is
// overdue, their plan is too small or their health drops. It is the internal
// customer-outreach capability, so the commands stay hidden until it is
// released to the account.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// platformTenantOutreachVerb is an outreach verb's flags and usage.
type platformTenantOutreachVerb struct {
	required, optional []string
	usage              string
}

var platformTenantOutreachVerbs = map[string]platformTenantOutreachVerb{
	"outreach": {usage: "usage: gregale api tenant outreach get"},
	"outreach-set": {required: []string{"trigger"}, optional: []string{"mode", "title", "body-file", "default-text"},
		usage: "usage: gregale api tenant outreach set --trigger NAME [--mode off|draft|auto] [--title TEXT] [--body-file FILE] [--default-text]"},
	"outreach-connect":    {required: []string{"app"}, optional: []string{"admin-key-stdin"}, usage: "usage: gregale api tenant outreach connect --app SLUG [--admin-key-stdin]"},
	"outreach-disconnect": {required: []string{"app"}, usage: "usage: gregale api tenant outreach disconnect --app SLUG"},
	"outreach-messages":   {optional: []string{"id", "status", "limit", "before"}, usage: "usage: gregale api tenant outreach list [--id UUID] [--status STATUS] [--limit N] [--before MESSAGE_ID]"},
	"outreach-message":    {required: []string{"message"}, usage: "usage: gregale api tenant outreach read --message MESSAGE_ID"},
	"outreach-approve":    {required: []string{"message"}, usage: "usage: gregale api tenant outreach approve --message MESSAGE_ID"},
	"outreach-dismiss":    {required: []string{"message"}, usage: "usage: gregale api tenant outreach dismiss --message MESSAGE_ID"},
	"outreach-stop":       {required: []string{"id"}, usage: "usage: gregale api tenant outreach stop --id UUID"},
	"outreach-allow":      {required: []string{"id"}, usage: "usage: gregale api tenant outreach allow --id UUID"},
}

type platformTenantOutreachFlags struct {
	id, trigger, mode, title, bodyFile, app, message, status, before string
	defaultText, keyStdin                                            bool
	limit                                                            int
	set                                                              map[string]bool
}

// cmdPlatformTenantOutreach handles the outreach verbs; handled is false for
// every other platform-tenants verb.
func cmdPlatformTenantOutreach(verb string, args []string) (handled bool, code int) {
	spec, ok := platformTenantOutreachVerbs[verb]
	if !ok {
		return false, 0
	}
	fs := newFlagSet("platform-tenants "+verb, flag.ContinueOnError)
	f := platformTenantOutreachFlags{set: map[string]bool{}}
	fs.StringVar(&f.id, "id", "", "platform tenant UUID")
	fs.StringVar(&f.trigger, "trigger", "", "trial_ending, statement_overdue, upgrade or health_drop")
	fs.StringVar(&f.mode, "mode", "", "off, draft (you approve each email) or auto")
	fs.StringVar(&f.title, "title", "", "your own subject line")
	fs.StringVar(&f.bodyFile, "body-file", "", "file with your own text")
	fs.BoolVar(&f.defaultText, "default-text", false, "go back to the built-in subject and text")
	fs.StringVar(&f.app, "app", "", "your Auth app's slug")
	fs.BoolVar(&f.keyStdin, "admin-key-stdin", false, "read the Auth app's admin key from stdin")
	fs.StringVar(&f.message, "message", "", "message UUID")
	fs.StringVar(&f.status, "status", "", "only messages with this status, e.g. draft")
	fs.StringVar(&f.before, "before", "", "continue after this message UUID")
	fs.IntVar(&f.limit, "limit", 0, "messages per page")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 1
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	complete := !slices.ContainsFunc(spec.required, func(name string) bool { return strings.TrimSpace(fs.Lookup(name).Value.String()) == "" })
	if fs.NArg() != 0 || !flagsWithin(fs, slices.Concat(spec.required, spec.optional)) || !complete || !f.valid(verb) {
		PrintUsage(osStderr, spec.usage, "platform-tenants")
		return true, 1
	}
	client, err := authedClient()
	if err != nil {
		return true, printErr("Not logged in", err)
	}
	out, err := callPlatformTenantOutreach(context.Background(), client, verb, f)
	if err != nil {
		return true, printErr("Customer outreach failed", err)
	}
	if jsonOutput {
		return true, jsonOut(writeJSON(out))
	}
	printPlatformTenantOutreach(out)
	return true, 0
}

// valid: outreach-set changes something, and one text at a time.
func (f platformTenantOutreachFlags) valid(verb string) bool {
	if verb != "outreach-set" {
		return true
	}
	own := f.set["title"] || f.set["body-file"]
	return (own || f.defaultText || f.set["mode"]) && (!own || !f.defaultText)
}

// outreachDone is the result of a verb that returns nothing.
type outreachDone struct {
	Status string `json:"status"`
}

func callPlatformTenantOutreach(ctx context.Context, client *Client, verb string, f platformTenantOutreachFlags) (any, error) {
	switch verb {
	case "outreach":
		return client.GetCustomerOutreach(ctx)
	case "outreach-set":
		return setOutreachTrigger(ctx, client, f)
	case "outreach-connect":
		key, _, err := readRealtimeEndpointSecret("", f.keyStdin, "admin-key", "Auth admin key: ", 128, true)
		if err != nil {
			return nil, err
		}
		if !authAdminKeyFormat.MatchString(key) {
			return nil, fmt.Errorf("expected a key from `gregale auth admin-key create %s --scopes members:notify`", f.app)
		}
		return outreachDone{"connected"}, client.PutCustomerOutreachKey(ctx, f.app, api.CustomerOutreachKeyRequest{Key: key})
	case "outreach-disconnect":
		return outreachDone{"disconnected"}, client.DeleteCustomerOutreachKey(ctx, f.app)
	case "outreach-messages":
		return client.ListCustomerOutreachMessages(ctx, f.id, f.status, f.before, f.limit)
	case "outreach-message":
		return client.GetCustomerOutreachMessage(ctx, f.message)
	case "outreach-approve":
		return client.ApproveCustomerOutreachMessage(ctx, f.message)
	case "outreach-dismiss":
		return client.DismissCustomerOutreachMessage(ctx, f.message)
	case "outreach-stop":
		return outreachDone{"stopped"}, client.SetCustomerOutreachStop(ctx, f.id, true)
	case "outreach-allow":
		return outreachDone{"allowed"}, client.SetCustomerOutreachStop(ctx, f.id, false)
	}
	return nil, fmt.Errorf("unknown platform-tenants verb %q", verb)
}

// setOutreachTrigger changes what the flags name and keeps the rest.
func setOutreachTrigger(ctx context.Context, client *Client, f platformTenantOutreachFlags) (any, error) {
	current, err := client.GetCustomerOutreach(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(current.Triggers, func(t api.CustomerOutreachTrigger) bool { return t.Trigger == f.trigger })
	if i < 0 {
		return nil, fmt.Errorf("--trigger: %q is not one of trial_ending, statement_overdue, upgrade, health_drop", f.trigger)
	}
	t := current.Triggers[i]
	req := api.CustomerOutreachTriggerRequest{Mode: t.Mode, Title: t.Title, Body: t.Body}
	if f.set["mode"] {
		req.Mode = f.mode
	}
	if f.defaultText {
		req.Title, req.Body = "", ""
	}
	if f.set["title"] {
		req.Title = f.title
	}
	if f.set["body-file"] {
		body, err := os.ReadFile(f.bodyFile)
		if err != nil {
			return nil, fmt.Errorf("--body-file: %w", err)
		}
		req.Body = strings.TrimRight(string(body), "\r\n")
	}
	return client.PutCustomerOutreachTrigger(ctx, f.trigger, req)
}

func printPlatformTenantOutreach(out any) {
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	switch v := out.(type) {
	case api.CustomerOutreachResponse:
		printOutreachSettings(tw, v)
	case api.CustomerOutreachTrigger:
		_, _ = fmt.Fprintf(tw, "Trigger\t%s\nMode\t%s\nText\t%s\n", v.Trigger, v.Mode, outreachText(v))
		if !v.Available && v.Mode != "off" {
			_, _ = fmt.Fprintln(tw, "Warning\tyour account does not have what this trigger reads, so it does not fire")
		}
	case api.CustomerOutreachMessageList:
		_, _ = fmt.Fprintln(tw, "MESSAGE\tCREATED\tCUSTOMER\tTRIGGER\tSTATUS")
		for _, m := range v.Messages {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.ID, m.CreatedAt.Format(time.RFC3339), firstNonEmpty(m.Customer, m.TenantID), m.Trigger, outreachStatus(m))
		}
		if v.NextBefore != "" {
			_, _ = fmt.Fprintf(tw, "Next page: --before %s\n", v.NextBefore)
		}
	case api.CustomerOutreachMessageDetail:
		printOutreachMessage(tw, v)
	case api.CustomerOutreachMessage:
		_, _ = fmt.Fprintf(tw, "Message\t%s\nStatus\t%s\n", v.ID, outreachStatus(v))
	case outreachDone:
		_, _ = fmt.Fprintln(tw, strings.ToUpper(v.Status[:1])+v.Status[1:])
	}
	_ = tw.Flush()
}

func printOutreachSettings(tw *tabwriter.Writer, v api.CustomerOutreachResponse) {
	_, _ = fmt.Fprintln(tw, "TRIGGER\tMODE\tTEXT\tAVAILABLE")
	for _, t := range v.Triggers {
		available := "yes"
		if !t.Available {
			available = "no"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", t.Trigger, t.Mode, outreachText(t), available)
	}
	if len(v.Keys) == 0 {
		_, _ = fmt.Fprintln(tw, "\nNo Auth app is connected, so no customer can be mailed: gregale api tenant outreach connect --app SLUG")
		return
	}
	_, _ = fmt.Fprintln(tw, "\nAUTH APP\tKEY SAVED")
	for _, k := range v.Keys {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", k.App, k.UpdatedAt.Format(time.RFC3339))
	}
}

func printOutreachMessage(tw *tabwriter.Writer, v api.CustomerOutreachMessageDetail) {
	_, _ = fmt.Fprintf(tw, "Message\t%s\nCustomer\t%s\nTrigger\t%s\nStatus\t%s\nCreated\t%s\n", v.ID, firstNonEmpty(v.Customer, v.TenantID), v.Trigger,
		outreachStatus(v.CustomerOutreachMessage), v.CreatedAt.Format(time.RFC3339))
	if v.FinishedAt == nil {
		_, _ = fmt.Fprintf(tw, "Expires\t%s\n", v.ExpiresAt.Format(time.RFC3339))
	}
	if v.Blocked != "" {
		_, _ = fmt.Fprintf(tw, "Not sent now\t%s\n", v.Blocked)
	}
	if v.Preview != nil {
		_, _ = fmt.Fprintf(tw, "Subject\t%s\n\n", v.Preview.Title)
		_ = tw.Flush()
		_, _ = fmt.Fprintln(osStdout, v.Preview.Body) // not through tw: it would realign tabs
	}
}

func outreachText(t api.CustomerOutreachTrigger) string {
	if t.Title != "" || t.Body != "" {
		return "your own"
	}
	return "built-in"
}

func outreachStatus(m api.CustomerOutreachMessage) string {
	if m.Reason == "" {
		return m.Status
	}
	return m.Status + " (" + m.Reason + ")"
}

// printCustomer360Outreach prints what the customer was mailed
// (ADR-20261224150000); nothing when the capability is off.
func printCustomer360Outreach(o *api.Customer360Outreach) {
	if o == nil {
		return
	}
	switch {
	case o.StoppedBy != "":
		_, _ = fmt.Fprintf(osStdout, "\nOutreach emails: stopped by the %s\n", o.StoppedBy)
	case o.Blocked != "":
		_, _ = fmt.Fprintf(osStdout, "\nOutreach emails: cannot be mailed (%s)\n", o.Blocked)
	case len(o.Messages) == 0:
		return
	default:
		_, _ = fmt.Fprintln(osStdout, "\nOutreach emails:")
	}
	for _, m := range o.Messages {
		_, _ = fmt.Fprintf(osStdout, "  %s %s %s\n", m.CreatedAt.Format(time.DateOnly), m.Trigger, outreachStatus(m))
	}
}
