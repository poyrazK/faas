package main

// `gregale agent package init` (ADR-20261218233807 amendment 10): build a
// context package from the agent instructions a repository already has.

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextInitUsage = "usage: gregale agent package init [<dir>] [--name NAME] [--out DIR] [--docs PATH]... [--force]"
	agentContextInitOut   = "agent-context"
	// agentContextLeftoversShown is how many old files init names.
	agentContextLeftoversShown = 20
)

// agentContextInitResult is the --json answer of init.
type agentContextInitResult struct {
	Name         string                      `json:"name"`
	Dir          string                      `json:"dir"`
	Files        []agentcontext.ImportedFile `json:"files"`
	Skipped      []agentcontext.ImportSkip   `json:"skipped"`
	PinnedTokens int                         `json:"pinned_tokens"`
	Warnings     []string                    `json:"warnings"`
}

func cmdAgentContextInit(args []string) int {
	flags, positional := splitArgsForFlags(args, "force")
	fset := newFlagSet("agent context init", flag.ContinueOnError)
	name := fset.String("name", "", "the package name (default: the directory name)")
	out := fset.String("out", "", "where to write the package (default <dir>/"+agentContextInitOut+")")
	force := fset.Bool("force", false, "write into a directory that has files")
	var docs multiFlag
	fset.Var(&docs, "docs", "a document or directory of documents to add as knowledge (repeatable)")
	if err := fset.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fset) || len(positional) > 1 {
		PrintUsage(os.Stderr, agentContextInitUsage, "agent-contexts")
		return 1
	}
	dir := "."
	if len(positional) == 1 {
		dir = positional[0]
	}
	if *out == "" {
		*out = filepath.Join(dir, agentContextInitOut)
	}
	if *name == "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return printErr("Could not read the directory", err)
		}
		if *name = agentcontext.PackageName(filepath.Base(abs)); *name == "" {
			printCommandValidation(os.Stderr, "could not make a package name from %s; pass --name\n", abs)
			return 1
		}
	}
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 && !*force {
		printCommandValidation(os.Stderr, "%s has files; pass --force to write over them, or --out for another directory\n", *out)
		return 1
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return printErr("Could not read "+*out, err)
	}
	im, err := importAgentContext(dir, *out, *name, docs)
	if err != nil {
		var problem *agentcontext.Problem
		if errors.As(err, &problem) {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
		return printErr("Could not read "+dir, err)
	}
	if err := writeAgentContext(*out, im.Bundle); err != nil {
		return printErr("Could not write the package", err)
	}
	left, err := agentContextLeftovers(*out, im.Bundle)
	if err != nil {
		return printErr("Could not read "+*out, err)
	}
	im.Bundle.Warnings = append(im.Bundle.Warnings, left...)
	if im.PinnedBytes > api.AgentContextInjectMaxBytes {
		im.Bundle.Warnings = append(im.Bundle.Warnings, fmt.Sprintf(
			"instructions/ holds %d bytes and at most %d can be injected; move what is not always needed to knowledge/", im.PinnedBytes, api.AgentContextInjectMaxBytes))
	}
	return printAgentContextInit(*out, im)
}

// importAgentContext reads dir through an os.Root, so a link cannot bring in
// a file from outside it.
func importAgentContext(dir, out, name string, docs []string) (agentcontext.Import, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return agentcontext.Import{}, err
	}
	defer func() { _ = root.Close() }()
	opts := agentcontext.ImportOptions{Name: name, Docs: docs}
	absDir, errDir := filepath.Abs(dir)
	absOut, errOut := filepath.Abs(out)
	if errDir == nil && errOut == nil {
		if rel, err := filepath.Rel(absDir, absOut); err == nil && rel != "." && filepath.IsLocal(rel) {
			opts.Skip = []string{filepath.ToSlash(rel)}
		}
	}
	return agentcontext.ImportRepository(root.FS(), opts)
}

func writeAgentContext(out string, b agentcontext.Bundle) error {
	manifest, err := agentcontext.ManifestYAML(b.Manifest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	// The root keeps an existing link in out from redirecting a write.
	root, err := os.OpenRoot(out)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(agentcontext.ManifestPath, manifest, 0o644); err != nil {
		return err
	}
	for _, f := range b.Files {
		p := filepath.FromSlash(f.Path)
		if err := root.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := root.WriteFile(p, f.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// agentContextLeftovers warns about files in out that this import did not
// write. They stay part of the package, and nothing tells an earlier
// import's file from one the user added, so they are named and not removed.
func agentContextLeftovers(out string, b agentcontext.Bundle) ([]string, error) {
	wrote := map[string]bool{agentcontext.ManifestPath: true}
	for _, f := range b.Files {
		wrote[f.Path] = true
	}
	var warnings []string
	more := 0
	err := fs.WalkDir(os.DirFS(out), ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p != "." && strings.HasPrefix(d.Name(), "."): // A push skips it too.
			if d.IsDir() {
				return fs.SkipDir
			}
		case d.IsDir() || wrote[p]:
		case len(warnings) == agentContextLeftoversShown:
			more++
		default:
			warnings = append(warnings, p+" was there before and is still part of the package; delete it if its source is gone")
		}
		return nil
	})
	if more > 0 {
		warnings = append(warnings, fmt.Sprintf("%d more files were there before", more))
	}
	return warnings, err
}

func printAgentContextInit(out string, im agentcontext.Import) int {
	if jsonOutput {
		res := agentContextInitResult{Name: im.Bundle.Manifest.Name, Dir: out, Files: im.Files, Skipped: im.Skipped,
			PinnedTokens: im.PinnedTokens, Warnings: im.Bundle.Warnings}
		if res.Skipped == nil {
			res.Skipped = []agentcontext.ImportSkip{}
		}
		if res.Warnings == nil {
			res.Warnings = []string{}
		}
		return jsonOut(writeJSON(res))
	}
	PrintOK(osStdout, "Wrote package %s to %s: %d files, ~%d tokens in every injected call", im.Bundle.Manifest.Name, out, len(im.Files), im.PinnedTokens)
	for _, f := range im.Files {
		when := "on demand"
		if f.Always {
			when = "always"
		}
		_, _ = fmt.Fprintf(osStdout, "  %-9s  ~%-6d %s <- %s\n", when, f.Tokens, f.Path, f.Source)
	}
	for _, s := range im.Skipped {
		_, _ = fmt.Fprintf(osStdout, "  skipped    %s: %s\n", s.Source, s.Reason)
	}
	for _, w := range im.Bundle.Warnings {
		_, _ = fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	target := out
	if strings.ContainsAny(target, " \t") {
		target = "'" + target + "'"
	}
	_, _ = fmt.Fprintf(osStdout, "\nNext: gregale agent package push %s\n", target)
	return 0
}
