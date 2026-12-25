package main

// `gregale agent package git` (ADR-20261218233807 amendment 10): a context
// package that follows a branch of a GitHub repository.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextGitUsage        = "usage: gregale agent package git <connect|status|sync|checks|disconnect> <name> [flags]"
	agentContextGitConnectUsage = "usage: gregale agent package git connect <name> --repo OWNER/REPO [--branch BRANCH] [--path DIR] [--installation ID] [--live] [--no-wait]"
	agentContextGitWait         = 3 * time.Minute
)

func cmdAgentContextGit(args []string) int {
	if len(args) < 2 {
		PrintUsage(os.Stderr, agentContextGitUsage, "agent-contexts")
		return 1
	}
	action, name := args[0], args[1]
	switch action {
	case "connect":
		return cmdAgentContextGitConnect(args[1:])
	case "sync":
		return cmdAgentContextGitSync(args[1:])
	case "checks":
		return cmdAgentContextGitChecks(args[1:])
	case "status", "disconnect":
	default:
		printCommandValidation(os.Stderr, "unknown agent package git subcommand %q\n", action)
		PrintUsage(os.Stderr, agentContextGitUsage, "agent-contexts")
		return 1
	}
	if len(args) != 2 {
		PrintUsage(os.Stderr, agentContextGitUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if action == "disconnect" {
		if err := client.DeleteAgentContextGitSource(context.Background(), name); err != nil {
			return printErr("Could not disconnect the package", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"package": name, "disconnected": true}))
		}
		PrintOK(osStdout, "%s no longer follows a branch; its versions stay", name)
		return 0
	}
	src, err := client.GetAgentContextGitSource(context.Background(), name)
	if err != nil {
		return printErr("Could not read the package's git source", err)
	}
	return printAgentContextGit(src)
}

func cmdAgentContextGitConnect(args []string) int {
	flags, positional := splitArgsForFlags(args, "live", "no-wait")
	fs := newFlagSet("agent context git connect", flag.ContinueOnError)
	req := api.PutAgentContextGitSourceRequest{}
	fs.StringVar(&req.Repository, "repo", "", "the GitHub repository, OWNER/REPO")
	fs.StringVar(&req.Branch, "branch", "", "the branch to follow (default main)")
	fs.StringVar(&req.Path, "path", "", "the directory to read (default: the whole repository)")
	fs.Int64Var(&req.InstallationID, "installation", 0, "GitHub installation ID (default: the account's most recent)")
	fs.BoolVar(&req.Live, "live", false, "make each synced version live")
	noWait := fs.Bool("no-wait", false, "do not wait for the first sync")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || req.Repository == "" {
		PrintUsage(os.Stderr, agentContextGitConnectUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	src, err := client.PutAgentContextGitSource(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not connect the package", err)
	}
	return finishAgentContextGit(client, src, *noWait)
}

func cmdAgentContextGitSync(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("agent context git sync", flag.ContinueOnError)
	noWait := fs.Bool("no-wait", false, "do not wait for the result")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent package git sync <name> [--no-wait]", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	src, err := client.SyncAgentContextGitSource(context.Background(), positional[0])
	if err != nil {
		return printErr("Could not sync the package", err)
	}
	return finishAgentContextGit(client, src, *noWait)
}

// finishAgentContextGit waits for the requested sync unless told not to.
func finishAgentContextGit(client *api.Client, src api.AgentContextGitSource, noWait bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), agentContextGitWait)
	defer cancel()
	for !noWait && (src.State == api.AgentContextGitSyncPending || src.State == api.AgentContextGitSyncRunning) {
		next, err := client.GetAgentContextGitSource(ctx, src.Package)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return printErr("Could not read the sync", err)
		}
		if src = next; src.State != api.AgentContextGitSyncPending && src.State != api.AgentContextGitSyncRunning {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(agentContextGitPoll):
		}
	}
	return printAgentContextGit(src)
}

// agentContextGitPoll is a variable for tests.
var agentContextGitPoll = 2 * time.Second

func printAgentContextGit(src api.AgentContextGitSource) int {
	code := 0
	if src.State == api.AgentContextGitSyncFailed {
		code = 1
	}
	if jsonOutput {
		if out := jsonOut(writeJSON(src)); out != 0 {
			return out
		}
		return code
	}
	from := src.Repository + "@" + src.Branch
	if src.Path != "" {
		from += ":" + src.Path
	}
	then := "new versions are drafts"
	if src.Live {
		then = "new versions go live"
	}
	_, _ = fmt.Fprintf(osStdout, "%s follows %s (%s)\n", src.Package, from, then)
	if src.SyncedCommit != "" {
		version := ""
		if src.SyncedVersion != nil {
			version = fmt.Sprintf(" as version %d", *src.SyncedVersion)
		}
		_, _ = fmt.Fprintf(osStdout, "Synced %.12s%s\n", src.SyncedCommit, version)
	}
	if src.Checks {
		_, _ = fmt.Fprintf(osStdout, "Pull requests that change it get a check; see gregale agent package git checks show %s\n", src.Package)
	}
	switch src.State {
	case api.AgentContextGitSyncFailed:
		_, _ = fmt.Fprintf(os.Stderr, "The last sync failed: %s (%s)\n", src.Error, src.ErrorCode)
	case api.AgentContextGitSyncPending, api.AgentContextGitSyncRunning:
		_, _ = fmt.Fprintf(osStdout, "A sync is %s; check it with gregale agent package git status %s\n", src.State, src.Package)
	}
	return code
}
