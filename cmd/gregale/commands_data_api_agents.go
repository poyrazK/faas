// adr: 20261205134954 — data-api agents gives each MCP agent connection its
// own tables, functions, subject and read-only switch on the Data API.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	dataAPIAgentsUsage         = "usage: gregale data-api agents <add|list|remove|mode|activity> NAME ..."
	dataAPIAgentsAddUsage      = "usage: gregale data-api agents add NAME AGENT --connection ID [--tables T[,...]] [--functions F[,...]] [--subject SUBJECT] [--read-only] [--scope STAGE]"
	dataAPIAgentsListUsage     = "usage: gregale data-api agents list NAME [--scope STAGE]"
	dataAPIAgentsRemoveUsage   = "usage: gregale data-api agents remove NAME AGENT [--scope STAGE]"
	dataAPIAgentsModeUsage     = "usage: gregale data-api agents mode set NAME all|only-listed [--scope STAGE]"
	dataAPIAgentsActivityUsage = "usage: gregale data-api agents activity NAME [--agent AGENT] [--limit N]"
)

func cmdDataAPIAgents(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, dataAPIAgentsUsage, "data-api")
		return 1
	}
	switch args[0] {
	case "add":
		return cmdDataAPIAgentsAdd(args[1:])
	case "list":
		return cmdDataAPIAgentsList(args[1:])
	case "remove":
		return cmdDataAPIAgentsRemove(args[1:])
	case "mode":
		return cmdDataAPIAgentsMode(args[1:])
	case "activity":
		return cmdDataAPIAgentsActivity(args[1:])
	}
	PrintUsage(os.Stderr, dataAPIAgentsUsage, "data-api")
	return 1
}

func cmdDataAPIAgentsAdd(args []string) int {
	fs := newFlagSet("data-api agents add", flag.ContinueOnError)
	scope := dataAPIAgentsScopeFlag(fs)
	connection := fs.String("connection", "", "the agent's connection id, from `gregale mcp connection list`")
	tables := fs.String("tables", "", "tables and views the agent may use, comma-separated (with neither list: all)")
	functions := fs.String("functions", "", "functions the agent may call, comma-separated (with --tables alone: none)")
	subject := fs.String("subject", "", "the subject the agent acts as, for row-level security (default: the API's)")
	readOnly := fs.Bool("read-only", false, "the agent may only read")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || *connection == "" {
		PrintUsage(os.Stderr, dataAPIAgentsAddUsage, "data-api")
		return 1
	}
	if !api.ValidDataAPIMCPAgentName(fs.Arg(1)) {
		return printErr("Invalid agent name", fmt.Errorf("%q must start with a letter and use 1-%d lowercase letters, digits or hyphens", fs.Arg(1), api.DataAPIMCPAgentNameMaxBytes))
	}
	req := api.DataAPIMCPAgentScopeRequest{ConnectionID: *connection, Tables: splitList(*tables), Functions: splitList(*functions), Subject: *subject, ReadOnly: *readOnly}
	var err error
	if req.Tables, req.Functions, err = req.Normalize(); err != nil {
		return printErr("Invalid agent scope", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	scope, err := client.PutDataAPIMCPAgentIn(context.Background(), fs.Arg(0), dataAPIMCPEnvironment(*scope), fs.Arg(1), req)
	if err != nil {
		return printErr("Could not set the agent's scope", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(scope))
	}
	_, _ = fmt.Fprintf(osStdout, "%s now reaches %s's Data API as %s.\n", scope.Name, fs.Arg(0), dataAPIAgentReach(scope))
	if !scope.ConnectionLive {
		_, _ = fmt.Fprintf(osStdout, "No live connection has id %s yet; the scope applies once it connects.\n", scope.ConnectionID)
	}
	return 0
}

func cmdDataAPIAgentsList(args []string) int {
	fs := newFlagSet("data-api agents list", flag.ContinueOnError)
	scope := dataAPIAgentsScopeFlag(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIAgentsListUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	agents, err := client.DataAPIMCPAgentsIn(context.Background(), fs.Arg(0), dataAPIMCPEnvironment(*scope))
	if err != nil {
		return printErr("Could not list agents", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(agents))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIAgentsText(fs.Arg(0), agents))
	return 0
}

func cmdDataAPIAgentsRemove(args []string) int {
	fs := newFlagSet("data-api agents remove", flag.ContinueOnError)
	scope := dataAPIAgentsScopeFlag(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || !api.ValidDataAPIMCPAgentName(fs.Arg(1)) {
		PrintUsage(os.Stderr, dataAPIAgentsRemoveUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteDataAPIMCPAgentIn(context.Background(), fs.Arg(0), dataAPIMCPEnvironment(*scope), fs.Arg(1)); err != nil {
		return printErr("Could not remove the agent", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": fs.Arg(0), "agent": fs.Arg(1), "removed": true}))
	}
	_, _ = fmt.Fprintf(osStdout, "Removed %s. Its connection now gets the API's default access, or none when only listed agents may connect.\n", fs.Arg(1))
	return 0
}

func cmdDataAPIAgentsMode(args []string) int {
	fs := newFlagSet("data-api agents mode", flag.ContinueOnError)
	scope := dataAPIAgentsScopeFlag(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIAgentsModeUsage, "data-api")
		return 1
	}
	req := api.DataAPIMCPAgentsModeRequest{Mode: fs.Arg(1)}
	if err := req.Validate(); err != nil {
		return printErr("Invalid mode", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	agents, err := client.SetDataAPIMCPAgentsModeIn(context.Background(), fs.Arg(0), dataAPIMCPEnvironment(*scope), req.Mode)
	if err != nil {
		return printErr("Could not set the mode", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(agents))
	}
	if agents.Mode == api.DataAPIMCPAgentsOnlyListed {
		_, _ = fmt.Fprintf(osStdout, "Only listed agents may use %s's Data API now (%d listed). Your own keys keep working.\n", fs.Arg(0), len(agents.Agents))
	} else {
		_, _ = fmt.Fprintf(osStdout, "Unlisted agents use %s's Data API with its default access again.\n", fs.Arg(0))
	}
	return 0
}

func cmdDataAPIAgentsActivity(args []string) int {
	fs := newFlagSet("data-api agents activity", flag.ContinueOnError)
	agent := fs.String("agent", "", "only this agent's activity")
	limit := fs.Int("limit", api.DataAPIMCPAgentActivityLimit, fmt.Sprintf("events to show, at most %d", api.DataAPIMCPAgentActivityMax))
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIAgentsActivityUsage, "data-api")
		return 1
	}
	if *limit < 1 || *limit > api.DataAPIMCPAgentActivityMax {
		return printErr("Invalid limit", fmt.Errorf("--limit must be 1 to %d (limit %d, observed %d)", api.DataAPIMCPAgentActivityMax, api.DataAPIMCPAgentActivityMax, *limit))
	}
	if *agent != "" && !api.ValidDataAPIMCPAgentName(*agent) {
		return printErr("Invalid agent name", fmt.Errorf("%q is not an agent name", *agent))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	events, err := dataAPIAgentActivity(context.Background(), client, fs.Arg(0), *agent, *limit)
	if err != nil {
		return printErr("Could not read agent activity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(events))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIAgentActivityText(fs.Arg(0), events))
	return 0
}

// dataAPIAgentActivity reads the newest audited MCP data requests: writes,
// deletes, signed links and refusals. Reads are not audited.
func dataAPIAgentActivity(ctx context.Context, client *api.Client, slug, agent string, limit int) ([]api.DataAPIMCPAgentEvent, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return nil, err
	}
	return client.DataAPIMCPAgentActivity(ctx, app.ID, slug, agent, limit)
}

// dataAPIShortID is the first block of a connection id, enough to tell connections
// apart in a table.
func dataAPIShortID(id string) string {
	if before, _, ok := strings.Cut(id, "-"); ok {
		return before
	}
	return id
}

func dataAPIAgentActivityText(slug string, events []api.DataAPIMCPAgentEvent) string {
	if len(events) == 0 {
		return fmt.Sprintf("No recent agent writes, deletes, file links or refusals on %s. Reads are not recorded.\n", slug)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-25s %-16s %-10s %-28s %s\n", "AT", "AGENT", "OPERATION", "TARGET", "RESULT")
	for _, e := range events {
		who := e.Agent
		if who == "" {
			who = "-"
		}
		result := fmt.Sprint(e.Status)
		if e.Kind == api.DataAPIMCPAgentAuditPrefix+"refused" {
			result = "refused: " + strings.ReplaceAll(e.Reason, "_", " ")
			if e.Agent == "" && e.ConnectionID != "" {
				who = dataAPIShortID(e.ConnectionID)
			}
		}
		fmt.Fprintf(&b, "%-25s %-16s %-10s %-28s %s\n", e.At, who, e.Operation, e.Target, result)
	}
	return b.String()
}

func dataAPIAgentsText(slug string, agents api.DataAPIMCPAgentsResponse) string {
	var b strings.Builder
	if agents.Mode == api.DataAPIMCPAgentsOnlyListed {
		fmt.Fprintf(&b, "Only listed agents may use %s's Data API.\n", slug)
	} else {
		fmt.Fprintf(&b, "Unlisted agents get %s's default Data API access.\n", slug)
	}
	if len(agents.Agents) == 0 {
		fmt.Fprintf(&b, "No agents listed. Add one with `gregale data-api agents add %s AGENT --connection ID`.\n", slug)
		return b.String()
	}
	fmt.Fprintf(&b, "%-20s %-10s %s\n", "AGENT", "CONNECTION", "ACCESS")
	for _, scope := range agents.Agents {
		connection := dataAPIShortID(scope.ConnectionID)
		if !scope.ConnectionLive {
			connection += " (gone)"
		}
		fmt.Fprintf(&b, "%-20s %-10s %s\n", scope.Name, connection, dataAPIAgentReach(scope))
	}
	return b.String()
}

// dataAPIAgentReach says in a phrase what an agent's scope lets it do.
func dataAPIAgentReach(scope api.DataAPIMCPAgentScope) string {
	parts := []string{}
	if scope.ReadOnly {
		parts = append(parts, "read-only")
	} else {
		parts = append(parts, "read-write")
	}
	if len(scope.Tables) == 0 && len(scope.Functions) == 0 {
		parts = append(parts, "all tables and functions")
	} else {
		parts = append(parts, dataAPIAgentList("tables", scope.Tables), dataAPIAgentList("functions", scope.Functions))
	}
	if scope.Subject != "" {
		parts = append(parts, "as "+scope.Subject)
	}
	return strings.Join(parts, ", ")
}

func dataAPIAgentList(what string, names []string) string {
	if len(names) == 0 {
		return "no " + what
	}
	return what + " " + strings.Join(names, " ")
}

// dataAPIAgentsScopeFlag is --scope: a stage environment keeps its own agent
// scopes with its own MCP key (ADR-590 amendment 2026-12-18).
func dataAPIAgentsScopeFlag(fs *flag.FlagSet) *string {
	return fs.String("scope", api.DefaultEnvScope, "the stage environment whose MCP key the agents use (default: production)")
}
