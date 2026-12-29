package main

// `gregale sandbox browser` (ADR-20261128180713): `watch` opens a browser
// session's live view for a person, and list or delete the account's saved browser
// profiles. requests, logs, read and export read its capture
// (ADR-20261206083500).

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserUsage         = "usage: gregale sandbox browser <run|runs|recipes|batches|schedules|watch|requests|logs|read|export|respond|rules|load-state|save-state|pdf|screenshot|extract|act|profiles|recordings|proxies|captcha-channels|devices> [args]"
	sandboxBrowserDevicesUsage  = "usage: gregale sandbox browser devices list"
	sandboxBrowserLiveUsage     = "usage: gregale sandbox browser watch <sandbox-id> [--control]"
	sandboxBrowserProfilesUsage = "usage: gregale sandbox browser profiles <list|create|rm> [args] [--org ORG]"
)

func cmdSandboxBrowser(args []string) int {
	parent, _ := lookupCliCommand("sandbox-browser")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxBrowserUsage, "sandbox-browser")
		return 1
	}
	switch args[0] {
	case "run":
		return cmdSandboxBrowserRun(args[1:])
	case "runs":
		return cmdSandboxBrowserRuns(args[1:])
	case "recipes":
		return cmdSandboxBrowserRecipes(args[1:])
	case "batches":
		return cmdSandboxBrowserBatches(args[1:])
	case "schedules":
		return cmdSandboxBrowserSchedules(args[1:])
	case "watch", "live": // watch is the tree's verb, live the old name
		return cmdSandboxBrowserLive(args[1:])
	case "profiles":
		return cmdSandboxBrowserProfiles(args[1:])
	case "recordings":
		return cmdSandboxBrowserRecordings(args[1:])
	case "proxies":
		return cmdSandboxBrowserProxies(args[1:])
	case "captcha-channels":
		return cmdSandboxBrowserCaptchaChannels(args[1:])
	case "devices":
		return cmdSandboxBrowserDevices(args[1:])
	case "requests":
		return cmdSandboxBrowserLog(args[1:], api.SandboxBrowserActionNetwork)
	case "logs":
		return cmdSandboxBrowserLog(args[1:], api.SandboxBrowserActionConsole)
	case "read":
		return cmdSandboxBrowserBody(args[1:])
	case "export":
		return cmdSandboxBrowserHAR(args[1:])
	case "load-state":
		return cmdSandboxBrowserLoadState(args[1:])
	case "save-state":
		return cmdSandboxBrowserSaveState(args[1:])
	case "respond":
		return cmdSandboxBrowserRespond(args[1:])
	case "rules":
		return cmdSandboxBrowserRules(args[1:])
	case "pdf":
		return cmdSandboxBrowserPDF(args[1:])
	case "screenshot":
		return cmdSandboxBrowserScreenshot(args[1:])
	case "extract":
		return cmdSandboxBrowserExtract(args[1:])
	case "act":
		return cmdSandboxBrowserAct(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox browser subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-browser", parent, args[0])
}

func cmdSandboxBrowserLive(args []string) int {
	flags, positional := splitArgsForFlags(args, "control")
	fs := newFlagSet("sandbox browser watch", flag.ContinueOnError)
	control := fs.Bool("control", false, "let the person take over the browser; agent actions are refused while they hold it")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserLiveUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	live, err := client.OpenSandboxLive(context.Background(), positional[0], *control)
	if err != nil {
		return printErr("Could not open the live view", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(live))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\n", live.URL)
	_, _ = fmt.Fprintf(os.Stderr, "%s link, valid until %s. It carries a token: share it only with the person who should watch.\n",
		live.Mode, live.ExpiresAt.Local().Format(time.Kitchen))
	return 0
}

func cmdSandboxBrowserProfiles(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxBrowserProfilesUsage, "sandbox-browser")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxBrowserProfileList(args[1:])
	case subCreate:
		return cmdSandboxBrowserProfileCreate(args[1:])
	case subRm:
		return cmdSandboxBrowserProfileRm(args[1:])
	}
	PrintUsage(os.Stderr, sandboxBrowserProfilesUsage, "sandbox-browser")
	return 1
}

// browserProfileOrgArgs reads profiles' --org: the organization whose
// profiles a command manages (ADR-20261203195815 §3), or "" for your own.
func browserProfileOrgArgs(name string, args []string) (string, []string, bool) {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet(name, flag.ContinueOnError)
	org := fs.String("org", "", "the organization whose browser profiles to manage")
	// rm asks nothing; --yes is taken, as every other delete takes it, so a
	// script that passes it does not fail.
	if strings.HasSuffix(name, " rm") {
		_ = fs.Bool("yes", false, "confirm without prompting (rm never prompts)")
	}
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) {
		return "", nil, false
	}
	return *org, positional, true
}

func cmdSandboxBrowserProfileList(args []string) int {
	org, positional, ok := browserProfileOrgArgs("sandbox browser profiles list", args)
	if !ok || len(positional) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser profiles list [--org ORG]", "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxBrowserProfileList
	if org != "" {
		out, err = client.ListOrgBrowserProfiles(context.Background(), org)
	} else {
		out, err = client.ListBrowserProfiles(context.Background())
	}
	if err != nil {
		return printErr("Could not list browser profiles", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("browser profiles", "a browser session creates one the first time it saves a profile it names", "")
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

// profileExpiry is the day an unused profile is deleted, or "-" while a
// session holds it.
func profileExpiry(p api.SandboxBrowserProfile) string {
	if p.ExpiresAt == nil {
		return "-"
	}
	return p.ExpiresAt.Local().Format(time.DateOnly)
}

// cmdSandboxBrowserProfileCreate creates an organization's empty profile;
// your own are created by the first session that names them.
func cmdSandboxBrowserProfileCreate(args []string) int {
	org, positional, ok := browserProfileOrgArgs("sandbox browser profiles create", args)
	if !ok || len(positional) != 1 || org == "" {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser profiles create <name> --org ORG", "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.CreateOrgBrowserProfile(context.Background(), org, positional[0])
	if err != nil {
		return printErr("Could not create the browser profile", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	PrintOK(osStdout, "Created browser profile %s in %s; sessions name it with --profile %s --profile-org %s", p.Name, org, p.Name, org)
	return 0
}

func cmdSandboxBrowserProfileRm(args []string) int {
	org, positional, ok := browserProfileOrgArgs("sandbox browser profiles rm", args)
	if !ok || len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser profiles rm <name> [--org ORG]", "sandbox-browser")
		return 1
	}
	name := positional[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if org != "" {
		err = client.DeleteOrgBrowserProfile(context.Background(), org, name)
	} else {
		err = client.DeleteBrowserProfile(context.Background(), name)
	}
	if err != nil {
		return printErr("Could not delete the browser profile", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted browser profile %s", name)
	}
	return 0
}

// cmdSandboxBrowserDevices lists the device presets a browser session may
// name with --device (ADR-20261205144118 §2). They ship with the CLI.
func cmdSandboxBrowserDevices(args []string) int {
	if len(args) != 1 || args[0] != subList {
		PrintUsage(os.Stderr, sandboxBrowserDevicesUsage, "sandbox-browser")
		return 1
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(api.SandboxDevicePresets))
	}
	for _, p := range api.SandboxDevicePresets {
		kind := "desktop"
		if p.Viewport.Mobile {
			kind = "mobile"
		}
		_, _ = fmt.Fprintf(osStdout, "%-14s %4dx%-4d @%-5s %s\n", p.Name, p.Viewport.Width, p.Viewport.Height,
			strconv.FormatFloat(p.Viewport.Scale, 'f', -1, 64), kind)
	}
	return 0
}
