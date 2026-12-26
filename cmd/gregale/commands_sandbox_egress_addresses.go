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
	for _, ip := range a.Shared6 {
		_, _ = fmt.Fprintf(osStdout, "%s  shared\n", ip)
	}
	for _, ip := range a.Dedicated {
		_, _ = fmt.Fprintf(osStdout, "%s  dedicated\n", ip)
	}
	if len(a.Shared) > 0 {
		_, _ = fmt.Fprintln(osStdout, "Allow every shared address, then use: gregale sandbox session create --static-egress shared")
	}
	// ADR-20261220090000 §4: a pool node may also give the session IPv6; an
	// installation that has not published those addresses says so.
	if len(a.Shared) > 0 && len(a.Shared6) == 0 {
		_, _ = fmt.Fprintln(osStdout, "The list covers IPv4 only. A session may reach a host that has an IPv6 address over IPv6, so connect to an allowlisted host over IPv4.")
	}
}
