package main

// adr: 20261206150000 — per-consumer upstream credentials for sold MCP
// servers. Sellers declare fields (declare/list/remove, with their own login);
// a consumer sets its own values (set/unset/status) with its consumer key from
// GREGALE_CONSUMER_KEY, never an argument, and the value from stdin or a
// prompt.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

const mcpCredentialsUsage = "usage: gregale mcp server credentials declare|list|remove|set|unset|status --app SLUG [NAME] [flags]"

// consumerKeyEnv holds a consumer's key for the consumer verbs.
const consumerKeyEnv = "GREGALE_CONSUMER_KEY"

type mcpCredentialsOptions struct {
	verb, slug, name, label, helpURL, pattern, delivery string
	optional                                            bool
}

func cmdMCPCredentials(args []string) int {
	if len(args) == 0 {
		return printErr("MCP credentials", errors.New(mcpCredentialsUsage))
	}
	o := mcpCredentialsOptions{verb: args[0]}
	fs := newFlagSet("mcp-credentials-"+o.verb, flag.ContinueOnError)
	fs.StringVar(&o.slug, "app", "", "app slug")
	fs.StringVar(&o.label, "label", "", "what consumers see, e.g. \"GitHub token\" (declare)")
	fs.StringVar(&o.helpURL, "help-url", "", "https page where consumers create the credential (declare)")
	fs.StringVar(&o.pattern, "pattern", "", "regular expression a value must match (declare)")
	fs.StringVar(&o.delivery, "delivery", "", "header (default) or fetch (declare)")
	fs.BoolVar(&o.optional, "optional", false, "calls go through without it (declare)")
	timeout := fs.Duration("timeout", 30*time.Second, "API deadline")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if o.slug == "" || fs.NArg() > 1 || *timeout <= 0 {
		return printErr("MCP credentials", errors.New(mcpCredentialsUsage))
	}
	o.name = fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	switch o.verb {
	case "declare", "list", "remove":
		if !mcpGatewayForAccount() {
			return printErr("MCP credentials", errors.New("MCP gateway features are not released to this account"))
		}
		c, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		return mcpCredentialsSeller(ctx, c, o)
	case "set", "unset", "status":
		key := strings.TrimSpace(os.Getenv(consumerKeyEnv))
		if !api.ValidConsumerKeyFormat(key) {
			return printErr("MCP credentials", fmt.Errorf("set %s to your consumer key for this API", consumerKeyEnv))
		}
		return mcpCredentialsConsumer(ctx, NewClient(apiBase(), key), o)
	}
	return printErr("MCP credentials", errors.New(mcpCredentialsUsage))
}

func mcpCredentialsSeller(ctx context.Context, c *Client, o mcpCredentialsOptions) int {
	switch o.verb {
	case "list":
		list, err := c.ListConsumerCredentialFields(ctx, o.slug)
		if err != nil {
			return printErr("Could not list credential fields", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(list))
		}
		renderMCPCredentialFields(osStdout, list.Fields)
		return 0
	case "declare":
		if o.name == "" {
			return printErr("MCP credentials", errors.New("name the field: gregale mcp server credentials declare --app SLUG NAME --label LABEL"))
		}
		req := api.PutConsumerCredentialFieldRequest{Label: o.label, HelpURL: o.helpURL, Pattern: o.pattern, Delivery: o.delivery}
		if o.optional {
			no := false
			req.Required = &no
		}
		if _, err := api.NormalizeConsumerCredentialField(o.name, req); err != nil {
			return printErr("MCP credentials", err)
		}
		f, err := c.PutConsumerCredentialField(ctx, o.slug, o.name, req)
		if err != nil {
			return printErr("Could not declare the credential", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(f))
		}
		PrintOK(osStdout, "%s declared; it reaches the app as %s", f.Name, mcpCredentialDeliveryText(f))
		return 0
	case "remove":
		if o.name == "" {
			return printErr("MCP credentials", errors.New("name the field to remove"))
		}
		if err := c.DeleteConsumerCredentialField(ctx, o.slug, o.name); err != nil {
			return printErr("Could not remove the credential", err)
		}
		PrintOK(osStdout, "%s removed, with every consumer's value for it", o.name)
		return 0
	}
	return printErr("MCP credentials", errors.New(mcpCredentialsUsage))
}

func mcpCredentialDeliveryText(f api.ConsumerCredentialField) string {
	if f.Delivery == api.ConsumerCredentialDeliveryFetch {
		return "a fetch ticket in " + api.CredentialTicketHeader
	}
	return "the " + api.ConsumerCredentialHeaderName(f.Name) + " request header"
}

func renderMCPCredentialFields(w io.Writer, fields []api.ConsumerCredentialField) {
	if len(fields) == 0 {
		_, _ = fmt.Fprintln(w, "No consumer credentials declared.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tLABEL\tREQUIRED\tDELIVERY\tSET BY")
	for _, f := range fields {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%s\t%d\n", f.Name, f.Label, f.Required, f.Delivery, f.SetCount)
	}
	_ = tw.Flush()
}

func mcpCredentialsConsumer(ctx context.Context, c *Client, o mcpCredentialsOptions) int {
	switch o.verb {
	case "status":
		out, err := c.ConsumerCredentials(ctx, o.slug)
		if err != nil {
			return printErr("Could not read your credentials", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		renderConsumerCredentials(osStdout, out)
		return 0
	case "set":
		if o.name == "" {
			return printErr("MCP credentials", errors.New("name the credential to set"))
		}
		value, err := readCredentialValue()
		if err != nil {
			return printErr("MCP credentials", err)
		}
		if err := c.PutConsumerCredential(ctx, o.slug, o.name, value); err != nil {
			return printErr("Could not store the credential", err)
		}
		PrintOK(osStdout, "%s stored", o.name)
		return 0
	case "unset":
		if o.name == "" {
			return printErr("MCP credentials", errors.New("name the credential to remove"))
		}
		if err := c.DeleteConsumerCredential(ctx, o.slug, o.name); err != nil {
			return printErr("Could not remove the credential", err)
		}
		PrintOK(osStdout, "%s removed", o.name)
		return 0
	}
	return printErr("MCP credentials", errors.New(mcpCredentialsUsage))
}

func renderConsumerCredentials(w io.Writer, out api.ConsumerCredentialsResponse) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tLABEL\tREQUIRED\tSET")
	for _, c := range out.Credentials {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%t\n", c.Name, c.Label, c.Required, c.Set)
	}
	_ = tw.Flush()
	if out.SetupURL != "" {
		_, _ = fmt.Fprintf(w, "Or set them in a browser: %s\n", out.SetupURL)
	}
}

// readCredentialValue asks for the value without echo on a terminal, else
// reads one line from stdin. Never from an argument, so it stays out of
// shell history and process lists.
func readCredentialValue() (string, error) {
	if f, ok := osStdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if nonInteractive {
			return "", errors.New("pipe the value on stdin")
		}
		_, _ = fmt.Fprint(osStderr, "Value: ")
		raw, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(osStderr)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(raw)), nil
	}
	raw, err := io.ReadAll(io.LimitReader(osStdin, api.ConsumerCredentialValueMaxBytes+2))
	if err != nil {
		return "", err
	}
	value := strings.TrimRight(string(raw), "\r\n")
	if value == "" {
		return "", errors.New("no value on stdin")
	}
	return value, nil
}
