package agentcontext

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// A proposal as a pull request (ADR-20261218233807 amendment 12): the files
// a draft changes, put back where the repository keeps them.

// SourceFile is where a repository keeps one package file, below the
// directory the package is read from.
type SourceFile struct {
	Path       string
	Executable bool
	// Copies are other files with the same content, which an import takes
	// once. They change together, or agents would read two versions.
	Copies []SourceFile
}

// SourceChange is one changed repository file.
type SourceChange struct {
	SourceFile
	Content []byte
	Deleted bool
}

// importMain are the files that get a new instruction of an imported
// package, best first: an import has no other place to read one from.
var importMain = []string{
	"instructions/agents.md", "instructions/claude.md", "instructions/claude-project.md", "instructions/gemini.md",
	"instructions/copilot-instructions.md", "instructions/cursorrules.md", "instructions/windsurfrules.md",
}

// SourceChanges are the changes to tree, the repository now, that turn base
// into draft. It refuses a file the repository changed since base, because
// the draft would undo that change, and one it has no place for.
func SourceChanges(tree Tree, base, draft map[string][]byte) ([]SourceChange, error) {
	head := make(map[string][]byte, len(tree.Bundle.Files))
	for _, f := range tree.Bundle.Files {
		head[f.Path] = f.Data
	}
	if tree.Kind == TreeImport {
		base, draft = movedRules(head, base, draft)
	}
	changes := map[string]SourceChange{}
	for _, p := range editedPaths(base, draft) {
		was, had := base[p]
		want, keep := draft[p]
		now, exists := head[p]
		if exists == keep && bytes.Equal(now, want) {
			continue // The repository has this change already.
		}
		if had && !exists && keep && tree.Kind == TreeImport {
			// The version it was drafted from has a file that an earlier
			// proposal added. On the branch that text is in the main agent
			// file, or in no file yet, so only what was added goes there.
			added, ok := bytes.CutPrefix(want, was)
			if !ok {
				return nil, stale(p)
			}
			if err := addSource(tree, head, changes, p, bytes.TrimLeft(added, "\n")); err != nil {
				return nil, err
			}
			continue
		}
		if had != exists || !bytes.Equal(was, now) {
			return nil, stale(p)
		}
		if !exists {
			if err := addSource(tree, head, changes, p, want); err != nil {
				return nil, err
			}
			continue
		}
		src, ok := tree.Sources[p]
		if !ok {
			return nil, unmapped(p, "the repository file it comes from cannot be changed")
		}
		if c, ok := changes[src.Path]; ok && !bytes.Equal(c.Content, want) {
			return nil, unmapped(p, "another changed file comes from the same repository file")
		}
		changes[src.Path] = SourceChange{SourceFile: src, Content: want, Deleted: !keep}
	}
	if len(changes) == 0 {
		return nil, problem("agent_context_proposal_applied", "", "the branch already has every change of this proposal")
	}
	out := make([]SourceChange, 0, len(changes))
	for _, c := range changes {
		copies := c.Copies
		c.Copies = nil
		out = append(out, c)
		for _, file := range copies {
			out = append(out, SourceChange{SourceFile: file, Content: c.Content, Deleted: c.Deleted})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// movedRules gives rules an earlier import put in knowledge/rules/ the path
// they have in head now (amendment 16).
// A version that has a file at both paths holds two rules, which stay apart.
func movedRules(head, base, draft map[string][]byte) (map[string][]byte, map[string][]byte) {
	rename := func(files map[string][]byte) map[string][]byte {
		out := make(map[string][]byte, len(files))
		for p, data := range files {
			if name, ok := strings.CutPrefix(p, "knowledge/rules/"); ok {
				now := RulesDir + name
				_, stays := head[p]
				_, moved := head[now]
				_, inBase := base[now]
				_, inDraft := draft[now]
				if moved && !stays && !inBase && !inDraft {
					p = now
				}
			}
			out[p] = data
		}
		return out
	}
	return rename(base), rename(draft)
}

func stale(p string) error {
	return problem("agent_context_proposal_stale", p,
		"%s on the branch is not the one the proposal was drafted from; if an earlier proposal changed it, merge that one's pull request first, otherwise promote the version synced from the branch, then draft a new proposal", p)
}

// editedPaths are the paths base and draft differ in. New files come last:
// one may be added to a file that changes too.
func editedPaths(base, draft map[string][]byte) []string {
	var changed, added []string
	for p, want := range draft {
		if was, ok := base[p]; !ok {
			added = append(added, p)
		} else if !bytes.Equal(was, want) {
			changed = append(changed, p)
		}
	}
	for p := range base {
		if _, ok := draft[p]; !ok {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	slices.Sort(added)
	return append(changed, added...)
}

// addSource places a file the repository does not have. An import finds
// files by their name, so a new instruction joins the main agent file, unless
// it is there already.
func addSource(tree Tree, head map[string][]byte, changes map[string]SourceChange, p string, data []byte) error {
	if tree.Kind == TreePackage {
		if slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return strings.HasPrefix(s, ".") }) {
			return unmapped(p, "a package read from a repository leaves hidden files out")
		}
		changes[p] = SourceChange{SourceFile: SourceFile{Path: p}, Content: data}
		return nil
	}
	if !strings.HasPrefix(p, "instructions/") {
		return unmapped(p, "the repository has no "+ManifestPath+", so only new files under instructions/ have a place; propose a change to an existing file")
	}
	for _, name := range importMain {
		src, ok := tree.Sources[name]
		if !ok {
			continue
		}
		c, ok := changes[src.Path]
		if !ok {
			c = SourceChange{SourceFile: src, Content: head[name]}
		}
		if c.Deleted {
			continue
		}
		if bytes.Contains(slices.Concat([]byte("\n"), c.Content, []byte("\n")), slices.Concat([]byte("\n"), bytes.TrimSpace(data), []byte("\n"))) {
			return nil
		}
		c.Content = appendText(c.Content, data)
		changes[src.Path] = c
		return nil
	}
	return unmapped(p, "the repository has no AGENTS.md, CLAUDE.md or other main agent file to add it to")
}

func appendText(existing, data []byte) []byte {
	out := bytes.TrimRight(existing, "\n")
	if len(out) == 0 {
		return data
	}
	return slices.Concat(out, []byte("\n\n"), data)
}

func unmapped(p, why string) error {
	return problem("agent_context_pull_request_unmapped", p, "%s cannot go into a pull request: %s", p, why)
}

// ProposalPullRequest is the title and Markdown body of a proposal's pull
// request into a package read from dir. The title is also the commit
// message, so it holds nothing of the correction: "fixes #1" would close an
// issue.
func ProposalPullRequest(p api.AgentContextProposal, dir string, changes []SourceChange) (title, body string) {
	title = "Update agent context " + p.Package
	var b strings.Builder
	fmt.Fprintf(&b, "A correction to the agent context %s, proposed on Gregale.\n\n", code(p.Package))
	if p.RunKey != "" {
		fmt.Fprintf(&b, "It comes from the run %s.\n\n", code(p.RunKey))
	}
	b.WriteString(fenced(p.Correction))
	b.WriteString("\n\nChanged files:\n\n")
	for i, c := range changes {
		if i == api.AgentContextGitCommentFilesMax {
			fmt.Fprintf(&b, "- … and %d more\n", len(changes)-i)
			break
		}
		fmt.Fprintf(&b, "- %s\n", code(path.Join(dir, c.Path)))
	}
	fmt.Fprintf(&b, "\nProposal %s, drafted from version %d.", code(p.ID), p.BaseVersion)
	return title, b.String()
}

// fenced shows text as a code block that nothing in it can end.
func fenced(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "text\n" + strings.TrimSpace(s) + "\n" + fence
}
