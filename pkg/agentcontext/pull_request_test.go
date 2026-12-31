package agentcontext

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
)

func treeOf(t *testing.T, files map[string]string) (Tree, map[string][]byte) {
	t.Helper()
	fsys := fstest.MapFS{}
	for p, s := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(s)}
	}
	tree, err := ReadTree("shop", fsys)
	if err != nil {
		t.Fatal(err)
	}
	base := map[string][]byte{}
	for _, f := range tree.Bundle.Files {
		base[f.Path] = f.Data
	}
	return tree, base
}

func TestSourceChanges(t *testing.T) {
	pkg := map[string]string{ManifestPath: "name: shop\n", "instructions/ui.md": "ui\n", "knowledge/a.md": "a\n"}
	repo := map[string]string{"AGENTS.md": "agents\n", ".cursor/rules/ui.mdc": "ui\n"}
	for name, tc := range map[string]struct {
		repo map[string]string
		base map[string]string // changes of the base against the repository
		edit map[string]string // "-" removes
		want map[string]string
		code string
	}{
		"package edit":     {repo: pkg, edit: map[string]string{"instructions/ui.md": "new\n"}, want: map[string]string{"instructions/ui.md": "new\n"}},
		"package add":      {repo: pkg, edit: map[string]string{"instructions/corrections.md": "c\n"}, want: map[string]string{"instructions/corrections.md": "c\n"}},
		"package remove":   {repo: pkg, edit: map[string]string{"knowledge/a.md": "-"}, want: map[string]string{"knowledge/a.md": "-"}},
		"package hidden":   {repo: pkg, edit: map[string]string{"knowledge/.b.md": "b"}, code: "agent_context_pull_request_unmapped"},
		"import edit":      {repo: repo, edit: map[string]string{"instructions/rules/ui.md": "new\n"}, want: map[string]string{".cursor/rules/ui.mdc": "new\n"}},
		"import add":       {repo: repo, edit: map[string]string{"instructions/corrections.md": "c\n"}, want: map[string]string{"AGENTS.md": "agents\n\nc\n"}},
		"import both":      {repo: repo, edit: map[string]string{"instructions/agents.md": "x\n", "instructions/c.md": "c\n"}, want: map[string]string{"AGENTS.md": "x\n\nc\n"}},
		"import add again": {repo: map[string]string{"AGENTS.md": "agents\n\nc\n"}, edit: map[string]string{"instructions/corrections.md": "c\n"}, code: "agent_context_proposal_applied"},
		// An earlier proposal was promoted: its file is in the base, and on the
		// branch its text is in AGENTS.md, or not there yet.
		"import add more": {repo: map[string]string{"AGENTS.md": "agents\n\n## A\n\na\n"}, base: map[string]string{"instructions/c.md": "## A\n\na\n"},
			edit: map[string]string{"instructions/c.md": "## A\n\na\n\n## B\n\nb\n"}, want: map[string]string{"AGENTS.md": "agents\n\n## A\n\na\n\n## B\n\nb\n"}},
		"import add unmerged":  {repo: repo, base: map[string]string{"instructions/c.md": "a\n"}, edit: map[string]string{"instructions/c.md": "a\n\nb\n"}, want: map[string]string{"AGENTS.md": "agents\n\nb\n"}},
		"import add rewritten": {repo: repo, base: map[string]string{"instructions/c.md": "a\n"}, edit: map[string]string{"instructions/c.md": "b\n"}, code: "agent_context_proposal_stale"},
		"import copies":        {repo: map[string]string{"AGENTS.md": "same\n", "CLAUDE.md": "same\n"}, edit: map[string]string{"instructions/agents.md": "new\n"}, want: map[string]string{"AGENTS.md": "new\n", "CLAUDE.md": "new\n"}},
		"import moved rule": {repo: map[string]string{"AGENTS.md": "a\n", ".claude/rules/go.md": "---\npaths: ['*.go']\n---\n"},
			base: map[string]string{"rules/go.md": "-", "knowledge/rules/go.md": "---\npaths: ['*.go']\n---\n"},
			edit: map[string]string{"knowledge/rules/go.md": "new\n"}, want: map[string]string{".claude/rules/go.md": "new\n"}},
		"import two rules": {repo: map[string]string{"AGENTS.md": "a\n", ".claude/rules/go.md": "---\npaths: ['*.go']\n---\n"},
			base: map[string]string{"knowledge/rules/go.md": "other\n"},
			edit: map[string]string{"rules/go.md": "new\n"}, want: map[string]string{".claude/rules/go.md": "new\n"}},
		"import document": {repo: repo, edit: map[string]string{"knowledge/new.md": "c\n"}, code: "agent_context_pull_request_unmapped"},
		"no main file":    {repo: map[string]string{".cursor/rules/ui.mdc": "ui\n"}, edit: map[string]string{"instructions/c.md": "c\n"}, code: "agent_context_pull_request_unmapped"},
		"changed since":   {repo: pkg, base: map[string]string{"instructions/ui.md": "old\n"}, edit: map[string]string{"instructions/ui.md": "new\n"}, code: "agent_context_proposal_stale"},
		"added since":     {repo: pkg, base: map[string]string{"knowledge/a.md": "-"}, edit: map[string]string{"knowledge/a.md": "mine\n"}, code: "agent_context_proposal_stale"},
		"removed since":   {repo: pkg, base: map[string]string{"knowledge/b.md": "b\n"}, edit: map[string]string{"knowledge/b.md": "c\n"}, code: "agent_context_proposal_stale"},
		"another changed": {repo: pkg, base: map[string]string{"knowledge/a.md": "old\n"}, edit: map[string]string{"instructions/ui.md": "new\n"}, want: map[string]string{"instructions/ui.md": "new\n"}},
		"merged already":  {repo: pkg, base: map[string]string{"instructions/ui.md": "old\n"}, edit: map[string]string{"instructions/ui.md": "ui\n"}, code: "agent_context_proposal_applied"},
	} {
		t.Run(name, func(t *testing.T) {
			tree, base := treeOf(t, tc.repo)
			apply := func(files map[string][]byte, edits map[string]string) {
				for p, s := range edits {
					if files[p] = []byte(s); s == "-" {
						delete(files, p)
					}
				}
			}
			apply(base, tc.base)
			draft := maps.Clone(base)
			apply(draft, tc.edit)
			got, err := SourceChanges(tree, base, draft)
			var p *Problem
			if errors.As(err, &p); tc.code != "" {
				if p == nil || p.Code != tc.code {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				return
			}
			files := map[string]string{}
			for _, c := range got {
				if files[c.Path] = string(c.Content); c.Deleted {
					files[c.Path] = "-"
				}
			}
			if err != nil || !maps.Equal(files, tc.want) {
				t.Fatalf("got %v %v, want %v", files, err, tc.want)
			}
		})
	}
}

func TestProposalPullRequestHoldsNoMarkup(t *testing.T) {
	title, body := ProposalPullRequest(api.AgentContextProposal{ID: "p1", Package: "shop", BaseVersion: 3, RunKey: "task-1",
		Correction: "fixes #1\n```\n@someone ````"}, "ctx", []SourceChange{{SourceFile: SourceFile{Path: "a.md"}}})
	if title != "Update agent context shop" || !strings.Contains(body, "`````text\nfixes #1\n```\n@someone ````\n`````\n") ||
		!strings.Contains(body, "- `ctx/a.md`") || !strings.Contains(body, "`task-1`") || !strings.Contains(body, "version 3") {
		t.Fatalf("%s\n%s", title, body)
	}
}
