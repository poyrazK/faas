package main

// `gregale agent context package suite` (ADR-20261218233807 §7.3): run a
// file of tasks as trials in sandbox sessions, for the live version and a
// candidate, and compare how often each passes.

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextSuiteUsage    = "usage: gregale agent package suite <run|list|show|cancel> <name> [args]"
	agentContextSuiteRunUsage = "usage: gregale agent package suite run <name> --file suite.yaml [--version N | --proposal ID] [--no-wait]"
	// agentContextSuiteFileMax bounds the suite file the CLI reads; the API
	// bounds what the file may hold.
	agentContextSuiteFileMax = 1 << 20
	agentContextSuiteWait    = 2 * time.Hour
)

func cmdAgentContextSuite(args []string) int {
	if len(args) < 2 {
		PrintUsage(os.Stderr, agentContextSuiteUsage, "agent-contexts")
		return 1
	}
	action, name, rest := args[0], args[1], args[2:]
	if action == "run" {
		return cmdAgentContextSuiteRun(args[1:])
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	switch {
	case action == subList && len(rest) == 0:
		out, err := client.ListAgentContextSuites(context.Background(), name)
		if err != nil {
			return printErr("Could not list suites", err)
		}
		return printAgentContextSuites(out)
	case action == "show" && len(rest) == 1:
		s, err := client.GetAgentContextSuite(context.Background(), name, rest[0])
		if err != nil {
			return printErr("Could not read the suite", err)
		}
		return printAgentContextSuite(s)
	case action == "cancel" && len(rest) == 1:
		s, err := client.CancelAgentContextSuite(context.Background(), name, rest[0])
		if err != nil {
			return printErr("Could not cancel the suite", err)
		}
		return printAgentContextSuite(s)
	}
	PrintUsage(os.Stderr, agentContextSuiteUsage, "agent-contexts")
	return 1
}

func printAgentContextSuites(out api.AgentContextSuiteList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Suites) == 0 {
		printEmptyResult("suites", "", agentContextSuiteRunUsage[len("usage: "):])
		return 0
	}
	for _, s := range out.Suites {
		verdict := "-"
		if s.Pass != nil {
			verdict = map[bool]string{true: "pass", false: "fail"}[*s.Pass]
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %-9s %-5s v%d vs v%d  %d tasks x %d trials  %s\n", s.ID, s.State, verdict,
			s.CandidateVersion, s.BaseVersion, len(s.Tasks), s.Trials, s.Checkpoint)
	}
	return 0
}

// readAgentContextSuiteFile reads a suite file: YAML (or JSON) with the
// request's fields. Unknown keys are refused, so a typo is not a default.
func readAgentContextSuiteFile(path string) (api.AgentContextSuiteRequest, error) {
	var req api.AgentContextSuiteRequest
	raw, err := os.ReadFile(path)
	if err != nil {
		return req, err
	}
	if len(raw) > agentContextSuiteFileMax {
		return req, fmt.Errorf("%s is larger than %d bytes", path, agentContextSuiteFileMax)
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(&req); err != nil {
		return req, fmt.Errorf("%s: %w", path, err)
	}
	return req, nil
}

func cmdAgentContextSuiteRun(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context suite run", flag.ContinueOnError)
	file := fs.String("file", "", "the suite file: checkpoint, run or agent, tasks")
	fs.StringVar(file, "f", "", "the suite file")
	version := fs.Int("version", 0, "the candidate version")
	proposal := fs.String("proposal", "", "a ready proposal whose draft version is the candidate")
	noWait := fs.Bool("no-wait", false, "print the suite without waiting for it")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *file == "" || (*version > 0 && *proposal != "") {
		PrintUsage(os.Stderr, agentContextSuiteRunUsage, "agent-contexts")
		return 1
	}
	req, err := readAgentContextSuiteFile(*file)
	if err != nil {
		return printErr("Could not read the suite file", err)
	}
	if *version > 0 || *proposal != "" {
		req.Version, req.Proposal = *version, *proposal
	}
	if p := req.Problem(); p != "" {
		return printErr("Invalid suite", fmt.Errorf("%s", p))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return runAgentContextSuite(client, positional[0], req, *noWait)
}

// runAgentContextSuite starts a suite and, unless noWait, waits for its end.
func runAgentContextSuite(client *Client, name string, req api.AgentContextSuiteRequest, noWait bool) int {
	s, err := client.StartAgentContextSuite(context.Background(), name, req)
	if err != nil {
		return printErr("Could not start the suite", err)
	}
	deadline := time.Now().Add(agentContextSuiteWait)
	for !noWait && (s.State == api.AgentContextSuitePending || s.State == api.AgentContextSuiteRunning) {
		if time.Now().After(deadline) {
			return printErr("Suite still running", fmt.Errorf("check later with gregale agent package suite show %s %s", name, s.ID))
		}
		time.Sleep(5 * time.Second)
		if s, err = client.GetAgentContextSuite(context.Background(), name, s.ID); err != nil {
			return printErr("Could not read the suite", err)
		}
	}
	return printAgentContextSuite(s)
}

func printAgentContextSuiteArm(label string, a *api.AgentContextSuiteArm) {
	if a == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "  %-9s v%-4d %3d%%  passed %d  failed %d  errors %d  input tokens %d  cost %d millicents\n", label,
		a.Version, a.SuccessRate, a.Passed, a.Failed, a.Errors, a.InputTokens, a.CostMillicents)
}

func printAgentContextSuite(s api.AgentContextSuite) int {
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	runner := "checkpoint " + s.Checkpoint
	if s.Agent != "" {
		runner = "agent " + s.Agent
	}
	_, _ = fmt.Fprintf(osStdout, "Suite %s  %s  %s@%d vs live %s@%d  %s\n", s.ID, s.State, s.Package, s.CandidateVersion,
		s.Package, s.BaseVersion, runner)
	if s.ErrorCode == "agent_context_suite_spending_limit" {
		_, _ = fmt.Fprintf(osStdout, "  stopped at the cost limit of %s\n", formatMillicentsUSD(s.MaxCostMillicents))
	}
	code := 0
	switch s.State {
	case api.AgentContextSuiteFailed:
		_, _ = fmt.Fprintf(osStdout, "  error: %s\n", s.ErrorCode)
		code = 1
	case api.AgentContextSuiteDone:
		verdict := "FAIL"
		if s.Pass != nil && *s.Pass {
			verdict = "PASS"
		} else {
			code = 1
		}
		_, _ = fmt.Fprintf(osStdout, "  %s  (the candidate may be at most %d points below live)\n", verdict, s.MaxSuccessRateDrop)
	}
	printAgentContextSuiteArm("live", s.Live)
	printAgentContextSuiteArm("candidate", s.Candidate)
	for _, t := range s.TrialList {
		line := fmt.Sprintf("  %3d  %-9s %-9s %s", t.N, t.Arm, t.State, t.Task)
		if t.Error != "" {
			line += "  " + t.Error
		}
		if t.AgentRunID != "" {
			line += "  (run " + t.AgentRunID + ")"
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	if s.Pass != nil && *s.Pass {
		_, _ = fmt.Fprintf(osStdout, "  canary: gregale agent package canary set %s --version %d --percent 10\n", s.Package, s.CandidateVersion)
	}
	return code
}
