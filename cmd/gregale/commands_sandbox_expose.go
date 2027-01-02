package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdSandboxSessionExpose gives a port of a session a web address. Before it
// the CLI could forward a port to this computer but not share one
// (ADR-20270101160500 §1): the agents' evaluation showed one giving up there.
func cmdSandboxSessionExpose(args []string) int {
	fs := newFlagSet("sandbox session expose", flag.ContinueOnError, os.Stderr)
	public := fs.Bool("public", false, "anyone with the address may open it; without it only holders of the printed link")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	positional := fs.Args()
	if len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale sandbox session expose <id> <port> [--public]", "sandbox-sessions")
		return 1
	}
	port, err := strconv.Atoi(positional[1])
	if err != nil || port < 1 || port > 65535 {
		return printErr("Could not expose the port", errors.New("the port must be 1-65535"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	visibility := api.SandboxPortPrivate
	if *public {
		visibility = api.SandboxPortPublic
	}
	out, err := client.ExposeSandboxPort(context.Background(), positional[0], api.ExposeSandboxPortRequest{Port: port, Visibility: visibility})
	if err != nil {
		return printErr("Could not expose the port", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.PreviewToken == "" {
		_, _ = fmt.Fprintf(osStdout, "open:    %s\naccess:  %s\n", out.URL, out.Visibility)
		return 0
	}
	link := out.URL + "/?" + api.SandboxPreviewTokenParam + "=" + out.PreviewToken
	_, _ = fmt.Fprintf(osStdout, "open:    %s\naccess:  only people with this link\n", link)
	if out.PreviewTokenExpiresAt != nil {
		_, _ = fmt.Fprintf(osStdout, "expires: %s (run this again for a fresh link)\n", out.PreviewTokenExpiresAt.UTC().Format(time.RFC3339))
	}
	return 0
}
