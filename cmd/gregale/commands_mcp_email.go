package main

// adr: 20261209184217 — `gregale mcp server email`: whether Gregale emails
// a sold server's consumers about breaking tool changes.

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdMCPEmail(args []string) int {
	if len(args) == 0 || (args[0] != "get" && args[0] != "set") {
		return printErr("MCP email", errors.New("usage: gregale mcp server email get|set --app SLUG [on|off]"))
	}
	verb := args[0]
	fs := newFlagSet("mcp-email-"+verb, flag.ContinueOnError)
	slug := fs.String("app", "", "app slug")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	if *slug == "" {
		return printErr("MCP email", errors.New("--app is required"))
	}
	want := false
	switch {
	case verb == "get" && fs.NArg() != 0:
		return printErr("MCP email", errors.New("get takes no arguments"))
	case verb == "set" && (fs.NArg() != 1 || (fs.Arg(0) != "on" && fs.Arg(0) != "off")):
		return printErr("MCP email", errors.New("set takes on or off"))
	case verb == "set":
		want = fs.Arg(0) == "on"
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.MCPConsumerEmailResponse
	if verb == "get" {
		resp, err = c.GetMCPConsumerEmail(context.Background(), *slug)
	} else {
		resp, err = c.PutMCPConsumerEmail(context.Background(), *slug, want)
	}
	if err != nil {
		return printErr("Could not "+verb+" MCP consumer email", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	state := "off"
	if resp.Enabled {
		state = "on: breaking tool changes are emailed to consumers with a verified address"
	}
	_, _ = fmt.Fprintf(osStdout, "Consumer email for %s: %s\n", resp.App, state)
	return 0
}
