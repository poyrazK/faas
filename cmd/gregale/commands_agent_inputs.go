package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdAgentInputs(args []string) int {
	const usage = "usage: gregale agent input list [--json] | gregale agent input respond <input-id> (--text TEXT | --fields JSON) [--json]"
	if len(args) == 0 || (args[0] != "list" && args[0] != "respond") {
		PrintUsage(os.Stderr, usage, "agents")
		return 1
	}
	fs := newFlagSet("agent input "+args[0], flag.ContinueOnError)
	var text, fields string
	if args[0] == "respond" {
		fs.StringVar(&text, "text", "", "text or exact choice")
		fs.StringVar(&fields, "fields", "", "JSON object of named answers")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if args[0] == "respond" {
		id, err := uuid.Parse(fs.Arg(0))
		if fs.NArg() != 1 || err != nil || id == uuid.Nil || id.String() != fs.Arg(0) || flagWasSet(fs, "text") == flagWasSet(fs, "fields") {
			PrintUsage(os.Stderr, usage, "agents")
			return 1
		}
		return answerAgentInput(id.String(), text, fields)
	}
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, usage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentInputs(context.Background())
	if err != nil {
		return printErr("Could not list agent questions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No questions are waiting for an answer.")
	}
	for _, q := range out.Items {
		printAgentQuestion(q)
	}
	return 0
}

func printAgentQuestion(q api.AgentInput) {
	line := func(s string) string { return terminalSafe(terminalSafeLine(s, api.AgentInputDefinitionMaxBytes)) }
	_, _ = fmt.Fprintf(osStdout, "%s  %s  thread %s  expires %s\n  %s\n", line(q.ID), line(q.App), line(q.ThreadID), q.ExpiresAt.UTC().Format(time.RFC3339), line(q.Question))
	if len(q.Choices) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Choose one of %q\n", q.Choices)
	}
	for _, f := range q.Fields {
		required := "optional"
		if f.Required {
			required = "required"
		}
		_, _ = fmt.Fprintf(osStdout, "  %s (%s)  %s", line(f.Name), required, line(f.Label))
		if len(f.Choices) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  %q", f.Choices)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}

func answerAgentInput(id, text, fields string) int {
	var value any = text
	if fields != "" {
		var form map[string]string
		if json.Unmarshal([]byte(fields), &form) != nil || len(form) == 0 {
			_, _ = fmt.Fprintln(os.Stderr, "--fields needs a JSON object with named string answers.")
			return 1
		}
		value = form
	} else if strings.TrimSpace(text) == "" {
		_, _ = fmt.Fprintln(os.Stderr, "Provide a nonblank answer.")
		return 1
	}
	body, err := json.Marshal(value)
	if err != nil {
		return printErr("Could not encode the answer", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AnswerAgentInput(context.Background(), id, api.AnswerAgentInputRequest{Answer: body})
	if err != nil {
		return printErr("Could not answer the agent question", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Answered %s.\n", id)
	return 0
}
