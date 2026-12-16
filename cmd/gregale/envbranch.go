package main

// adr: 20261031193635 — environment branches are in beta for paid plans.
// apid decides who may branch (the environment-branches capability flag and
// environment_branches_enabled); the CLI shows `environment branch` unless
// the account's capability view hides it, like any other capability.
// FAAS_ENVIRONMENT_BRANCHES_ENABLED=0 in the shell hides it everywhere,
// including the generated reference.

import (
	"os"
	"strings"
)

func environmentBranchCLI() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FAAS_ENVIRONMENT_BRANCHES_ENABLED"))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// withoutEnvironmentBranches is command as the CLI shows it while branches
// are hidden. It never modifies the shared manifest.
func withoutEnvironmentBranches(command cliCommand) cliCommand {
	if command.Name != "projects" || command.Subcommands == nil {
		return command
	}
	subs := make([]cliSub, 0, len(command.Subcommands))
	for _, sub := range command.Subcommands {
		if sub.Name == "environments" && sub.Subcommands != nil {
			nested := make([]cliSub, 0, len(sub.Subcommands))
			for _, verb := range sub.Subcommands {
				if verb.Name != "branch" {
					nested = append(nested, verb)
				}
			}
			sub.Subcommands = nested
		}
		subs = append(subs, sub)
	}
	command.Subcommands = subs
	return command
}
