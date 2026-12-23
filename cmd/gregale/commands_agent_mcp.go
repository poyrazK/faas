package main

import (
	"flag"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentmcp"
)

// Generate offline so the operator can review the exact task and delegation
// before publishing it through the existing versioned Run task CLI.
func cmdAgentMCPGenerate(args []string) int {
	const usage = "usage: gregale agent mcp generate <connection> --version N --endpoint UUID --integration UUID --tools NAMES [--path /mcp]"
	fs := newFlagSet("agent mcp generate", flag.ContinueOnError)
	version := fs.Int("version", 0, "immutable version")
	endpoint := fs.String("endpoint", "", "agent inbox endpoint UUID")
	integration := fs.String("integration", "", "managed Runs integration UUID")
	path := fs.String("path", "/mcp", "MCP endpoint path")
	tools := fs.String("tools", "", "reviewed read-only tool names, comma-separated")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *version == 0 || *endpoint == "" || *integration == "" || *tools == "" {
		PrintUsage(os.Stderr, usage, "agents")
		return 1
	}
	task, err := agentmcp.Definition(fs.Arg(0), *version, *endpoint, *integration, *path, strings.Split(*tools, ","))
	if err != nil {
		return printErr("Could not generate the MCP connection", err)
	}
	return jsonOut(writeJSON(task))
}
