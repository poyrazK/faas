package main

// `gregale sandbox egress address list` prints the addresses sessions with
// static egress leave from (ADR-20261220090000 §2), for a customer's
// allowlist: the published pool, and the account's own when it has any.

import (
	"context"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxEgressAddressUsage = "usage: gregale sandbox egress address list"

func cmdSandboxEgressAddresses(args []string) int {
	if len(args) != 1 || args[0] != subList {
		PrintUsage(os.Stderr, sandboxEgressAddressUsage, "sandbox-egress-addresses")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.SandboxEgressAddresses(context.Background())
	if err != nil {
		return printErr("Could not list the sandbox egress addresses", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxEgressAddresses(out)
	return 0
}

func printSandboxEgressAddresses(a api.SandboxEgressAddresses) {
	if len(a.Shared)+len(a.Dedicated) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No static egress addresses are available yet.")
		return
	}
	for _, ip := range a.Shared {
		_, _ = fmt.Fprintf(osStdout, "%s  shared\n", ip)
	}
	for _, ip := range a.Dedicated {
		_, _ = fmt.Fprintf(osStdout, "%s  dedicated\n", ip)
	}
	if len(a.Shared) > 0 {
		_, _ = fmt.Fprintln(osStdout, "Allow every shared address, then use: gregale sandbox session create --static-egress shared")
	}
}
