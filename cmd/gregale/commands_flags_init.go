package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
)

// flagInitSnippets are the first lines of Flags code per language. The API
// URL comes from GREGALE_API_URL, which Gregale sets in every app
// (ADR-20261018101500 amendment 2026-12-04).
var flagInitSnippets = map[string]string{
	"node": `import { GregaleFlags, GREGALE_FLAG_EVIDENCE_HEADER } from '@gregale/sdk-node/flags';

const flags = new GregaleFlags({ apiURL: process.env.GREGALE_API_URL! });
await flags.start();

// In a request handler:
return flags.runRequest(request.headers, async () => {
  const on = flags.boolean('%[1]s', false).value;
  flags.used('%[1]s');
  const response = on ? await newBehavior(request) : await oldBehavior(request);
  flags.track('%[1]s_done'); // an event experiments and insights can count
  response.headers.set(GREGALE_FLAG_EVIDENCE_HEADER, flags.responseEvidence());
  return response;
});`,
	"python": `import os
from gregale.flags import GregaleFlags, GregaleFlagsMiddleware

flags = GregaleFlags(api_url=os.environ["GREGALE_API_URL"])
app = GregaleFlagsMiddleware(existing_app, flags)  # await flags.start() on startup

# In a request handler:
if flags.boolean("%[1]s", False).value:
    flags.used("%[1]s")
    ...  # new behavior
flags.track("%[1]s_done")  # an event experiments and insights can count`,
	"go": `import "github.com/gregale-dev/gregale-go/flags"

flagClient, err := flags.NewGregaleFlags(flags.GregaleFlagsOptions{APIURL: os.Getenv("GREGALE_API_URL")})
if err != nil {
	return err
}
if err := flagClient.Start(ctx); err != nil {
	return err
}
defer flagClient.Close()
handler := flagClient.Middleware(mux)

// In a request handler:
decision, _ := flagClient.Boolean(r.Context(), "%[1]s", false)
_ = flagClient.Used(r.Context(), "%[1]s")
if decision.Value.(bool) {
	// new behavior
}
flagClient.Track(r.Context(), "%[1]s_done", 0) // an event experiments and insights can count`,
}

// detectFlagInitLanguage reads the project files in dir.
func detectFlagInitLanguage(dir string) string {
	for _, probe := range []struct{ file, lang string }{
		{"package.json", "node"}, {"go.mod", "go"}, {"pyproject.toml", "python"}, {"requirements.txt", "python"},
	} {
		if _, err := os.Stat(filepath.Join(dir, probe.file)); err == nil {
			return probe.lang
		}
	}
	return "node"
}

// cmdFlagsInit is `gregale flag init [KEY]`: create a first flag (unless
// --no-create) and print the code that checks it in the project's language.
// An app that is in no project is first moved into one.
func cmdFlagsInit(args []string) int {
	fs := newFlagSet("flags-init", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	lang := fs.String("lang", "", "node, python or go (default: detected from the directory)")
	app := fs.String("app", "", "app to add the flag to, when it has no project yet (default: the linked app)")
	yes := fs.Bool("yes", false, "move an app without a project into one without asking")
	noCreate := fs.Bool("no-create", false, "only print the code; create no flag")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(positionals) > 1 {
		PrintUsage(os.Stderr, "gregale flag init takes at most one flag KEY", "flags")
		return 1
	}
	key := "new-feature"
	if len(positionals) == 1 {
		key = positionals[0]
	}
	if !flags.ValidKey(key) {
		printCommandValidation(os.Stderr, "gregale flag init: %q is not a valid flag key (lowercase letter, then up to 63 of a-z 0-9 _ -)\n", key)
		return 1
	}
	if *lang == "" {
		*lang = detectFlagInitLanguage(".")
	}
	snippet, ok := flagInitSnippets[*lang]
	if !ok {
		printCommandValidation(os.Stderr, "gregale flag init: --lang is node, python or go, not %q\n", *lang)
		return 1
	}
	snippet = fmt.Sprintf(snippet, key)

	created, version := false, int64(0)
	target := flagInitProject{Linked: true}
	ownApp := *app == ""
	if *project != "" && *app != "" {
		PrintUsage(os.Stderr, "gregale flag init takes --project or --app, not both", "flags")
		return 1
	}
	if !*noCreate {
		if *app == "" {
			defaultLinkedProject(project)
			if *project == "" {
				*app = linkedAppForMissingSlug()
			}
		}
		if *project == "" && *app == "" {
			PrintUsage(os.Stderr, "gregale flag init needs your app: run it in the app's directory after a deploy, or pass --app APP (or --project PROJECT, or --no-create)", "flags")
			return 1
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		ctx := context.Background()
		if *project == "" {
			var code int
			if target, code = flagInitTarget(ctx, client, *app, *environment, *yes, ownApp); code != 0 {
				return code
			}
			*project = target.Slug
			printFlagInitMove(target)
		} else if linked, err := linkedProjectSlug("."); err != nil || linked != *project {
			target.Linked = false
		}
		snap, err := readFlagsSnapshot(ctx, client, *project, *environment)
		if err != nil {
			return printErr("Flags operation failed", flagInitMoved(target, err))
		}
		if _, err := flags.FindFlag(&snap.Config, key); err != nil {
			version, _, err = runFlagsEdit(ctx, client, *project, *environment, flagsEdit(flags.EditCreate(key, nil, nil, "created by gregale flag init")))
			if err != nil {
				return printErr("Flags operation failed", flagInitMoved(target, err))
			}
			created = true
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"key": key, "lang": *lang, "created": created, "version": version, "snippet": snippet,
			"project": *project, "project_created": target.Created, "app_moved": target.Moved}))
	}
	w := osStdout
	projectArg := ""
	if !target.Linked {
		projectArg = " --project " + *project
	}
	switch {
	case created:
		_, _ = fmt.Fprintf(w, "Created %s (off for everyone: default false, version %d) in %s/%s.\n\n", key, version, *project, *environment)
	case !*noCreate:
		_, _ = fmt.Fprintf(w, "%s already exists in %s/%s; nothing changed.\n\n", key, *project, *environment)
	}
	_, _ = fmt.Fprintf(w, "1. Install the %s SDK: https://gregale.dev/docs/sdks\n\n2. Check the flag (%s):\n\n%s\n\n", *lang, *lang, indentLines(snippet, "    "))
	_, _ = fmt.Fprintf(w, "3. Deploy, then turn it on step by step:\n\n    gregale flag rollout set %[1]s 10%[2]s\n    gregale flag rollout set %[1]s 10 --stages 10,50,100 --every 1h%[2]s\n\n", key, projectArg)
	_, _ = fmt.Fprintf(w, "4. See who got it and what happened:\n\n    gregale flag inspect --key %[1]s --customer-id CUSTOMER%[2]s\n    gregale insight event list %[1]s_done%[2]s\n", key, projectArg)
	return 0
}

// printFlagInitMove says what was done before the flag exists: a later
// failure leaves the app in the project.
func printFlagInitMove(target flagInitProject) {
	if jsonOutput || !target.Moved {
		return
	}
	if target.Created {
		PrintOK(osStdout, "Created project %s", target.Slug)
	}
	PrintOK(osStdout, "Moved app %s into project %s; it keeps running as it is", target.App, target.Slug)
}

// flagInitMoved adds a finished move to the error of --json, which prints one
// document. Text output already said it.
func flagInitMoved(target flagInitProject, err error) error {
	if !jsonOutput || !target.Moved {
		return err
	}
	note := fmt.Sprintf("app %s was moved into project %s before this failed; run the command again to create the flag", target.App, target.Slug)
	var refused *api.APIError
	if !errors.As(err, &refused) {
		return fmt.Errorf("%w; %s", err, note)
	}
	noted := *refused
	noted.Problem.Detail = strings.TrimSuffix(noted.Problem.Detail, ".") + "; " + note
	return &noted
}

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return strings.Join(lines, "\n")
}
