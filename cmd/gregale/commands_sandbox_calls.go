package main

// `gregale sandbox session calls list` and `gregale app network sandbox-calls`
// (ADR-20270101075000): the private calls between sandbox sessions, apps and
// connectors, and the ones that were refused.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSessionCallsUsage = "usage: gregale sandbox session calls list <id> [--refusals] [--limit N] [--cursor CURSOR]"
	appSandboxCallsUsage     = "usage: gregale app <slug> network sandbox-calls [--refusals] [--limit N] [--cursor CURSOR]"
)

// callPage is the flags of both commands.
type callPage struct {
	refusals bool
	limit    int
	cursor   string
}

func parseCallPage(name string, args []string) (page callPage, positional []string, ok bool) {
	flags, positional := splitArgsForFlags(args, "refusals")
	fs := newFlagSet(name, flag.ContinueOnError)
	fs.BoolVar(&page.refusals, "refusals", false, "list each refused call with its reason")
	fs.IntVar(&page.limit, "limit", 0, "the most entries in the page")
	fs.StringVar(&page.cursor, "cursor", "", "the page after this cursor")
	if err := fs.Parse(flags); err != nil {
		return page, nil, false
	}
	return page, positional, !rejectUnexpectedFlagArgs(fs) && page.limit >= 0
}

func cmdSandboxSessionCalls(args []string) int {
	page, positional, ok := parseCallPage("sandbox session calls", args)
	if !ok || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxSessionCallsUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, id := context.Background(), positional[0]
	if page.refusals {
		out, err := client.GetSandboxPrivateRefusals(ctx, id, page.cursor, page.limit)
		if err != nil {
			return printErr("Could not list the session's refused private calls", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		for _, e := range out.Refusals {
			printRefusedCall(e.At, sandboxPeerText(e.SandboxPrivatePeer), e.Reason, e.Attempts)
		}
		return endCallList("refused private calls", len(out.Refusals), out.NextCursor)
	}
	out, err := client.GetSandboxPrivateCalls(ctx, id, page.cursor, page.limit)
	if err != nil {
		return printErr("Could not list the session's private calls", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	for _, e := range out.Calls {
		printCallTotals(e.Minute, sandboxPeerText(e.SandboxPrivatePeer), e.SandboxPrivateCallTotals)
	}
	return endCallList("private calls", len(out.Calls), out.NextCursor)
}

func cmdAppNetworkSandboxCalls(slug string, args []string) int {
	page, positional, ok := parseCallPage("app network sandbox-calls", args)
	if !ok || len(positional) != 0 {
		PrintUsage(os.Stderr, appSandboxCallsUsage, "apps")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if page.refusals {
		out, err := client.GetAppSandboxRefusals(ctx, slug, page.cursor, page.limit)
		if err != nil {
			return printErr("Could not list the app's refused sandbox calls", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		for _, e := range out.Refusals {
			printRefusedCall(e.At, appPeerText(e.AppSandboxPeer), e.Reason, e.Attempts)
		}
		return endCallList("refused sandbox calls", len(out.Refusals), out.NextCursor)
	}
	out, err := client.GetAppSandboxCalls(ctx, slug, page.cursor, page.limit)
	if err != nil {
		return printErr("Could not list the app's sandbox calls", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	for _, e := range out.Calls {
		printCallTotals(e.Minute, appPeerText(e.AppSandboxPeer), e.SandboxPrivateCallTotals)
	}
	return endCallList("sandbox calls", len(out.Calls), out.NextCursor)
}

func endCallList(what string, entries int, cursor string) int {
	if entries == 0 {
		printEmptyResult(what, "", "")
	}
	printNextCursor(cursor)
	return 0
}

func printCallTotals(minute time.Time, peer string, t api.SandboxPrivateCallTotals) {
	responses := ""
	if t.Responses2xx+t.Responses3xx+t.Responses4xx+t.Responses5xx > 0 {
		responses = fmt.Sprintf("  2xx %d  3xx %d  4xx %d  5xx %d", t.Responses2xx, t.Responses3xx, t.Responses4xx, t.Responses5xx)
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %-60s %5d  up %-10s down %-10s %s%s\n", minute.UTC().Format(time.RFC3339), peer, t.Calls,
		formatIECBytes(t.BytesUp), formatIECBytes(t.BytesDown), t.Result, responses)
}

func printRefusedCall(at time.Time, peer, reason string, attempts int64) {
	times := ""
	if attempts > 1 {
		times = fmt.Sprintf(" (%d times)", attempts)
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %-60s %s%s\n", at.UTC().Format(time.RFC3339), peer, reason, times)
}

// sandboxPeerText is what a session called, or who called it. A peer without
// a name stands for those counted together, or is one that has left.
func sandboxPeerText(p api.SandboxPrivatePeer) string {
	name := p.Peer
	switch {
	case name == "" && p.PeerID != "":
		name = p.PeerID
	case name == "":
		name = "(others)"
	}
	if p.Environment != "" {
		name += " in " + p.Environment
	}
	return callText(p.Direction, p.Kind+" "+name, p.Port)
}

func appPeerText(p api.AppSandboxPeer) string {
	return callText(p.Direction, "sandbox "+p.SandboxID+" in "+p.Environment, p.Port)
}

func callText(direction, peer string, port int) string {
	word := "to"
	if direction == api.SandboxPrivateIn {
		word = "from"
	}
	if port == 0 {
		return word + " " + peer
	}
	return fmt.Sprintf("%s %s, port %d", word, peer, port)
}
