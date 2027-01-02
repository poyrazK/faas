package main

// `gregale agent context needs|propose|proposals` (ADR-20261218233807 §6,
// §8): what agents said their context lacks, answered into draft versions,
// and corrections proposed as draft versions.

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
	agentContextNeedsUsage     = "usage: gregale agent context needs <list|answer|dismiss> [args]"
	agentContextAnswerUsage    = "usage: gregale agent context needs respond <topic> --context NAME --path PATH (--answer TEXT | --answer-file FILE)"
	agentContextProposeUsage   = "usage: gregale agent package proposals create <name> (--correction TEXT | --correction-file FILE) [--run KEY] [--path PATH] [--draft-with INTEGRATION_ID --model MODEL [--no-wait]]"
	agentContextProposalsUsage = "usage: gregale agent package proposals <list|show|promote|discard|redraft|submit> <name> [<id>]"
)

func cmdAgentContextNeeds(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cmdAgentContextNeedsList(args)
	}
	switch args[0] {
	case subList:
		return cmdAgentContextNeedsList(args[1:])
	case "answer":
		return cmdAgentContextNeedsAnswer(args[1:])
	case "dismiss":
		return cmdAgentContextNeedsDismiss(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown agent context needs subcommand %q\n", args[0])
	PrintUsage(os.Stderr, agentContextNeedsUsage, "agent-contexts")
	return 1
}

func cmdAgentContextNeedsList(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context needs list", flag.ContinueOnError)
	status := fs.String("status", "", "open (default), answered, answered_by_search, dismissed or all")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 {
		PrintUsage(os.Stderr, "usage: gregale agent context needs list [--status open|answered|answered_by_search|dismissed|all]", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextNeeds(context.Background(), *status)
	if err != nil {
		return printErr("Could not list context needs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Groups) == 0 {
		printEmptyResult("context needs", "", "agents record needs with POST /v1/agent-context-runs/<key>/needs or gregale_context_need")
		return 0
	}
	for _, g := range out.Groups {
		where := ""
		if g.Context != "" {
			where = "  → " + g.Context + "/" + g.Path
		}
		_, _ = fmt.Fprintf(osStdout, "%-40s %-18s %3d needs  %3d runs  last %s%s\n", g.Topic, g.Status, g.Count, g.Runs,
			g.LastAt.Local().Format(time.DateTime), where)
		for _, q := range g.Questions {
			_, _ = fmt.Fprintf(osStdout, "    %s\n", strings.ReplaceAll(q, "\n", " "))
		}
	}
	return 0
}

// textFlag reads a value given inline or as a file; exactly one is needed.
func textFlag(inline, file, name string) (string, error) {
	switch {
	case inline != "" && file != "":
		return "", fmt.Errorf("give --%s or --%s-file, not both", name, name)
	case file != "":
		data, err := os.ReadFile(file) //nolint:gosec // the user names the file to send.
		if err != nil {
			return "", fmt.Errorf("read --%s-file: %w", name, err)
		}
		return string(data), nil
	case inline == "":
		return "", fmt.Errorf("--%s or --%s-file is required", name, name)
	}
	return inline, nil
}

func cmdAgentContextNeedsAnswer(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context needs answer", flag.ContinueOnError)
	pkg := fs.String("context", "", "the package whose draft version gets the answer")
	path := fs.String("path", "", "the file the answer is added to")
	answer := fs.String("answer", "", "the answer")
	answerFile := fs.String("answer-file", "", "a file holding the answer")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *pkg == "" || *path == "" {
		PrintUsage(os.Stderr, agentContextAnswerUsage, "agent-contexts")
		return 1
	}
	text, err := textFlag(*answer, *answerFile, "answer")
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AnswerAgentContextNeeds(context.Background(), api.AgentContextNeedAnswerRequest{Topic: positional[0], Context: *pkg, Path: *path, Answer: text})
	if err != nil {
		return printErr("Could not answer the needs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Answered %d needs in %s version %d (not live); promote with: gregale agent package promote %s %d",
		out.Answered, *pkg, out.Version.Version, *pkg, out.Version.Version)
	if out.Proposal != "" {
		_, _ = fmt.Fprintf(osStdout, "  or, if the package follows a branch: gregale agent package proposals submit %s %s\n", *pkg, out.Proposal)
	}
	return 0
}

func cmdAgentContextNeedsDismiss(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, "usage: gregale agent context needs dismiss <topic>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.DismissAgentContextNeeds(context.Background(), args[0])
	if err != nil {
		return printErr("Could not dismiss the needs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Dismissed %d needs", out.Dismissed)
	return 0
}

func cmdAgentContextPropose(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context propose", flag.ContinueOnError)
	correction := fs.String("correction", "", "the correction")
	correctionFile := fs.String("correction-file", "", "a file holding the correction")
	run := fs.String("run", "", "the context run the correction comes from")
	path := fs.String("path", "", "the file to append it to (default "+api.AgentContextCorrectionsPath+")")
	draftWith := fs.String("draft-with", "", "an AI integration ID whose model drafts the edit")
	model := fs.String("model", "", "the drafting model")
	noWait := fs.Bool("no-wait", false, "with --draft-with, print the proposal without waiting for the draft")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*draftWith == "") != (*model == "") {
		PrintUsage(os.Stderr, agentContextProposeUsage, "agent-contexts")
		return 1
	}
	text, err := textFlag(*correction, *correctionFile, "correction")
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	p, err := client.ProposeAgentContext(context.Background(), name, api.AgentContextProposalRequest{Run: *run, Correction: text,
		Path: *path, DraftWith: *draftWith, Model: *model})
	if err != nil {
		return printErr("Could not propose the correction", err)
	}
	if !*noWait {
		deadline := time.Now().Add(api.AgentContextDraftCallTimeoutSeconds*time.Second + time.Minute)
		for p.Status == api.AgentContextProposalDrafting {
			if time.Now().After(deadline) {
				return printErr("Draft still running", fmt.Errorf("check later with gregale agent package proposals show %s %s", name, p.ID))
			}
			time.Sleep(2 * time.Second)
			if p, err = client.GetAgentContextProposal(context.Background(), name, p.ID); err != nil {
				return printErr("Could not read the proposal", err)
			}
		}
	}
	return printAgentContextProposal(p)
}

func printAgentContextProposal(p api.AgentContextProposal) int {
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	_, _ = fmt.Fprintf(osStdout, "Proposal %s  %s  base %s@%d", p.ID, p.Status, p.Package, p.BaseVersion)
	if p.Version != nil {
		_, _ = fmt.Fprintf(osStdout, "  draft %s@%d", p.Package, *p.Version)
	}
	_, _ = fmt.Fprintln(osStdout)
	if p.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "  error: %s\n", p.ErrorCode)
	}
	if p.PullRequest != nil {
		_, _ = fmt.Fprintf(osStdout, "  pull request: %s\n", p.PullRequest.URL)
	}
	if tests := agentContextProposalTests(p); tests != "" {
		_, _ = fmt.Fprintf(osStdout, "  tests: %s\n", tests)
	}
	if p.BaseRuns > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %d runs used the base version, e.g. %s\n", p.BaseRuns, strings.Join(p.BaseRunKeys, ", "))
	}
	if p.Status == api.AgentContextProposalReady {
		_, _ = fmt.Fprintf(osStdout, "  compare: gregale agent package diff %s --from %d --to %d\n", p.Package, p.BaseVersion, *p.Version)
		_, _ = fmt.Fprintf(osStdout, "  promote: gregale agent package proposals promote %s %s\n", p.Package, p.ID)
		if p.PullRequest == nil {
			_, _ = fmt.Fprintf(osStdout, "  or, if the package follows a branch: gregale agent package proposals submit %s %s\n", p.Package, p.ID)
		}
	}
	if p.Status == api.AgentContextProposalFailed {
		return 1
	}
	return 0
}

func cmdAgentContextProposals(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentContextProposalsUsage, "agent-contexts")
		return 1
	}
	action, rest := args[0], args[1:]
	want := 2
	if action == subList {
		want = 1
	}
	if len(rest) != want {
		PrintUsage(os.Stderr, agentContextProposalsUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var p api.AgentContextProposal
	switch action {
	case subList:
		out, err := client.ListAgentContextProposals(ctx, rest[0])
		if err != nil {
			return printErr("Could not list proposals", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		if len(out.Proposals) == 0 {
			printEmptyResult("proposals", "", "gregale agent package proposals create "+rest[0]+" --correction '...'")
			return 0
		}
		for _, p := range out.Proposals {
			draft := "-"
			if p.Version != nil {
				draft = fmt.Sprintf("v%d", *p.Version)
			}
			_, _ = fmt.Fprintf(osStdout, "%s  %-10s base v%-4d draft %-6s %s\n", p.ID, p.Status, p.BaseVersion, draft, firstLineOf(p.Correction))
		}
		return 0
	case "show":
		p, err = client.GetAgentContextProposal(ctx, rest[0], rest[1])
	case "promote":
		// The result does not block; it is said before the version goes live.
		if before, readErr := client.GetAgentContextProposal(ctx, rest[0], rest[1]); readErr == nil && !jsonOutput {
			if tests := agentContextProposalTests(before); tests != "" {
				_, _ = fmt.Fprintf(os.Stderr, "Tests of the proposal: %s\n", tests)
			}
		}
		p, err = client.PromoteAgentContextProposal(ctx, rest[0], rest[1])
	case "discard":
		p, err = client.DiscardAgentContextProposal(ctx, rest[0], rest[1])
	case "redraft":
		p, err = client.RedraftAgentContextProposal(ctx, rest[0], rest[1])
	case "open-pr":
		if p, err = client.OpenAgentContextProposalPullRequest(ctx, rest[0], rest[1]); err != nil {
			return printErr("Could not open the pull request", err)
		}
	default:
		printCommandValidation(os.Stderr, "unknown agent context proposals subcommand %q\n", action)
		PrintUsage(os.Stderr, agentContextProposalsUsage, "agent-contexts")
		return 1
	}
	if err != nil {
		return printErr("Could not "+action+" the proposal", err)
	}
	return printAgentContextProposal(p)
}

func firstLineOf(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}
