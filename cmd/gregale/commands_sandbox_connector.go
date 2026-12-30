package main

// `gregale sandbox connector` (ADR-20261226073706): register a connector to
// the account's own network and run it there. A session created with
// --connector reaches the services it serves.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
)

const (
	sandboxConnectorUsage       = "usage: gregale sandbox connector <list|create|rm|run> [args]"
	sandboxConnectorCreateUsage = "usage: gregale sandbox connector create <name>"
	sandboxConnectorRmUsage     = "usage: gregale sandbox connector delete <name>"
	sandboxConnectorRunUsage    = "usage: GREGALE_CONNECTOR_TOKEN=... gregale sandbox connector run --service NAME=HOST:PORT..."

	sandboxConnectorTokenEnv = "GREGALE_CONNECTOR_TOKEN"
)

func cmdSandboxConnector(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxConnectorUsage, "sandbox-connector")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxConnectorList(args[1:])
	case subCreate:
		return cmdSandboxConnectorCreate(args[1:])
	case subRm:
		return cmdSandboxConnectorRm(args[1:])
	case "run":
		return cmdSandboxConnectorRun(args[1:])
	}
	PrintUsage(os.Stderr, sandboxConnectorUsage, "sandbox-connector")
	return 1
}

func cmdSandboxConnectorList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox connector list", "sandbox-connector")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxConnectors(context.Background())
	if err != nil {
		return printErr("Could not list connectors", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Connectors))
	}
	if len(out.Connectors) == 0 {
		printEmptyResult("connectors", "create one with gregale sandbox connector create <name>", "")
		return 0
	}
	for _, c := range out.Connectors {
		line := fmt.Sprintf("%-32s %-12s", c.Name, c.State)
		if c.Processes > 1 {
			line += fmt.Sprintf(" %d processes ", c.Processes)
		}
		_, _ = fmt.Fprintln(osStdout, strings.TrimRight(line+" "+strings.Join(c.Services, ", "), " "))
	}
	return 0
}

func cmdSandboxConnectorCreate(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, sandboxConnectorCreateUsage, "sandbox-connector")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	c, err := client.CreateSandboxConnector(context.Background(), api.CreateSandboxConnectorRequest{Name: args[0]})
	if err != nil {
		return printErr("Could not create the connector", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	PrintOK(osStdout, "Created connector %s", c.Name)
	_, _ = fmt.Fprintf(osStdout, "\nToken, shown only now:\n  %s\n\nRun it inside your network:\n  %s=<token> gregale sandbox connector run --service orders-db=10.0.3.7:5432\n",
		c.Token, sandboxConnectorTokenEnv)
	return 0
}

func cmdSandboxConnectorRm(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, sandboxConnectorRmUsage, "sandbox-connector")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxConnector(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the connector", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"name": args[0], "deleted": true}))
	}
	PrintOK(osStdout, "Deleted connector %s; its open connections close within seconds", args[0])
	return 0
}

// cmdSandboxConnectorRun needs no login: the connector's token is all it uses.
func cmdSandboxConnectorRun(args []string) int {
	fs := newFlagSet("sandbox connector run", flag.ContinueOnError)
	var services multiFlag
	fs.Var(&services, "service", "a service sessions may reach, NAME=HOST:PORT (repeatable)")
	quiet := fs.Bool("quiet", false, "do not print a line for each connection")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		PrintUsage(os.Stderr, sandboxConnectorRunUsage, "sandbox-connector")
		return 1
	}
	list, err := sandboxconnector.ParseServices(services)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	token := strings.TrimSpace(os.Getenv(sandboxConnectorTokenEnv))
	if !sandboxconnector.ValidToken(token) {
		printCommandValidation(os.Stderr, "set %s to the token that `gregale sandbox connector create` printed\n", sandboxConnectorTokenEnv)
		return 1
	}
	base, err := connectorAPI(apiBase())
	if err != nil {
		return printErr("Invalid API URL", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	log := &connectorLog{quiet: *quiet}
	err = (&sandboxconnector.Runner{API: base, Token: token, Services: list, State: log.state, Event: log.event}).Run(ctx)
	if errors.Is(err, sandboxconnector.ErrUnauthorized) {
		return printErr("Connector refused", errors.New("the token is not valid; it may have been deleted with `gregale sandbox connector delete`"))
	}
	if err != nil && ctx.Err() == nil {
		return printErr("Connector stopped", err)
	}
	return 0
}

// connectorAPI refuses to send the token in the clear.
func connectorAPI(raw string) (*url.URL, error) {
	base, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(base.Hostname()); base.Scheme != "https" && (base.Scheme != "http" || ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("a connector's token needs HTTPS")
	}
	return base, nil
}

// connectorLog prints what a running connector does, one line each.
type connectorLog struct {
	mu    sync.Mutex
	quiet bool
}

func (l *connectorLog) print(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = fmt.Fprintf(osStdout, time.Now().Format(time.RFC3339)+" "+format+"\n", args...)
}

func (l *connectorLog) state(connected bool, err error) {
	switch {
	case connected:
		l.print("connected")
	case err != nil:
		l.print("disconnected, reconnecting: %v", err)
	default:
		l.print("disconnected, reconnecting")
	}
}

func (l *connectorLog) event(e sandboxconnector.Event) {
	switch {
	case e.Err != nil:
		l.print("refused %s service=%q: %v", connectorCaller(e), e.Service, e.Err)
	case !l.quiet:
		l.print("closed %s service=%s after=%s", connectorCaller(e), e.Service, e.Duration.Round(time.Millisecond))
	}
}

// connectorCaller names the session or the agent run that asked for e.
func connectorCaller(e sandboxconnector.Event) string {
	if e.AgentRunID != "" {
		return "agent_run=" + e.AgentRunID
	}
	return "sandbox=" + e.SandboxID
}
