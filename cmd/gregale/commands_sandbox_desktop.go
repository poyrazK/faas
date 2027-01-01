package main

// `gregale sandbox desktop profiles` (ADR-20261124075005 amendment 10):
// list or delete the account's saved desktop profiles, each a desktop
// user's home kept between sessions.

import (
	"context"
	"fmt"
	"os"
	"time"
)

const (
	sandboxDesktopUsage         = "usage: gregale sandbox desktop <profiles|run|runs|batches|schedules> [args]"
	sandboxDesktopProfilesUsage = "usage: gregale sandbox desktop profiles <list|rm> [args]"
)

func cmdSandboxDesktop(args []string) int {
	parent, _ := lookupCliCommand("sandbox-desktop")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxDesktopUsage, "sandbox-desktop")
		return 1
	}
	switch args[0] {
	case "profiles":
		return cmdSandboxDesktopProfiles(args[1:])
	case "run":
		return cmdSandboxDesktopRun(args[1:])
	case "runs":
		return cmdSandboxDesktopRuns(args[1:])
	case "batches":
		return cmdSandboxDesktopBatches(args[1:])
	case "schedules":
		return cmdSandboxDesktopSchedules(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox desktop subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-desktop", parent, args[0])
}

func cmdSandboxDesktopProfiles(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxDesktopProfilesUsage, "sandbox-desktop")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxDesktopProfileList(args[1:])
	case subRm:
		return cmdSandboxDesktopProfileRm(args[1:])
	}
	PrintUsage(os.Stderr, sandboxDesktopProfilesUsage, "sandbox-desktop")
	return 1
}

func cmdSandboxDesktopProfileList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox desktop profiles list", "sandbox-desktop")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListDesktopProfiles(context.Background())
	if err != nil {
		return printErr("Could not list desktop profiles", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("desktop profiles", "a desktop session creates one the first time it saves a profile it names", "")
		return 0
	}
	for _, p := range out.Items {
		holder := "-"
		if p.InUseBy != "" {
			holder = p.InUseBy
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %10s  gen %-4d used %s  deleted if unused %-10s  held by %s\n", p.Name, formatIECBytes(p.Bytes), p.Generation,
			p.LastUsedAt.Local().Format(time.DateOnly), profileExpiry(p), holder)
	}
	return 0
}

func cmdSandboxDesktopProfileRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox desktop profiles rm <name>", "sandbox-desktop")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteDesktopProfile(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the desktop profile", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted desktop profile %s", args[0])
	}
	return 0
}
