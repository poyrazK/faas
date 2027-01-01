package main

// `gregale agent score` (ADR-20261222121500 amendment 7): scores of a run,
// or of a trace of an agent that runs elsewhere, from 0 to 1.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentScoreUsage       = "usage: gregale agent score <list|set|delete> <run-or-trace-id> [args]"
	agentScoreListUsage   = "usage: gregale agent score list <run-or-trace-id> [--json]"
	agentScoreSetUsage    = "usage: gregale agent score set <run-or-trace-id> --value 0..1 [--name NAME] [--comment TEXT] [--rater ID] [--json]"
	agentScoreDeleteUsage = "usage: gregale agent score delete <run-or-trace-id> --name NAME [--rater ID]"
)

// A trace ID is 32 hex digits; a run ID is a UUID, with dashes.
var agentTraceIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

func cmdAgentScore(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case subList:
			return cmdAgentScoreList(args[1:])
		case "set":
			return cmdAgentScoreSet(args[1:])
		case "delete":
			return cmdAgentScoreDelete(args[1:])
		}
	}
	PrintUsage(os.Stderr, agentScoreUsage, "agents")
	return 1
}

func cmdAgentScoreList(args []string) int {
	fs := newFlagSet("agents score list", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentScoreListUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, what := client.ListAgentRunScores, "run"
	if agentTraceIDPattern.MatchString(fs.Arg(0)) {
		list, what = client.ListAgentTraceScores, "trace"
	}
	scores, err := list(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the "+what+"'s scores", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(scores))
	}
	if len(scores.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No scores. Give one: gregale agent score set %s --value 1\n", terminalSafe(fs.Arg(0)))
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tVALUE\tFROM\tRATER\tUPDATED\tCOMMENT")
	for _, s := range scores.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(s.Name), scoreText(s.Value), terminalSafe(s.Source), terminalSafe(orDash(s.Rater)),
			s.UpdatedAt.UTC().Format(time.RFC3339), terminalSafe(terminalSafeLine(orDash(s.Comment), 120)))
	}
	_ = tw.Flush()
	return 0
}

func scoreText(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func cmdAgentScoreSet(args []string) int {
	fs := newFlagSet("agents score set", flag.ContinueOnError)
	name := fs.String("name", api.AgentRunScoreNameDefault, "what the score is about")
	value := fs.Float64("value", -1, "from 0, the worst, to 1")
	comment := fs.String("comment", "", "why")
	rater := fs.String("rater", "", "your own ID of who scores")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *name == "" || !(*value >= 0 && *value <= 1) {
		PrintUsage(os.Stderr, agentScoreSetUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	put, what := client.PutAgentRunScore, "run"
	if agentTraceIDPattern.MatchString(fs.Arg(0)) {
		put, what = client.PutAgentTraceScore, "trace"
	}
	score, err := put(context.Background(), fs.Arg(0), *name, api.PutAgentRunScoreRequest{Value: value, Comment: *comment, Rater: *rater})
	if err != nil {
		return printErr("Could not score the "+what, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(score))
	}
	PrintOK(osStdout, "%s of the %s is %s", terminalSafe(score.Name), what, scoreText(score.Value))
	return 0
}

func cmdAgentScoreDelete(args []string) int {
	fs := newFlagSet("agents score delete", flag.ContinueOnError)
	name := fs.String("name", "", "the score's name")
	rater := fs.String("rater", "", "only this rater's score")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *name == "" {
		PrintUsage(os.Stderr, agentScoreDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var only *string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "rater" {
			only = rater
		}
	})
	remove := client.DeleteAgentRunScore
	if agentTraceIDPattern.MatchString(fs.Arg(0)) {
		remove = client.DeleteAgentTraceScore
	}
	if err := remove(context.Background(), fs.Arg(0), *name, only); err != nil {
		return printErr("Could not delete the score", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted the score %s", terminalSafe(*name))
	}
	return 0
}
