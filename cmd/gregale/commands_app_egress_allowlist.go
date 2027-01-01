package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const subEgressAllowlist = "egress-allowlist"

// cmdAppEgressAllowlist is the C1 remediation action. The server remains the
// source of truth for EgressAllowlistAllowed, CIDR validation, and quota; the
// CLI only performs a read-modify-write against the existing app PATCH API.
func cmdAppEgressAllowlist(slug string, args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale app <slug> egress-allowlist {show|add <cidr>|remove <cidr>|clear}", "apps")
		return 1
	}
	action := args[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	app, err := client.GetApp(context.Background(), slug)
	if err != nil {
		return printErr("Could not load app", err)
	}
	current := append([]string(nil), app.EgressAllowlist...)
	switch action {
	case "show":
		if jsonOutput {
			return jsonOut(writeJSON(struct {
				Slug      string   `json:"slug"`
				Allowlist []string `json:"egress_allowlist"`
			}{Slug: slug, Allowlist: current}))
		}
		if len(current) == 0 {
			_, _ = fmt.Fprintf(osStdout, "%s: egress allowlist is empty\n", slug)
			return 0
		}
		_, _ = fmt.Fprintf(osStdout, "%s: egress allowlist\n", slug)
		for _, prefix := range current {
			_, _ = fmt.Fprintf(osStdout, "  %s\n", prefix)
		}
		return 0
	case "clear":
		// An empty list, not nil: a nil slice encodes as null, which the API
		// reads as "leave unchanged", so clear reported success and kept the
		// list (production-us hunt #10, H10-37).
		current = []string{}
	case "add", "remove":
		if len(args) != 2 || args[1] == "" {
			PrintUsage(os.Stderr, "usage: gregale app <slug> egress-allowlist "+action+" <cidr>", "apps")
			return 1
		}
		prefix := args[1]
		held := -1
		for i, existing := range current {
			if sameEgressPrefix(existing, prefix) {
				held = i
				break
			}
		}
		// Prod hunt r58: removing an entry that was never on the list, or
		// adding one already there, reported "updated" (or nothing) and
		// left the reader guessing whether the policy changed.
		switch {
		case action == "add" && held >= 0:
			_, _ = fmt.Fprintf(osStdout, "%s is already in %s's egress allowlist; nothing changed.\n", current[held], slug)
			return 0
		case action == "add":
			current = append(current, prefix)
		case held < 0:
			// Idempotent like add: scripts run remove to make sure an entry is gone.
			_, _ = fmt.Fprintf(osStdout, "%s is not in %s's egress allowlist; nothing changed.\n", prefix, slug)
			return 0
		default:
			current = append(current[:held], current[held+1:]...)
		}
	default:
		PrintUsage(os.Stderr, "usage: gregale app <slug> egress-allowlist {show|add <cidr>|remove <cidr>|clear}", "apps")
		return 1
	}
	updated, err := client.UpdateApp(context.Background(), slug, api.UpdateAppRequest{EgressAllowlist: &current})
	if err != nil {
		return printErr("Egress allowlist update failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	if action == "clear" {
		PrintOK(osStdout, "App %s egress allowlist cleared.", slug)
	} else {
		PrintOK(osStdout, "App %s egress allowlist updated.", slug)
	}
	switch {
	case action == "add" && len(current) == 1:
		PrintWarn(osStderr, "%s can now reach only %s. Every other destination is blocked, including services it calls by hostname; add their addresses too, or run `gregale app %s egress-allowlist clear` to allow all again.", slug, current[0], slug)
	case action == "remove" && len(current) == 0:
		PrintWarn(osStderr, "The allowlist is now empty, so %s can reach any destination again.", slug)
	}
	// vmmd applies every allowlist edit to running instances, replacing the
	// firewall policy when the chain changes shape; the restart advice this
	// printed for a first entry or a clear was stale (Hunt 32 H32-29).
	_, _ = fmt.Fprintln(osStdout, "Running instances apply it within seconds.")
	return 0
}

// sameEgressPrefix compares allowlist entries as the server stores them:
// 1.1.1.1 and 1.1.1.1/32, or 10.1.2.3/24 and 10.1.2.0/24, are one entry.
func sameEgressPrefix(a, b string) bool {
	if a == b {
		return true
	}
	pa, okA := parseEgressPrefix(a)
	pb, okB := parseEgressPrefix(b)
	return okA && okB && pa == pb
}

func parseEgressPrefix(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		// A v4-mapped v6 prefix is stored in its v4 form.
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}
