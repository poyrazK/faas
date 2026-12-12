package main

// `gregale project move` and `gregale app move` (ADR-20261129140000): moving
// a project with its apps, or an app that is not in a project, into another
// organization needs a recent sign-in in the browser by an owner or admin of
// both organizations. The CLI hands off to the dashboard page that shows
// what moves and asks for confirmation.

import (
	"errors"
	"flag"
	"net/url"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjectsMove(args []string) int {
	return cmdOrgResourceMove(api.OrgMoveKindProject, args)
}

func cmdAppsMove(args []string) int {
	return cmdOrgResourceMove(api.OrgMoveKindApp, args)
}

func cmdOrgResourceMove(kind string, args []string) int {
	fs := newFlagSet(kind+" move", flag.ContinueOnError)
	toOrg := fs.String("to-org", "", "organization to move into (required)")
	fromOrg := fs.String("from-org", "", "organization it is in now (default: the app's own; for a project, your personal account)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *toOrg == "" {
		PrintUsage(os.Stderr, "usage: gregale "+kind+" move <"+kind+"> --to-org <org> [--from-org <org>]", kind+"s")
		return 1
	}
	if *fromOrg != "" {
		if reason := api.ValidateOrgSlug(*fromOrg); reason != "" {
			return printErr("Invalid --from-org", errors.New(reason))
		}
	}
	q := url.Values{"kind": {kind}, "name": {fs.Arg(0)}}
	if *fromOrg != "" {
		q.Set("from", *fromOrg)
	}
	return handOrgOwnerActionToBrowser(*toOrg, "/move?"+q.Encode(),
		"Moving a "+kind+" between organizations needs your signed-in browser. Review what moves and confirm on this page")
}
