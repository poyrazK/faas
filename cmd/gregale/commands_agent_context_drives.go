package main

// `gregale agent context create|list|get|rm|build|builds|versions`
// (ADR-20261027090019, rollout step 2): declare the code and dependencies an
// agent run mounts, and follow the versions agentd resolves.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextCreateUsage = "usage: gregale agent context create <name> (--git OWNER/REPO@REF [--path DIR] [--installation ID] [--deps CMD --lockfile FILE...] [--package NAME@VERSION...] | --file SPEC.json) [--deliver pr:PATTERN...] [--refresh push|manual] [--description TEXT]"
	agentContextBuildUsage  = "usage: gregale agent context refresh <name> [--no-wait]"
)

// agentContextCreateRequest builds the request from flags, or reads it whole
// from --file (- is stdin).
func agentContextCreateRequest(name, file, git, path string, installation int64, deps string, lockfiles, packages []string) (api.CreateAgentContextRequest, error) {
	var req api.CreateAgentContextRequest
	if file != "" {
		if git != "" || deps != "" || len(packages) > 0 {
			return req, fmt.Errorf("--file declares the sources; drop --git, --deps and --package")
		}
		var body []byte
		var err error
		if file == "-" {
			body, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		} else {
			body, err = os.ReadFile(file)
		}
		if err != nil {
			return req, fmt.Errorf("read %s: %w", file, err)
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return req, fmt.Errorf("%s: %w", file, err)
		}
		req.Name = name
		return req, nil
	}
	req.Name = name
	if git != "" {
		repo, ref, ok := strings.Cut(git, "@")
		if !ok || repo == "" || ref == "" {
			return req, fmt.Errorf("--git must be OWNER/REPO@REF (a branch or a commit SHA)")
		}
		req.Sources = append(req.Sources, api.AgentContextSource{Name: "code", Kind: api.AgentContextSourceGit, Repository: repo, Ref: ref, Path: path, InstallationID: installation})
	}
	if deps != "" {
		if git == "" {
			return req, fmt.Errorf("--deps runs over the --git repository; add --git")
		}
		req.Sources = append(req.Sources, api.AgentContextSource{Name: "deps", Kind: api.AgentContextSourceDeps, Command: deps, Lockfiles: lockfiles})
	} else if len(lockfiles) > 0 {
		return req, fmt.Errorf("--lockfile keys the --deps image; add --deps")
	}
	for _, p := range packages {
		pkg, _, _ := strings.Cut(p, "@")
		req.Sources = append(req.Sources, api.AgentContextSource{Name: "pkg-" + pkg, Kind: api.AgentContextSourcePackage, Package: p})
	}
	if len(req.Sources) == 0 {
		return req, fmt.Errorf("declare at least one source: --git, --package or --file")
	}
	return req, nil
}

func cmdAgentContextCreate(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context create", flag.ContinueOnError)
	git := fs.String("git", "", "repository and ref, OWNER/REPO@BRANCH or OWNER/REPO@SHA")
	path := fs.String("path", "", "only this directory of the repository")
	installation := fs.Int64("installation", 0, "GitHub installation ID (default: the account's most recent)")
	deps := fs.String("deps", "", "dependency install command run over the repository, e.g. \"npm ci\"")
	var lockfiles, packages, deliveries repeatedFlag
	fs.Var(&lockfiles, "lockfile", "a lockfile that keys the dependency image (repeatable)")
	fs.Var(&packages, "package", "a context package, NAME@VERSION or NAME@live (repeatable)")
	fs.Var(&deliveries, "deliver", "an allowed delivery, pr:PATTERN or branch:PATTERN (repeatable)")
	file := fs.String("file", "", "a JSON declaration (sources, permissions, refresh, description); - reads stdin")
	refresh := fs.String("refresh", "", "push (rebuild when the branch moves, default) or manual")
	description := fs.String("description", "", "what the context is for")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, agentContextCreateUsage, "agent-contexts")
		return 1
	}
	req, err := agentContextCreateRequest(positional[0], *file, *git, *path, *installation, *deps, lockfiles, packages)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		PrintUsage(os.Stderr, agentContextCreateUsage, "agent-contexts")
		return 1
	}
	if len(deliveries) > 0 {
		req.Permissions.Deliveries = deliveries
	}
	if *refresh != "" {
		req.Refresh = *refresh
	}
	if *description != "" {
		req.Description = *description
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.CreateAgentContextDrive(context.Background(), req)
	if err != nil {
		return printErr("Could not create the agent context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Created agent context %s; resolving its first version", out.Name)
	_, _ = fmt.Fprintf(osStdout, "Next: gregale agent context get %s\n", out.Name)
	return 0
}

func cmdAgentContextDriveList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale agent context list", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextDrives(context.Background())
	if err != nil {
		return printErr("Could not list agent contexts", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Contexts))
	}
	if len(out.Contexts) == 0 {
		printEmptyResult("agent contexts", "", "gregale agent context create shop --git acme/shop@main --deps \"npm ci\" --lockfile package-lock.json")
		return 0
	}
	for _, c := range out.Contexts {
		latest := "-"
		if c.Latest != nil {
			latest = fmt.Sprintf("v%d %s", c.Latest.Version, c.Latest.Status)
		}
		_, _ = fmt.Fprintf(osStdout, "%-24s %2d sources  %-16s %s\n", c.Name, len(c.Sources), latest, c.Description)
	}
	return 0
}

func cmdAgentContextDriveGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent context get <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	c, err := client.GetAgentContextDrive(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the agent context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	_, _ = fmt.Fprintf(osStdout, "%s  refresh %s\n", c.Name, c.Refresh)
	if c.Description != "" {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", c.Description)
	}
	for _, s := range c.Sources {
		_, _ = fmt.Fprintf(osStdout, "  source %-16s %s\n", s.Name, describeAgentContextSource(s))
	}
	for _, d := range c.Permissions.Deliveries {
		_, _ = fmt.Fprintf(osStdout, "  deliver %s\n", d)
	}
	if c.Latest != nil {
		_, _ = fmt.Fprintf(osStdout, "  latest version %d (%s) %s\n", c.Latest.Version, c.Latest.Status, c.Latest.Digest[:12])
	}
	if b := c.LastBuild; b != nil {
		printAgentContextBuild(b)
	}
	return 0
}

func describeAgentContextSource(s api.AgentContextSource) string {
	switch s.Kind {
	case api.AgentContextSourceGit:
		out := "git " + s.Repository + "@" + s.Ref
		if s.Path != "" {
			out += " path " + s.Path
		}
		return out
	case api.AgentContextSourceDeps:
		return fmt.Sprintf("deps %q over %s, keyed by %s", s.Command, s.In, strings.Join(s.Lockfiles, ", "))
	case api.AgentContextSourcePackage:
		return "package " + s.Package
	}
	return s.Kind
}

func printAgentContextBuild(b *api.AgentContextBuild) {
	line := fmt.Sprintf("  build %s %s (%s)", b.ID, b.State, b.Reason)
	if b.Version != nil {
		line += fmt.Sprintf(" -> version %d", *b.Version)
		if b.Reused {
			line += " (reused)"
		}
	}
	if b.ErrorCode != "" {
		line += ": " + b.ErrorCode + ": " + b.Error
	}
	_, _ = fmt.Fprintln(osStdout, line)
}

func cmdAgentContextDriveRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent context delete <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentContextDrive(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the agent context", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted agent context %s", args[0])
	}
	return 0
}

func cmdAgentContextBuild(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("agent context build", flag.ContinueOnError)
	noWait := fs.Bool("no-wait", false, "print the build request without waiting for agentd to resolve it")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, agentContextBuildUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, name := context.Background(), positional[0]
	b, err := client.BuildAgentContextDrive(ctx, name)
	if err != nil {
		return printErr("Could not request the build", err)
	}
	deadline := time.Now().Add(2 * api.AgentContextResolveLeaseSeconds * time.Second)
	for !*noWait && (b.State == api.AgentContextBuildPending || b.State == api.AgentContextBuildResolving) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		list, err := client.ListAgentContextDriveBuilds(ctx, name, 5)
		if err != nil {
			return printErr("Could not read the build", err)
		}
		for _, cand := range list.Builds {
			if cand.ID == b.ID {
				b = cand
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(b))
	}
	printAgentContextBuild(&b)
	if b.State == api.AgentContextBuildFailed {
		return 1
	}
	return 0
}

func cmdAgentContextBuilds(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent context build list <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextDriveBuilds(context.Background(), args[0], 0)
	if err != nil {
		return printErr("Could not list the context's builds", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Builds))
	}
	for i := range out.Builds {
		printAgentContextBuild(&out.Builds[i])
	}
	return 0
}

func cmdAgentContextDriveVersions(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent context version list <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextDriveVersions(context.Background(), args[0])
	if err != nil {
		return printErr("Could not list the context's versions", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Versions))
	}
	for _, v := range out.Versions {
		pins := make([]string, 0, len(v.Revisions))
		for _, r := range v.Revisions {
			switch {
			case r.Commit != "":
				pins = append(pins, r.Source+"="+r.Commit[:12])
			case r.PackageVersion > 0:
				pins = append(pins, fmt.Sprintf("%s=%s@%d", r.Source, r.Package, r.PackageVersion))
			}
		}
		_, _ = fmt.Fprintf(osStdout, "%-6d %-9s %s  %s  %s\n", v.Version, v.Status, v.Digest[:12],
			v.CreatedAt.UTC().Format("2006-01-02 15:04"), strings.Join(pins, " "))
	}
	return 0
}
