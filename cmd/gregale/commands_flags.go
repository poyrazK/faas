package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdFlags(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale flags <"+flagsUsageEditVerbs+"|get|apply|history|inspect|rollback|requests|outcomes|promote> --project SLUG [flags]", "flags")
		return 1
	}
	if args[0] == "experiments" {
		return cmdFlagsExperiments(args[1:])
	}
	if args[0] == "init" {
		return cmdFlagsInit(args[1:])
	}
	if args[0] == "notifications" {
		return cmdFlagsNotifications(args[1:])
	}
	if _, ok := flagsEditVerbs[args[0]]; ok {
		return cmdFlagsEdit(args[0], args[1:])
	}
	if !knownFlagsVerb(args[0]) {
		// `flags bogus` answered "invalid flags command or missing required
		// options", naming neither (Hunt 14 H14-63).
		printCommandValidation(os.Stderr, "gregale flags: unknown subcommand %q\n", args[0])
		parent, _ := lookupCliCommand("flags")
		return unknownSubcommandChoices(os.Stderr, "flags", parent, args[0])
	}
	fs := newFlagSet("flags-"+args[0], flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	file := fs.String("file", "", "JSON update with expected_version and config")
	key := fs.String("key", "", "flag key")
	ruleID := fs.String("rule-id", "", "targeting rule ID for outcomes or rollout promotion")
	customer := fs.String("customer-id", "", "verified platform customer UUID (inspect also takes ref:EXTERNAL_REF)")
	subject := fs.String("subject-id", "", "opaque authenticated application subject ID for inspect")
	fallbackVariant := fs.String("fallback-variant", "", "named-variant fallback for inspect")
	version := fs.Int64("version", 0, "historical version for inspect or rollback")
	configVersion := fs.Int64("config-version", 0, "filter outcomes to one flag configuration version")
	expected := fs.Int64("expected-version", -1, "current version required for rollback or rollout promotion")
	before := fs.Int64("before-version", 0, "history pagination boundary")
	value := fs.String("value", "", "filter requests by true or false")
	variant := fs.String("variant", "", "filter variant request evidence by key")
	used := fs.String("used", "", "filter requests by true or false exposure")
	since := fs.String("since", "24h", "request evidence lookback")
	cursor := fs.String("cursor", "", "request evidence next-page cursor")
	var attrs repeatedFlag
	fs.Var(&attrs, "attr", "simulated request attribute NAME=VALUE for inspect (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		// `flag get --project p newui` reported "--project is required"
		// (prod 2026-11-19): the extra argument was the problem.
		message := fmt.Sprintf("unexpected argument %q", fs.Arg(0))
		if args[0] == "get" {
			message += "; flag get reads the whole configuration (use `--key` with inspect, requests or outcomes)"
		}
		PrintUsage(os.Stderr, message, "flags")
		return 1
	}
	defaultLinkedProject(project)
	if *project == "" || *environment == "" {
		PrintUsage(os.Stderr, "--project is required", "flags")
		return 1
	}
	valid := false
	switch args[0] {
	case "get", "history":
		valid = true
	case "apply":
		valid = *file != ""
	case "inspect":
		valid = *key != "" && (*subject == "" || *customer != "")
	case "requests":
		valid = *key != "" && (*variant == "" || *value == "")
	case "outcomes":
		valid = *key != "" && *configVersion >= 0
	case "promote":
		valid = *key != "" && *ruleID != "" && *expected >= 0
	case "rollback":
		valid = *version > 0 && *expected >= 0
	}
	if !valid {
		PrintUsage(os.Stderr, fmt.Sprintf("gregale %s needs %s", cliTreeSpellPath("flags "+args[0]), flagsVerbRequirements[args[0]]), "flags")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var out json.RawMessage
	switch args[0] {
	case "get":
		out, err = client.ProjectFlags(ctx, *project, *environment)
	case "history":
		out, err = client.ProjectFlagVersions(ctx, *project, *environment, *before)
	case "apply":
		var raw json.RawMessage
		raw, err = readFlagsUpdate(*file)
		if err == nil {
			out, err = client.PublishProjectFlags(ctx, *project, *environment, raw)
		}
	case "inspect":
		var attributes map[string]string
		attributes, err = parseFlagsInspectAttributes(attrs)
		if err != nil {
			printCommandValidation(os.Stderr, "gregale flag inspect: %v\n", err)
			return 1
		}
		out, err = client.InspectProjectFlagWithContext(ctx, *project, *environment, *key, api.InspectFlagContext{Customer: *customer, Subject: *subject, Version: *version, FallbackVariant: *fallbackVariant, Attributes: attributes})
	case "rollback":
		out, err = client.RollbackProjectFlags(ctx, *project, *environment, *expected, *version)
	case "requests":
		out, err = client.ProjectFlagRequests(ctx, *project, *environment, *key, url.Values{"customer_id": {*customer}, "value": {*value}, "variant": {*variant}, "used": {*used}, "since": {*since}, "cursor": {*cursor}})
	case "outcomes":
		query := url.Values{"customer_id": {*customer}, "rule_id": {*ruleID}, "since": {*since}}
		if *configVersion > 0 {
			query.Set("config_version", strconv.FormatInt(*configVersion, 10))
		}
		out, err = client.ProjectFlagOutcomes(ctx, *project, *environment, *key, query)
	case "promote":
		var body []byte
		body, err = json.Marshal(map[string]any{"expected_version": *expected, "rule_id": *ruleID})
		if err == nil {
			out, err = client.PromoteProjectFlagRollout(ctx, *project, *environment, *key, body)
		}
	}
	if err != nil {
		return printErr("Flags operation failed", err)
	}
	return jsonOut(writeJSON(out))
}

func readFlagsUpdate(path string) (json.RawMessage, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, fmt.Errorf("open flag update: %w", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, api.FlagsMaxBundleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read flag update: %w", err)
	}
	if len(raw) > api.FlagsMaxBundleBytes {
		return nil, fmt.Errorf("flag update exceeds %d bytes", api.FlagsMaxBundleBytes)
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid flag update JSON")
	}
	return raw, nil
}

// flagsVerbRequirements names what each flags verb needs beyond --project,
// for the message when it is missing.
var flagsVerbRequirements = map[string]string{
	"get":      "--project",
	"history":  "--project",
	"apply":    "--file (a JSON update with expected_version and config)",
	"inspect":  "--key (and --customer-id with --subject-id)",
	"requests": "--key (--variant and --value cannot be combined)",
	"outcomes": "--key and a non-negative --config-version",
	"promote":  "--key, --rule-id and --expected-version",
	"rollback": "--version and --expected-version",
}

func knownFlagsVerb(verb string) bool {
	_, ok := flagsVerbRequirements[verb]
	return ok
}
