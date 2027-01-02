package main

// `gregale agent context`: declared contexts (ADR-20261027090019,
// commands_agent_context_drives.go) and, under `package` (ADR-20261218233807
// §1–§2), pushing a directory as a versioned context package, moving its live
// version, and reading what an agent would read: the resolution, its
// INDEX.md, files and search.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextsUsage       = "usage: gregale agent context <create|list|get|build|builds|versions|rm|package|runs|bind|unbind|bindings|needs> [args]"
	agentContextPackageUsage = "usage: gregale agent package <init|push|git|list|get|diff|resolve|render|read|search|semantic|usage|promote|rollback|rm|suggest|propose|proposals|evaluate|evaluations|suite|tests|canary> [args]"
	agentContextPushUsage    = "usage: gregale agent package push <dir> [--name NAME] [--note TEXT] [--live]"
	agentContextVersionHelp  = "version number, or live (default)"
)

func cmdAgentContexts(args []string) int {
	parent, _ := lookupCliCommand("agent-contexts")
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentContextsUsage, "agent-contexts")
		return 1
	}
	switch args[0] {
	case "create":
		return cmdAgentContextCreate(args[1:])
	case subList:
		return cmdAgentContextDriveList(args[1:])
	case subGet:
		return cmdAgentContextDriveGet(args[1:])
	case "build":
		return cmdAgentContextBuild(args[1:])
	case "builds":
		return cmdAgentContextBuilds(args[1:])
	case "versions":
		return cmdAgentContextDriveVersions(args[1:])
	case subRm:
		return cmdAgentContextDriveRm(args[1:])
	case "package":
		return cmdAgentContextPackage(args[1:])
	case "runs":
		return cmdAgentContextRuns(args[1:])
	case "bind":
		return cmdAgentContextBind(args[1:])
	case "unbind":
		return cmdAgentContextUnbind(args[1:])
	case "bindings":
		return cmdAgentContextBindings(args[1:])
	case "needs":
		return cmdAgentContextNeeds(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown agent context subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "agent-contexts", parent, args[0])
}

// cmdAgentContextPackage serves `gregale agent context package`: the
// knowledge packages a context names (ADR-20261218233807 §1–§8).
func cmdAgentContextPackage(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentContextPackageUsage, "agent-contexts")
		return 1
	}
	switch args[0] {
	case "init":
		return cmdAgentContextInit(args[1:])
	case "push":
		return cmdAgentContextPush(args[1:])
	case "git":
		return cmdAgentContextGit(args[1:])
	case subList:
		return cmdAgentContextList(args[1:])
	case subGet:
		return cmdAgentContextGet(args[1:])
	case "diff":
		return cmdAgentContextDiff(args[1:])
	case "resolve":
		return cmdAgentContextResolve(args[1:])
	case "render":
		return cmdAgentContextRender(args[1:])
	case "read":
		return cmdAgentContextRead(args[1:])
	case "search":
		return cmdAgentContextSearch(args[1:])
	case "semantic":
		return cmdAgentContextSemantic(args[1:])
	case "usage":
		return cmdAgentContextUsage(args[1:])
	case "promote":
		return cmdAgentContextPromote(args[1:])
	case "rollback":
		return cmdAgentContextRollback(args[1:])
	case subRm:
		return cmdAgentContextRm(args[1:])
	case "suggest":
		return cmdAgentContextSuggest(args[1:])
	case "propose":
		return cmdAgentContextPropose(args[1:])
	case "proposals":
		return cmdAgentContextProposals(args[1:])
	case "evaluate":
		return cmdAgentContextEvaluate(args[1:])
	case "evaluations":
		return cmdAgentContextEvaluations(args[1:])
	case "suite":
		return cmdAgentContextSuite(args[1:])
	case "tests":
		return cmdAgentContextTests(args[1:])
	case "canary":
		return cmdAgentContextCanary(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown agent context package subcommand %q\n", args[0])
	PrintUsage(os.Stderr, agentContextPackageUsage, "agent-contexts")
	return 1
}

// parseAgentContextVersion reads a --version value: a number or live (0).
func parseAgentContextVersion(s string) (int, error) {
	if s == "" || s == "live" {
		return 0, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("--version must be a positive number or live, not %q", s)
	}
	return v, nil
}

// packAgentContext tars and gzips a directory's regular files. Hidden
// directories (.git and the like) are skipped; links are refused, as the
// server would refuse them.
func packAgentContext(dir string) ([]byte, int, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	files := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link; packages hold regular files only", rel)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if buf.Len()+len(data) > api.AgentContextArchiveMaxBytes {
			return fmt.Errorf("the directory holds more than %d bytes", api.AgentContextArchiveMaxBytes)
		}
		files++
		if err := tw.WriteHeader(&tar.Header{Name: rel, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	if err := tw.Close(); err != nil {
		return nil, 0, err
	}
	if err := zw.Close(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), files, nil
}

// agentContextNameFromDir reads name: from context.yaml, else the
// directory's base name.
func agentContextNameFromDir(dir string) string {
	if raw, err := os.ReadFile(filepath.Join(dir, "context.yaml")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "name:"); ok {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	return strings.ToLower(filepath.Base(abs))
}

func cmdAgentContextPush(args []string) int {
	flags, positional := splitArgsForFlags(args, "live")
	fs := newFlagSet("agent context push", flag.ContinueOnError)
	name := fs.String("name", "", "the package name (default: name in context.yaml, else the directory name)")
	note := fs.String("note", "", "a note stored with the version")
	live := fs.Bool("live", false, "make the new version live (the first version always is)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, agentContextPushUsage, "agent-contexts")
		return 1
	}
	dir := positional[0]
	if *name == "" {
		*name = agentContextNameFromDir(dir)
	}
	archive, files, err := packAgentContext(dir)
	if err != nil {
		printCommandValidation(os.Stderr, "could not pack %s: %v\n", dir, err)
		return 1
	}
	if files == 0 {
		printCommandValidation(os.Stderr, "%s has no files to push\n", dir)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	res, err := client.PushAgentContext(context.Background(), *name, bytes.NewReader(archive), int64(len(archive)), *note, *live)
	if err != nil {
		return printErr("Could not push the agent context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(res))
	}
	v := res.Version
	if !res.Created {
		PrintOK(osStdout, "%s@%d is unchanged; nothing pushed", v.Package, v.Version)
	} else {
		state := "not live; promote it with gregale agent package promote " + v.Package + " " + strconv.Itoa(v.Version)
		if v.Live {
			state = "live"
		}
		PrintOK(osStdout, "Pushed %s@%d: %d files, ~%d tokens (%s)", v.Package, v.Version, v.FileCount, v.TotalTokens, state)
	}
	for _, w := range v.Warnings {
		_, _ = fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	return 0
}

func cmdAgentContextList(args []string) int {
	if len(args) > 1 {
		PrintUsage(os.Stderr, "usage: gregale agent package list [<name>]", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if len(args) == 1 {
		out, err := client.ListAgentContextVersions(ctx, args[0])
		if err != nil {
			return printErr("Could not list the package's versions", err)
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(out.Versions))
		}
		for _, v := range out.Versions {
			mark := ""
			switch {
			case v.Live:
				mark = "live"
			case v.PreviousLive:
				mark = "previous"
			}
			_, _ = fmt.Fprintf(osStdout, "%-6d %-8s %4d files  ~%-8d tokens  %s  %s\n", v.Version, mark, v.FileCount, v.TotalTokens,
				v.CreatedAt.UTC().Format("2006-01-02 15:04"), v.Note)
		}
		return 0
	}
	out, err := client.ListAgentContexts(ctx)
	if err != nil {
		return printErr("Could not list agent contexts", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Packages))
	}
	if len(out.Packages) == 0 {
		printEmptyResult("agent context packages", "", "gregale agent package push ./context")
		return 0
	}
	for _, p := range out.Packages {
		live := "-"
		if p.LiveVersion != nil {
			live = strconv.Itoa(*p.LiveVersion)
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s live %-5s latest %-5d %s\n", p.Name, live, p.LatestVersion, p.Description)
	}
	return 0
}

// agentContextTarget parses `<name> [--version V]` and the extra
// positionals a subcommand takes.
func agentContextTarget(name string, args []string, extra int, usage string) (string, int, []string, bool) {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context "+name, flag.ContinueOnError)
	version := fs.String("version", "live", agentContextVersionHelp)
	if err := fs.Parse(flags); err != nil {
		return "", 0, nil, false
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 1+extra {
		PrintUsage(os.Stderr, usage, "agent-contexts")
		return "", 0, nil, false
	}
	v, err := parseAgentContextVersion(*version)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return "", 0, nil, false
	}
	return positional[0], v, positional[1:], true
}

func cmdAgentContextGet(args []string) int {
	name, version, rest, ok := agentContextTarget("get", args, 0, "usage: gregale agent package get <name> [--version N|live]")
	if !ok || len(rest) != 0 {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	v, err := client.GetAgentContextVersion(context.Background(), name, version)
	if err != nil {
		return printErr("Could not read the agent context version", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(v))
	}
	_, _ = fmt.Fprintf(osStdout, "package:  %s@%d (live: %v)\ndigest:   %s\nfiles:    %d, %d bytes, ~%d tokens\n", v.Package, v.Version, v.Live,
		v.Digest, v.FileCount, v.TotalBytes, v.TotalTokens)
	if len(v.Manifest.Requires) > 0 {
		_, _ = fmt.Fprintf(osStdout, "requires: %s\n", strings.Join(v.Manifest.Requires, ", "))
	}
	if v.Note != "" {
		_, _ = fmt.Fprintf(osStdout, "note:     %s\n", v.Note)
	}
	for _, f := range v.Files {
		_, _ = fmt.Fprintf(osStdout, "  %-56s ~%d tokens\n", f.Path, f.Tokens)
	}
	return 0
}

func cmdAgentContextDiff(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context diff", flag.ContinueOnError)
	from := fs.String("from", "", "the older version")
	to := fs.String("to", "live", "the newer version, or live")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *from == "" {
		PrintUsage(os.Stderr, "usage: gregale agent package diff <name> --from N [--to N|live]", "agent-contexts")
		return 1
	}
	f, err1 := parseAgentContextVersion(*from)
	t, err2 := parseAgentContextVersion(*to)
	if err := errors.Join(err1, err2); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.DiffAgentContext(context.Background(), positional[0], f, t)
	if err != nil {
		return printErr("Could not diff the versions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	_, _ = fmt.Fprintf(osStdout, "%s %d → %d\n", d.Package, d.From, d.To)
	for _, p := range d.Added {
		_, _ = fmt.Fprintf(osStdout, "+ %s\n", p)
	}
	for _, p := range d.Removed {
		_, _ = fmt.Fprintf(osStdout, "- %s\n", p)
	}
	for _, p := range d.Changed {
		_, _ = fmt.Fprintf(osStdout, "~ %s\n", p)
	}
	if d.ManifestChanged {
		_, _ = fmt.Fprintln(osStdout, "~ context.yaml")
	}
	return 0
}

func cmdAgentContextResolve(args []string) int {
	name, version, rest, ok := agentContextTarget("resolve", args, 0, "usage: gregale agent package resolve <name> [--version N|live]")
	if !ok || len(rest) != 0 {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	res, err := client.ResolveAgentContext(context.Background(), name, version)
	if err != nil {
		return printErr("Could not resolve the agent context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(res))
	}
	var pkgs []string
	for _, p := range res.Packages {
		pkgs = append(pkgs, fmt.Sprintf("%s@%d", p.Name, p.Version))
	}
	_, _ = fmt.Fprintf(osStdout, "resolution: %s\npackages:   %s\nfiles:      %d, ~%d tokens (%d pinned)\n", res.ID, strings.Join(pkgs, " "),
		len(res.Files), res.TotalTokens, res.PinnedTokens)
	if res.BudgetTokens > 0 && res.PinnedTokens > res.BudgetTokens {
		_, _ = fmt.Fprintf(os.Stderr, "warning: pinned files (~%d tokens) exceed the package's budget_tokens (%d)\n", res.PinnedTokens, res.BudgetTokens)
	}
	return 0
}

func cmdAgentContextRender(args []string) int {
	name, version, rest, ok := agentContextTarget("render", args, 0, "usage: gregale agent package render <name> [--version N|live]")
	if !ok || len(rest) != 0 {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	idx, err := client.GetAgentContextIndex(context.Background(), name, version)
	if err != nil {
		return printErr("Could not render the agent context index", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(idx))
	}
	_, _ = fmt.Fprint(osStdout, idx.Markdown)
	return 0
}

func cmdAgentContextRead(args []string) int {
	name, version, rest, ok := agentContextTarget("read", args, 1, "usage: gregale agent package read <name> <path> [--version N|live]")
	if !ok || len(rest) != 1 {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	body, err := client.ReadAgentContextFile(context.Background(), name, version, rest[0])
	if err != nil {
		return printErr("Could not read the file", err)
	}
	_, _ = osStdout.Write(body)
	return 0
}

func cmdAgentContextSearch(args []string) int {
	flags, positional := splitArgsForFlags(args, "keyword")
	fs := newFlagSet("agent context search", flag.ContinueOnError)
	version := fs.String("version", "live", agentContextVersionHelp)
	limit := fs.Int("limit", 20, "most hits to show")
	keyword := fs.Bool("keyword", false, "use keywords only, for a package that is also searched by meaning")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 2 {
		PrintUsage(os.Stderr, "usage: gregale agent package search <name> <words...> [--version N|live] [--limit N] [--keyword]", "agent-contexts")
		return 1
	}
	v, err := parseAgentContextVersion(*version)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	mode := ""
	if *keyword {
		mode = api.AgentContextSearchKeyword
	}
	out, err := client.SearchAgentContext(context.Background(), positional[0], v, api.AgentContextSearchRequest{
		Query: strings.Join(positional[1:], " "), Limit: *limit, Mode: mode})
	if err != nil {
		return printErr("Could not search the agent context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.Indexing {
		_, _ = fmt.Fprintln(os.Stderr, "note: some files are still being indexed; only keywords find them")
	}
	if len(out.Hits) == 0 {
		printEmptyResult("matches", "", "")
		return 0
	}
	for _, h := range out.Hits {
		_, _ = fmt.Fprintf(osStdout, "%s:%d: %s\n", h.Path, h.Line, h.Text)
	}
	if out.Truncated {
		_, _ = fmt.Fprintln(os.Stderr, "warning: the resolution is larger than the search bound; some files were not searched")
	}
	return 0
}

func cmdAgentContextPromote(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, "usage: gregale agent package promote <name> <version>", "agent-contexts")
		return 1
	}
	v, err := strconv.Atoi(args[1])
	if err != nil || v < 1 {
		printCommandValidation(os.Stderr, "the version must be a positive number\n")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.SetAgentContextLive(context.Background(), args[0], v)
	if err != nil {
		return printErr("Could not make the version live", err)
	}
	return printAgentContextPointers(p)
}

func cmdAgentContextRollback(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent package rollback <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.RollBackAgentContext(context.Background(), args[0])
	if err != nil {
		return printErr("Could not roll back the package", err)
	}
	return printAgentContextPointers(p)
}

func printAgentContextPointers(p api.AgentContextPackage) int {
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	prev := "none"
	if p.PreviousLiveVersion != nil {
		prev = strconv.Itoa(*p.PreviousLiveVersion)
	}
	PrintOK(osStdout, "%s is live at version %d (previous: %s)", p.Name, *p.LiveVersion, prev)
	return 0
}

func cmdAgentContextRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale agent package delete <name>", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentContext(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the package", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted agent context package %s and its versions", args[0])
	}
	return 0
}
