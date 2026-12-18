package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const mcpLimitsUsage = "usage: gregale mcp connection limit get <id> | --self or gregale mcp connection limit set <id> [--sandboxes N|default] [--run-sandboxes N|default] [--writes-per-minute N|default] [--default] [--resume]"

// cmdMCPConnectionLimits shows or sets an agent connection's runaway
// guardrails (ADR-20261213183141 §5).
func cmdMCPConnectionLimits(verb string, args []string) int {
	fs := newFlagSet("mcp-connections-limits", flag.ContinueOnError)
	self := fs.Bool("self", false, "the calling agent's own limits (with its agent key)")
	sandboxes := fs.String("sandboxes", "", "open sandboxes the agent may hold, or default")
	runSandboxes := fs.String("run-sandboxes", "", "open sandboxes one keyless CI run may hold, or default")
	writes := fs.String("writes-per-minute", "", "writes a minute, or default")
	def := fs.Bool("default", false, "return every limit to the plan's default")
	resume := fs.Bool("resume", false, "end a pause the failure breaker started")
	flags, positional := splitArgsForFlags(args, "self", "default", "resume")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	id, err := limitsTarget(*self, positional)
	if err != nil {
		return printErr("Agent limits", err)
	}
	body, err := limitsChange(map[string]string{"sandboxes": *sandboxes, "run_sandboxes": *runSandboxes, "writes_per_minute": *writes}, *def, *resume)
	if err != nil {
		return printErr("Agent limits", err)
	}
	if verb == "get" {
		writeFlag := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "self" {
				writeFlag = true
			}
		})
		if writeFlag {
			return printErr("Agent limits", errors.New("limit get accepts no change flags. Use limit set to change limits"))
		}
	}
	if verb == "set" && len(body) == 0 {
		return printErr("Agent limits", errors.New("limit set requires at least one change"))
	}
	if len(body) > 0 && *self {
		return printErr("Agent limits", errors.New("an agent cannot change its own limits; a person runs this with the connection id"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.AgentConnectionLimitsResponse
	if len(body) > 0 {
		out, err = client.SetAgentConnectionLimits(context.Background(), id, body)
	} else {
		out, err = client.AgentConnectionLimits(context.Background(), id)
	}
	if err != nil {
		return printErr("Could not read the agent's limits", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentLimits(out)
	return 0
}

func limitsTarget(self bool, positional []string) (string, error) {
	switch {
	case self && len(positional) != 0:
		return "", errors.New("--self takes no id; " + mcpLimitsUsage)
	case self:
		return "self", nil
	case len(positional) == 1:
		return positional[0], nil
	}
	return "", errors.New("name one connection id, or --self; " + mcpLimitsUsage)
}

// limitsChange turns the flags into a PUT body; an empty body reads.
func limitsChange(values map[string]string, def, resume bool) (map[string]any, error) {
	body := map[string]any{}
	for field, v := range values {
		switch v {
		case "":
			continue
		case "default":
			body[field] = nil
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("a limit takes a whole number or default, got %q", v)
		}
		body[field] = n
	}
	if def {
		if len(body) > 0 {
			return nil, errors.New("--default resets every limit; give it alone, or with --resume")
		}
		body["default"] = true
	}
	if resume {
		body["resume"] = true
	}
	return body, nil
}

func printAgentLimits(out api.AgentConnectionLimitsResponse) {
	line := func(name string, v api.AgentLimitValue, unit string) {
		source := "plan default"
		if v.Own != nil {
			source = "set for this agent"
		}
		_, _ = fmt.Fprintf(osStdout, "%-19s %d%s (%s; default %d, max %d)\n", name+":", v.Value, unit, source, v.Default, v.Max)
	}
	line("Open sandboxes", out.Sandboxes, "")
	line("Per keyless run", out.RunSandboxes, "")
	line("Writes", out.WritesPerMinute, " a minute")
	_, _ = fmt.Fprintf(osStdout, "%-19s %d failed writes in a row pause writes for %s\n", "Failure breaker:", out.FailureThreshold, time.Duration(out.PauseSeconds)*time.Second)
	if p := out.Pause; p != nil {
		_, _ = fmt.Fprintf(osStdout, "Paused until %s after %d failures (last: %s %s answered %d); resume with --resume\n",
			p.PausedUntil, p.Failures, p.LastMethod, p.LastPath, p.LastStatus)
	}
}
