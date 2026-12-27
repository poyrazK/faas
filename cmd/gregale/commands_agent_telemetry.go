package main

// `gregale agent telemetry` (ADR-20261222121500 amendment 4): the
// OpenTelemetry endpoints an account's finished agent runs go to.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentTelemetryUsage       = "usage: gregale agent telemetry <list|create|update|delete> [args]"
	agentTelemetryCreateUsage = "usage: gregale agent telemetry create <name> (--preset NAME [--region R] [--project P] | --endpoint URL [--auth bearer|basic|header] [--auth-header NAME]) [--secret GROUP/KEY] [--header 'Name: value']... [--content]"
	agentTelemetryUpdateUsage = "usage: gregale agent telemetry update <name> [--secret GROUP/KEY] [--content|--no-content] [--enable|--disable]"
	agentTelemetryDeleteUsage = "usage: gregale agent telemetry delete <name>"
)

func cmdAgentTelemetry(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case subList:
			return cmdAgentTelemetryList(args[1:])
		case "create":
			return cmdAgentTelemetryCreate(args[1:])
		case "update":
			return cmdAgentTelemetryUpdate(args[1:])
		case "delete":
			return cmdAgentTelemetryDelete(args[1:])
		}
	}
	PrintUsage(os.Stderr, agentTelemetryUsage, "agents")
	return 1
}

func cmdAgentTelemetryList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale agent telemetry list", "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AgentTelemetry(context.Background())
	if err != nil {
		return printErr("Could not list telemetry destinations", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Destinations))
	}
	if len(out.Destinations) == 0 {
		printEmptyResult("telemetry destinations", "create one with gregale agent telemetry create <name> --preset honeycomb --secret GROUP/KEY", "")
		return 0
	}
	for _, d := range out.Destinations {
		content := ""
		if d.IncludeContent {
			content = "  with content"
		}
		_, _ = fmt.Fprintf(osStdout, "%-24s %s  %s%s\n", d.Name, terminalSafe(d.Endpoint), agentTelemetryState(d), content)
		if d.LastError != "" {
			_, _ = fmt.Fprintf(osStdout, "  last error: %s\n", terminalSafe(d.LastError))
		}
		if d.DroppedTotal > 0 {
			_, _ = fmt.Fprintf(osStdout, "  dropped: %d runs\n", d.DroppedTotal)
		}
	}
	return 0
}

func agentTelemetryState(d api.AgentTelemetryDestination) string {
	switch {
	case !d.Enabled:
		return "disabled"
	case d.LastError != "":
		return "failing"
	case d.LastSuccessAt == nil:
		return "nothing sent yet"
	}
	return fmt.Sprintf("%d runs sent, last %s", d.SentTotal, d.LastSuccessAt.Local().Format(time.DateTime))
}

func cmdAgentTelemetryCreate(args []string) int {
	fs := newFlagSet("agents telemetry create", flag.ContinueOnError)
	var req api.CreateAgentTelemetryRequest
	fs.StringVar(&req.Preset, "preset", "", "a known tool: "+strings.Join(api.AgentTelemetryPresets(), ", "))
	fs.StringVar(&req.Region, "region", "", "the tool's region")
	fs.StringVar(&req.Project, "project", "", "the tool's project")
	fs.StringVar(&req.Endpoint, "endpoint", "", "the https base URL of an OTLP/HTTP receiver")
	fs.StringVar(&req.Secret, "secret", "", "the credential, as GROUP/KEY of a secret group")
	fs.StringVar(&req.Auth, "auth", "", "how the secret is sent: bearer, basic or header")
	fs.StringVar(&req.AuthHeader, "auth-header", "", "the header that carries the secret")
	fs.BoolVar(&req.IncludeContent, "content", false, "also send recorded prompts, answers and tool results")
	var headers multiFlag
	fs.Var(&headers, "header", "a header that is not secret, as `Name: value` (repeatable)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || (req.Preset == "") == (req.Endpoint == "") {
		PrintUsage(os.Stderr, agentTelemetryCreateUsage, "agents")
		return 1
	}
	req.Name = fs.Arg(0)
	for _, h := range headers {
		name, value, ok := strings.Cut(h, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			printCommandValidation(os.Stderr, "--header takes 'Name: value'\n")
			return 1
		}
		if req.Headers == nil {
			req.Headers = map[string]string{}
		}
		req.Headers[name] = value
	}
	if _, err := req.ResolvePreset(); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.CreateAgentTelemetry(context.Background(), req)
	if err != nil {
		return printErr("Could not create the telemetry destination", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	PrintOK(osStdout, "Created telemetry destination %s (%s)", d.Name, terminalSafe(d.Endpoint))
	_, _ = fmt.Fprintln(osStdout, "Runs that finish from now on are sent within a minute; check it with gregale agent telemetry list")
	return 0
}

func cmdAgentTelemetryUpdate(args []string) int {
	fs := newFlagSet("agents telemetry update", flag.ContinueOnError)
	secret := fs.String("secret", "", "the new credential, as GROUP/KEY of a secret group")
	content := fs.Bool("content", false, "also send recorded prompts, answers and tool results")
	noContent := fs.Bool("no-content", false, "send steps only")
	enable := fs.Bool("enable", false, "send again")
	disable := fs.Bool("disable", false, "stop sending and drop the runs that wait")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *content && *noContent || *enable && *disable || *secret == "" && !*content && !*noContent && !*enable && !*disable {
		PrintUsage(os.Stderr, agentTelemetryUpdateUsage, "agents")
		return 1
	}
	var req api.UpdateAgentTelemetryRequest
	if *secret != "" {
		req.Secret = secret
	}
	if *content || *noContent {
		req.IncludeContent = content
	}
	if *enable || *disable {
		req.Enabled = enable
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.UpdateAgentTelemetry(context.Background(), fs.Arg(0), req)
	if err != nil {
		return printErr("Could not change the telemetry destination", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	PrintOK(osStdout, "Changed telemetry destination %s", d.Name)
	return 0
}

func cmdAgentTelemetryDelete(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, agentTelemetryDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentTelemetry(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the telemetry destination", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted telemetry destination %s", args[0])
	}
	return 0
}
