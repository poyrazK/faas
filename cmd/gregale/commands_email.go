package main

// Customer email (ADR-20261209094951): `gregale email`.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	emailUsage            = "usage: gregale email <send|domain|message|suppression|binding|usage>"
	emailDomainUsage      = "usage: gregale email domain <list|create|get|verify|delete>"
	emailMessageUsage     = "usage: gregale email message <list|get|events>"
	emailSuppressionUsage = "usage: gregale email suppression <list|create|delete>"
	emailDocSlug          = "email"
)

func cmdEmail(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, emailUsage, emailDocSlug)
		return 1
	}
	switch args[0] {
	case "send":
		return cmdEmailSend(args[1:])
	case "domain", "domains":
		return cmdEmailDomain(args[1:])
	case "message", "messages":
		return cmdEmailMessage(args[1:])
	case "suppression", "suppressions":
		return cmdEmailSuppression(args[1:])
	case "binding", "bindings":
		return cmdEmailBinding(args[1:])
	case "usage":
		return cmdEmailUsage(args[1:])
	default:
		PrintUsage(os.Stderr, emailUsage, emailDocSlug)
		return 1
	}
}

func cmdEmailDomain(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, emailDomainUsage, emailDocSlug)
		return 1
	}
	switch cliTreeStandardVerb(args[0]) {
	case subList:
		return cmdEmailDomainList(args[1:])
	case subCreate:
		return cmdEmailDomainCreate(args[1:])
	case subGet:
		return cmdEmailDomainRead(args[1:], "get")
	case "verify":
		return cmdEmailDomainRead(args[1:], "verify")
	case "delete":
		return cmdEmailDomainDelete(args[1:])
	default:
		PrintUsage(os.Stderr, emailDomainUsage, emailDocSlug)
		return 1
	}
}

func cmdEmailMessage(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, emailMessageUsage, emailDocSlug)
		return 1
	}
	switch cliTreeStandardVerb(args[0]) {
	case subList:
		return cmdEmailMessageList(args[1:])
	case subGet:
		return cmdEmailMessageGet(args[1:])
	case "events":
		return cmdEmailMessageEvents(args[1:])
	default:
		PrintUsage(os.Stderr, emailMessageUsage, emailDocSlug)
		return 1
	}
}

func cmdEmailSuppression(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, emailSuppressionUsage, emailDocSlug)
		return 1
	}
	switch cliTreeStandardVerb(args[0]) {
	case subList:
		return cmdEmailSuppressionList(args[1:])
	case subCreate:
		return cmdEmailSuppressionChange(args[1:], false)
	case "delete":
		return cmdEmailSuppressionChange(args[1:], true)
	default:
		PrintUsage(os.Stderr, emailSuppressionUsage, emailDocSlug)
		return 1
	}
}

// emailSendInput is `email send`'s flags.
type emailSendInput struct {
	from, subject, text, textFile, htmlFile, key, batch string
	to                                                  multiFlag
}

func (in emailSendInput) request() (api.SendEmailRequest, error) {
	req := api.SendEmailRequest{From: in.from, To: in.to, Subject: in.subject, Text: in.text}
	if in.textFile != "" {
		if in.text != "" {
			return req, errors.New("use --text or --text-file, not both")
		}
		raw, err := os.ReadFile(in.textFile)
		if err != nil {
			return req, err
		}
		req.Text = string(raw)
	}
	if in.htmlFile != "" {
		raw, err := os.ReadFile(in.htmlFile)
		if err != nil {
			return req, err
		}
		req.HTML = string(raw)
	}
	if req.From == "" || len(req.To) == 0 || req.Subject == "" || req.Text == "" {
		return req, errors.New("--from, --to, --subject and --text (or --text-file) are required")
	}
	return req, nil
}

func cmdEmailSend(args []string) int {
	const usage = "usage: gregale email send --from ADDRESS --to ADDRESS [--to ADDRESS...] --subject TEXT (--text TEXT | --text-file FILE) [--html-file FILE] [--idempotency-key KEY]\n       gregale email send --batch FILE"
	var in emailSendInput
	fs := newFlagSet("email send", flag.ContinueOnError)
	fs.StringVar(&in.from, "from", "", "sender address on a verified domain")
	fs.Var(&in.to, "to", "recipient address (repeat for up to 10)")
	fs.StringVar(&in.subject, "subject", "", "subject line")
	fs.StringVar(&in.text, "text", "", "plain-text body")
	fs.StringVar(&in.textFile, "text-file", "", "file holding the plain-text body")
	fs.StringVar(&in.htmlFile, "html-file", "", "file holding an HTML body")
	fs.StringVar(&in.key, "idempotency-key", "", "key that makes a retry return the first message")
	fs.StringVar(&in.batch, "batch", "", "JSON file of up to 100 messages to send in one request")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	if in.batch != "" {
		if in.from != "" || len(in.to) > 0 || in.subject != "" || in.text != "" || in.textFile != "" || in.htmlFile != "" || in.key != "" {
			return printErr("Invalid email send", errors.New("--batch takes the messages from its file; drop the other flags"))
		}
		return cmdEmailSendBatch(in.batch)
	}
	req, err := in.request()
	if err != nil {
		return printErr("Invalid email send", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	m, err := client.SendEmail(context.Background(), req, in.key)
	if err != nil {
		return printErr("Could not send email", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	_, _ = fmt.Fprintf(osStdout, "Queued message %s to %d recipient(s). Follow it with `gregale email message get %s`.\n", m.ID, len(m.Recipients), m.ID)
	return 0
}

// cmdEmailSendBatch reads {"messages": [...]} (or a bare array) and sends it.
func cmdEmailSendBatch(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return printErr("Could not read the batch file", err)
	}
	var req api.SendEmailBatchRequest
	if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, "[") {
		err = json.Unmarshal(raw, &req.Messages)
	} else {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		return printErr("Invalid batch file", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.SendEmailBatch(context.Background(), req)
	if err != nil {
		return printErr("Could not send the batch", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	refused := 0
	for i, r := range out.Results {
		if r.Error != nil {
			refused++
			_, _ = fmt.Fprintf(osStdout, "%3d  refused  %s: %s\n", i, r.Error.Code, r.Error.Detail)
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "%3d  queued   %s\n", i, r.Message.ID)
	}
	_, _ = fmt.Fprintf(osStdout, "%d queued, %d refused\n", len(out.Results)-refused, refused)
	if refused > 0 {
		return 1
	}
	return 0
}

// emailPageFlags adds --limit and --cursor.
func emailPageFlags(fs *flag.FlagSet) *api.EmailPage {
	page := &api.EmailPage{}
	fs.IntVar(&page.Limit, "limit", 0, "items per page, up to 100 (default 50)")
	fs.StringVar(&page.After, "cursor", "", "cursor printed after the previous page")
	return page
}

func printEmailNext(next string) {
	if next != "" {
		_, _ = fmt.Fprintf(osStdout, "More: --cursor %s\n", next)
	}
}

func cmdEmailDomainList(args []string) int {
	fs := newFlagSet("email domain list", flag.ContinueOnError)
	page := emailPageFlags(fs)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale email domain list [--limit N] [--cursor CURSOR]", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListEmailDomains(context.Background(), *page)
	if err != nil {
		return printErr("Could not list email domains", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Domains) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No email domains. Add one with `gregale email domain create DOMAIN`, or try the test domain with `gregale email domain create --test`.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-36s  %-32s  %s\n", "ID", "NAME", "STATUS")
	for _, d := range list.Domains {
		_, _ = fmt.Fprintf(osStdout, "%-36s  %-32s  %s\n", d.ID, d.Name, d.Status)
	}
	printEmailNext(list.Next)
	return 0
}

func cmdEmailDomainCreate(args []string) int {
	const usage = "usage: gregale email domain create DOMAIN\n       gregale email domain create --test"
	flags, positional := splitArgsForFlags(args, "test")
	fs := newFlagSet("email domain create", flag.ContinueOnError)
	test := fs.Bool("test", false, "use your Gregale test domain, which sends only to your own address")
	if err := fs.Parse(append(flags, positional...)); err != nil || (*test) == (fs.NArg() == 1) || fs.NArg() > 1 {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var d api.EmailDomain
	if *test {
		d, err = client.CreateEmailTestDomain(context.Background())
	} else {
		d, err = client.CreateEmailDomain(context.Background(), fs.Arg(0))
	}
	if err != nil {
		return printErr("Could not create the email domain", err)
	}
	return printEmailDomain(d)
}

// cmdEmailDomainRead runs `domain get` or `domain verify`.
func cmdEmailDomainRead(args []string, verb string) int {
	fs := newFlagSet("email domain "+verb, flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale email domain "+verb+" ID", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var d api.EmailDomain
	if verb == "verify" {
		d, err = client.VerifyEmailDomain(context.Background(), fs.Arg(0))
	} else {
		d, err = client.GetEmailDomain(context.Background(), fs.Arg(0))
	}
	if err != nil {
		return printErr("Could not read the email domain", err)
	}
	return printEmailDomain(d)
}

func printEmailDomain(d api.EmailDomain) int {
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %s  (%s)\n", d.ID, d.Name, d.Status)
	if d.Test {
		_, _ = fmt.Fprintln(osStdout, "Test domain: sends only to your account's own verified address.")
	}
	if len(d.Records) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nDNS records:")
		_, _ = fmt.Fprintf(osStdout, "%-5s  %-48s  %s\n", "TYPE", "NAME", "VALUE")
		for _, r := range d.Records {
			value := r.Value
			if r.Optional {
				value += "  (optional)"
			}
			_, _ = fmt.Fprintf(osStdout, "%-5s  %-48s  %s\n", r.Type, r.Name, value)
		}
	}
	if d.Status == "pending" {
		_, _ = fmt.Fprintf(osStdout, "\nPublish the records, then run `gregale email domain verify %s`.\n", d.ID)
	}
	return 0
}

func cmdEmailDomainDelete(args []string) int {
	fs := newFlagSet("email domain delete", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale email domain delete ID", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteEmailDomain(context.Background(), fs.Arg(0)); err != nil {
		return printErr("Could not delete the email domain", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": fs.Arg(0), "status": "disabled"}))
	}
	_, _ = fmt.Fprintf(osStdout, "Stopped sending from domain %s.\n", fs.Arg(0))
	return 0
}

func cmdEmailMessageList(args []string) int {
	fs := newFlagSet("email message list", flag.ContinueOnError)
	page := emailPageFlags(fs)
	status := fs.String("status", "", "only messages with a recipient in this status (for example bounced)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale email message list [--status STATUS] [--limit N] [--cursor CURSOR]", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListEmailMessages(context.Background(), *status, *page)
	if err != nil {
		return printErr("Could not list email messages", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Messages) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No messages.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-36s  %-20s  %s\n", "ID", "CREATED", "RECIPIENTS")
	for _, m := range list.Messages {
		_, _ = fmt.Fprintf(osStdout, "%-36s  %-20s  %s\n", m.ID, m.CreatedAt.UTC().Format(time.DateTime), emailRecipientSummary(m.Recipients))
	}
	printEmailNext(list.Next)
	return 0
}

// emailRecipientSummary counts recipients by status: "2 accepted, 1 bounced".
func emailRecipientSummary(recipients []api.EmailRecipient) string {
	var order []string
	counts := map[string]int{}
	for _, r := range recipients {
		if counts[r.Status] == 0 {
			order = append(order, r.Status)
		}
		counts[r.Status]++
	}
	parts := make([]string, 0, len(order))
	for _, status := range order {
		parts = append(parts, fmt.Sprintf("%d %s", counts[status], status))
	}
	return strings.Join(parts, ", ")
}

func cmdEmailMessageGet(args []string) int {
	fs := newFlagSet("email message get", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale email message get ID", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	m, err := client.GetEmailMessage(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the email message", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	_, _ = fmt.Fprintf(osStdout, "Message %s, created %s\n\n", m.ID, m.CreatedAt.UTC().Format(time.DateTime))
	_, _ = fmt.Fprintf(osStdout, "%-36s  %-12s  %-24s  %s\n", "RECIPIENT", "STATUS", "CODE", "ATTEMPTS")
	for _, r := range m.Recipients {
		_, _ = fmt.Fprintf(osStdout, "%-36s  %-12s  %-24s  %d\n", r.Address, r.Status, r.Code, r.Attempts)
	}
	return 0
}

func cmdEmailMessageEvents(args []string) int {
	fs := newFlagSet("email message events", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale email message events ID", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListEmailEvents(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not list the message's events", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	_, _ = fmt.Fprintf(osStdout, "%-20s  %-36s  %-12s  %s\n", "TIME", "RECIPIENT ID", "KIND", "CODE")
	for _, e := range list.Events {
		_, _ = fmt.Fprintf(osStdout, "%-20s  %-36s  %-12s  %s\n", e.CreatedAt.UTC().Format(time.DateTime), e.RecipientID, e.Kind, e.Code)
	}
	return 0
}

func cmdEmailSuppressionList(args []string) int {
	fs := newFlagSet("email suppression list", flag.ContinueOnError)
	page := emailPageFlags(fs)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale email suppression list [--limit N] [--cursor CURSOR]", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListEmailSuppressions(context.Background(), *page)
	if err != nil {
		return printErr("Could not list suppressions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Suppressions) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No suppressed addresses.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-40s  %-10s  %s\n", "ADDRESS", "REASON", "SINCE")
	for _, s := range list.Suppressions {
		_, _ = fmt.Fprintf(osStdout, "%-40s  %-10s  %s\n", s.Address, s.Reason, s.CreatedAt.UTC().Format(time.DateTime))
	}
	printEmailNext(list.Next)
	return 0
}

// cmdEmailSuppressionChange suppresses an address, or releases it.
func cmdEmailSuppressionChange(args []string, release bool) int {
	verb := "create"
	if release {
		verb = "delete"
	}
	fs := newFlagSet("email suppression "+verb, flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale email suppression "+verb+" ADDRESS", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	change := client.AddEmailSuppression
	if release {
		change = client.ReleaseEmailSuppression
	}
	st, err := change(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not change the suppression", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(st))
	}
	if st.Suppressed {
		_, _ = fmt.Fprintf(osStdout, "%s is suppressed: email to it is skipped.\n", st.Address)
	} else {
		_, _ = fmt.Fprintf(osStdout, "%s is no longer suppressed.\n", st.Address)
	}
	return 0
}

func cmdEmailUsage(args []string) int {
	fs := newFlagSet("email usage", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale email usage", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	u, err := client.GetEmailUsage(context.Background())
	if err != nil {
		return printErr("Could not read email usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(u))
	}
	_, _ = fmt.Fprintf(osStdout, "This month: %d of %d emails (%s plan)\n", u.Month, u.Allowance, u.Plan)
	_, _ = fmt.Fprintf(osStdout, "Today:      %d of %d\n", u.Today, u.DailyLimit)
	_, _ = fmt.Fprintf(osStdout, "Pending:    %d\n", u.Pending)
	standing := u.Standing.State
	if standing == "" {
		standing = "ok"
	}
	if u.Standing.Reason != "" {
		standing += " (" + u.Standing.Reason + ")"
	}
	_, _ = fmt.Fprintf(osStdout, "Standing:   %s\n", standing)
	return 0
}
