package main

// `gregale agent oauth client` and `gregale agent connection` (dispatched as
// `agents oauth-clients` and `agents connections`; ADR-20261027090017
// amendment 1): the seller's OAuth clients, and what each customer connected
// through them. Like the other agents commands they stay out of customer
// discovery until the capability is released.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentOAuthClientsUsage      = "usage: gregale agent oauth client <list|create|delete> [args]"
	agentOAuthClientCreateUsage = "usage: gregale agent oauth client create --provider ID --name NAME --client-id ID --return-origin URL [--from-stdin|--secret-env NAME] [--tenant ID] [--json]"
	agentConnectionsUsage       = "usage: gregale agent connection <list|get|start|revoke> [args]"
	agentConnectionStartUsage   = "usage: gregale agent connection start --tenant ID --provider ID --scope SCOPE --return-url URL [--json]"
)

func cmdAgentOAuthClients(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentOAuthClientsUsage, "agents")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdAgentOAuthClientList(args[1:])
	case "create":
		return cmdAgentOAuthClientCreate(args[1:])
	case "delete":
		return cmdAgentOAuthClientDelete(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "agents oauth-clients", nestedCliCommand("agents", "oauth-clients"), args[0])
}

func cmdAgentConnections(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentConnectionsUsage, "agents")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdAgentConnectionList(args[1:])
	case "get":
		return cmdAgentConnectionGet(args[1:])
	case "start":
		return cmdAgentConnectionStart(args[1:])
	case "revoke":
		return cmdAgentConnectionRevoke(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "agents connections", nestedCliCommand("agents", "connections"), args[0])
}

func cmdAgentOAuthClientList(args []string) int {
	fs := newFlagSet("agents oauth-clients list", flag.ContinueOnError)
	client, code := agentConnectionArgs(fs, args, 0, "usage: gregale agent oauth client list [--json]", nil)
	if client == nil {
		return code
	}
	out, err := client.ListOAuthClients(context.Background())
	if err != nil {
		return printErr("Could not list the OAuth clients", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No OAuth clients.")
	} else {
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tPROVIDER\tNAME\tTENANT\tSECRET\tRETURN ORIGINS")
		for _, o := range out.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(o.ID), terminalSafe(o.Provider), terminalSafe(terminalSafeLine(o.Name, 40)),
				terminalSafe(orDefault(o.Tenant, "all")), map[bool]string{true: "stored", false: "none"}[o.HasSecret], terminalSafe(strings.Join(o.ReturnOrigins, ",")))
		}
		_ = tw.Flush()
	}
	_, _ = fmt.Fprintf(osStdout, "Redirect URI to register at each provider: %s\n", terminalSafe(out.RedirectURI))
	return 0
}

func cmdAgentOAuthClientCreate(args []string) int {
	fs := newFlagSet("agents oauth-clients create", flag.ContinueOnError)
	var in api.CreateOAuthClientRequest
	var origins repeatedFlag
	fs.StringVar(&in.Provider, "provider", "", "provider ID")
	fs.StringVar(&in.Name, "name", "", "your product's name")
	fs.StringVar(&in.ClientID, "client-id", "", "OAuth client ID")
	fs.StringVar(&in.Tenant, "tenant", "", "platform tenant ID")
	fs.Var(&origins, "return-origin", "origin customers return to")
	stdin := fs.Bool("from-stdin", false, "read the client secret from stdin")
	env := fs.String("secret-env", "", "variable holding the client secret")
	client, code := agentConnectionArgs(fs, args, 0, agentOAuthClientCreateUsage, func() bool {
		return in.Provider != "" && in.Name != "" && in.ClientID != "" && len(origins) > 0
	})
	if client == nil {
		return code
	}
	in.ReturnOrigins = origins
	if *stdin || *env != "" {
		secret, err := readInboundSigningSecret(*stdin, *env)
		if err != nil {
			return printErr("Could not read the client secret", err)
		}
		in.ClientSecret = secret
	}
	out, err := client.CreateOAuthClient(context.Background(), in)
	if err != nil {
		return printErr("Could not register the OAuth client", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Registered OAuth client %s for %s", terminalSafe(out.ID), terminalSafe(out.Provider))
	return 0
}

func cmdAgentOAuthClientDelete(args []string) int {
	fs := newFlagSet("agents oauth-clients delete", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "skip the confirmation")
	client, code := agentConnectionArgs(fs, args, 1, "usage: gregale agent oauth client delete <id> [--yes]", nil)
	if client == nil {
		return code
	}
	id := fs.Arg(0)
	if !*yes {
		if code := confirmYesNo("Delete OAuth client "+terminalSafe(id)+"?", "--yes", "agent oauth client delete"); code != 0 {
			return code
		}
	}
	if err := client.DeleteOAuthClient(context.Background(), id); err != nil {
		return printErr("Could not delete the OAuth client", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "deleted": true}))
	}
	PrintOK(osStdout, "Deleted OAuth client %s", terminalSafe(id))
	return 0
}

func cmdAgentConnectionList(args []string) int {
	fs := newFlagSet("agents connections list", flag.ContinueOnError)
	tenant := fs.String("tenant", "", "platform tenant ID")
	after := fs.String("after", "", "last connection ID of the page before")
	limit := fs.Int("limit", 50, "page size")
	client, code := agentConnectionArgs(fs, args, 0, "usage: gregale agent connection list [--tenant ID] [--limit N] [--after ID] [--json]", nil)
	if client == nil {
		return code
	}
	out, err := client.ListTenantConnections(context.Background(), *tenant, *after, *limit)
	if err != nil {
		return printErr("Could not list the connections", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No connections.")
		return 0
	}
	printTenantConnections(out.Items)
	if out.NextAfter != "" {
		_, _ = fmt.Fprintf(osStdout, "More connections: pass --after %s\n", terminalSafe(out.NextAfter))
	}
	return 0
}

func printTenantConnections(items []api.TenantConnection) {
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tTENANT\tPROVIDER\tSTATE\tREASON\tCONNECTED\tSCOPES")
	for _, c := range items {
		connected := "-"
		if c.ConnectedAt != nil {
			connected = c.ConnectedAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(c.ID), terminalSafe(c.Tenant), terminalSafe(c.Provider),
			terminalSafe(c.State), terminalSafe(orDefault(c.Reason, "-")), connected, terminalSafe(strings.Join(c.Scopes, ",")))
	}
	_ = tw.Flush()
}

func cmdAgentConnectionGet(args []string) int {
	fs := newFlagSet("agents connections get", flag.ContinueOnError)
	client, code := agentConnectionArgs(fs, args, 1, "usage: gregale agent connection get <id> [--json]", nil)
	if client == nil {
		return code
	}
	out, err := client.GetTenantConnection(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the connection", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printTenantConnections([]api.TenantConnection{out})
	return 0
}

func cmdAgentConnectionStart(args []string) int {
	fs := newFlagSet("agents connections start", flag.ContinueOnError)
	var in api.StartTenantConnectionRequest
	var scopes repeatedFlag
	fs.StringVar(&in.Tenant, "tenant", "", "platform tenant ID")
	fs.StringVar(&in.Provider, "provider", "", "provider ID")
	fs.StringVar(&in.ReturnURL, "return-url", "", "page the customer comes back to")
	fs.Var(&scopes, "scope", "access to ask for")
	client, code := agentConnectionArgs(fs, args, 0, agentConnectionStartUsage, func() bool {
		return in.Tenant != "" && in.Provider != "" && in.ReturnURL != "" && len(scopes) > 0
	})
	if client == nil {
		return code
	}
	in.Scopes = scopes
	out, err := client.StartTenantConnection(context.Background(), in)
	if err != nil {
		return printErr("Could not start the connection", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Connection %s waits for the customer", terminalSafe(out.Connection.ID))
	_, _ = fmt.Fprintf(osStdout, "Send only this customer the link. It works once, until %s, and is not shown again:\n%s\n",
		out.ExpiresAt.UTC().Format(time.RFC3339), terminalSafe(out.URL))
	return 0
}

func cmdAgentConnectionRevoke(args []string) int {
	fs := newFlagSet("agents connections revoke", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "skip the confirmation")
	client, code := agentConnectionArgs(fs, args, 1, "usage: gregale agent connection revoke <id> [--yes] [--json]", nil)
	if client == nil {
		return code
	}
	id := fs.Arg(0)
	if !*yes {
		if code := confirmYesNo("Revoke connection "+terminalSafe(id)+"? The customer has to connect again.", "--yes", "agent connection revoke"); code != 0 {
			return code
		}
	}
	out, err := client.RevokeTenantConnection(context.Background(), id)
	if err != nil {
		return printErr("Could not revoke the connection", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Connection %s is %s", terminalSafe(out.ID), terminalSafe(out.State))
	return 0
}

// agentConnectionArgs parses a command's flags, checks its positionals and
// signs in. A nil client means the command ends with the code.
func agentConnectionArgs(fs *flag.FlagSet, args []string, positionals int, usage string, valid func() bool) (*Client, int) {
	if err := parseInterspersed(fs, args); err != nil {
		return nil, 1
	}
	if fs.NArg() != positionals || positionals > 0 && fs.Arg(0) == "" || valid != nil && !valid() {
		PrintUsage(os.Stderr, usage, "agents")
		return nil, 1
	}
	client, err := authedClient()
	if err != nil {
		return nil, printErr("Not logged in", err)
	}
	return client, 0
}
