package agentcontext

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
)

func importTree(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for p, body := range files {
		out[p] = &fstest.MapFile{Data: []byte(body)}
	}
	return out
}

func importedPaths(im Import) string {
	var out []string
	for _, f := range im.Bundle.Files {
		out = append(out, f.Path)
	}
	return strings.Join(out, " ")
}

func TestImportRepository(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		opts  ImportOptions
		want  string
		skips []string
	}{
		{name: "root files are pinned, nested ones are not", files: map[string]string{
			"AGENTS.md": "Use tabs.", "GEMINI.md": "Be brief.", "web/AGENTS.md": "Use Dialog.", "README.md": "hi",
		}, want: "instructions/agents.md instructions/gemini.md knowledge/directories/web/agents.md"},
		{name: "a copy of the same file is taken once", files: map[string]string{
			"AGENTS.md": "Use tabs.", "CLAUDE.md": "Use tabs.",
		}, want: "instructions/agents.md", skips: []string{"CLAUDE.md: same content as AGENTS.md"}},
		{name: "a file that only imports another adds nothing", files: map[string]string{
			"AGENTS.md": "Use tabs.", "CLAUDE.md": "@AGENTS.md\n",
		}, want: "instructions/agents.md"},
		{name: "imports come along, code and packages do not", files: map[string]string{
			"CLAUDE.md":     "Read @docs/style.md and `@docs/not.md`.\n```\n@docs/code.md\n```\nUses @types/node. @~/me.md @../up.md @docs/gone.md",
			"docs/style.md": "Style. @more.md", "docs/more.md": "More.", "docs/not.md": "no", "docs/code.md": "no",
		}, want: "instructions/claude.md instructions/imported/docs/more.md instructions/imported/docs/style.md",
			skips: []string{"~/me.md: CLAUDE.md imports it from outside the repository", "../up.md: CLAUDE.md imports it from outside the repository",
				"docs/gone.md: CLAUDE.md imports it, and it does not exist"}},
		{name: "rules follow their own always flag", files: map[string]string{
			".cursor/rules/always.mdc":                "---\nalwaysApply: true\n---\nA",
			".cursor/rules/api/errors.mdc":            "---\ndescription: errors\nglobs: *.ts\nalwaysApply: false\n---\nB",
			".claude/rules/go.md":                     "---\npaths: [\"**/*.go\"]\n---\nC",
			".claude/rules/all.md":                    "D",
			".github/instructions/py.instructions.md": "---\napplyTo: \"**\"\n---\nE",
		}, want: "instructions/rules/all.md instructions/rules/always.md instructions/rules/py.md rules/api/errors.md rules/go.md"},
		{name: "files that import each other end", files: map[string]string{
			"CLAUDE.md": "R @a.md", "a.md": "A @b.md @a.md", "b.md": "B @a.md @CLAUDE.md",
		}, want: "instructions/claude.md instructions/imported/a.md instructions/imported/b.md"},
		{name: "an imported file is pinned though it is also a nested one", files: map[string]string{
			"CLAUDE.md": "R @web/AGENTS.md", "web/AGENTS.md": "Web.",
		}, want: "instructions/claude.md instructions/imported/web/AGENTS.md"},
		{name: "rules below the root are never pinned", files: map[string]string{
			"web/.cursor/rules/ui.mdc": "---\nalwaysApply: true\n---\nWeb.", "api/.claude/rules/go.md": "---\npaths: ['src/**']\n---\nApi.",
			".claude/rules/ts.md":                     "---\npaths:\n  - **/*.ts\n---\nTS.",
			"services/billing/.claude/rules/style.md": "Billing only.", ".claude/rules/style.md": "All.",
		}, want: "instructions/rules/style.md knowledge/rules/api/go.md knowledge/rules/services/billing/style.md knowledge/rules/web/ui.md rules/ts.md"},
		{name: "two skills with one name do not mix", files: map[string]string{
			"a/.claude/skills/deploy/SKILL.md": "A", "a/.claude/skills/deploy/run.sh": "a",
			"b/.claude/skills/deploy/SKILL.md": "B", "b/.claude/skills/deploy/only-b.sh": "b",
		}, want: "skills/deploy/SKILL.md skills/deploy/run.sh",
			skips: []string{"b/.claude/skills/deploy: a/.claude/skills/deploy is another skill named deploy"}},
		{name: "skills keep their layout", files: map[string]string{
			".claude/skills/pdf/SKILL.md": "---\nname: pdf\ndescription: d\n---\nx", ".claude/skills/pdf/scripts/build/run.py": "print()",
			".agents/skills/pdf/SKILL.md": "---\nname: pdf\ndescription: d\n---\nx", "skills/notes/readme.md": "not a skill",
			".claude/skills/pdf/logo.png": "\x89PNG\x00",
		}, want: "skills/pdf/SKILL.md skills/pdf/scripts/build/run.py",
			skips: []string{".claude/skills/pdf/SKILL.md: same content as .agents/skills/pdf/SKILL.md", ".claude/skills/pdf/logo.png: it is not UTF-8 text"}},
		{name: "private and generated directories are left alone", files: map[string]string{
			"AGENTS.md": "x", ".claude/worktrees/a/AGENTS.md": "no", ".git/AGENTS.md": "no", "node_modules/p/AGENTS.md": "no",
			"CLAUDE.local.md": "mine", "ctx/context.yaml": "name: ctx", "ctx/AGENTS.md": "no", "old/AGENTS.md": "no",
		}, opts: ImportOptions{Skip: []string{"old"}}, want: "instructions/agents.md"},
		{name: "Claude Code's project file is pinned with its imports", files: map[string]string{
			".claude/CLAUDE.md": "Rules. @../docs/a.json @style.md", ".claude/style.md": "Style.", "docs/a.json": "{}",
		}, want: "instructions/claude-project.md instructions/imported/claude/style.md instructions/imported/docs/a.json"},
		{name: "no file lands on a path that a push leaves out", files: map[string]string{
			"CLAUDE.md": "R @.github/style.md", ".github/style.md": "S", "web/.claude/CLAUDE.md": "W", ".claude/rules/.x.md": "X",
			".claude/skills/pdf/SKILL.md": "P", ".claude/skills/pdf/.env.example": "A=1",
		}, want: "instructions/claude.md instructions/imported/github/style.md instructions/rules/x.md knowledge/directories/web/claude/claude.md skills/pdf/SKILL.md",
			skips: []string{".claude/skills/pdf/.env.example: packages hold no hidden files"}},
		{name: "docs are knowledge", files: map[string]string{
			"docs/api.md": "API", "docs/logo.svg": "<svg/>", "docs/.draft/x.md": "no", "NOTES.txt": "n",
		}, opts: ImportOptions{Docs: []string{"./docs", "NOTES.txt"}}, want: "knowledge/NOTES.txt knowledge/docs/api.md"},
		{name: "docs leave out installed packages", files: map[string]string{
			"docs/api.md": "API", "docs/build/linux.md": "L", "docs/node_modules/p/README.md": "no", "docs/site/vendor/x/LICENSE.txt": "no",
		}, opts: ImportOptions{Docs: []string{"docs"}}, want: "knowledge/docs/api.md knowledge/docs/build/linux.md",
			skips: []string{"docs/node_modules: it holds installed packages", "docs/site/vendor: it holds installed packages"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Name = "shop"
			im, err := ImportRepository(importTree(tc.files), tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := importedPaths(im); got != tc.want {
				t.Errorf("files\n got %s\nwant %s", got, tc.want)
			}
			var skips []string
			for _, s := range im.Skipped {
				skips = append(skips, s.Source+": "+s.Reason)
			}
			if strings.Join(skips, "\n") != strings.Join(tc.skips, "\n") {
				t.Errorf("skipped\n got %q\nwant %q", skips, tc.skips)
			}
		})
	}
}

// An import that fans out is cut off, and one that is cut off still ends.
func TestImportFollowsABoundedNumberOfFiles(t *testing.T) {
	files, root := map[string]string{}, strings.Builder{}
	for i := range api.AgentContextImportRefsMax + 5 {
		fmt.Fprintf(&root, "@n%d.json x\n", i)
	}
	files["CLAUDE.md"] = root.String()
	im, err := ImportRepository(importTree(files), ImportOptions{Name: "shop"})
	if err != nil || len(im.Reads) != api.AgentContextImportRefsMax || len(im.Skipped) != 1 {
		t.Fatalf("%d reads, skipped %v, %v", len(im.Reads), im.Skipped, err)
	}
}

func TestImportRepositoryRefusals(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		opts  ImportOptions
		code  string
	}{
		{"nothing to import", map[string]string{"README.md": "x"}, ImportOptions{Name: "shop"}, "agent_context_nothing_to_import"},
		{"a bad name", map[string]string{"AGENTS.md": "x"}, ImportOptions{Name: "My Shop"}, "agent_context_invalid_name"},
		{"docs outside", map[string]string{"AGENTS.md": "x"}, ImportOptions{Name: "shop", Docs: []string{"../x"}}, "agent_context_invalid_path"},
		{"docs missing", map[string]string{"AGENTS.md": "x"}, ImportOptions{Name: "shop", Docs: []string{"docs"}}, "agent_context_invalid_path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ImportRepository(importTree(tc.files), tc.opts)
			var p *Problem
			if !errors.As(err, &p) || p.Code != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestImportCountsPinnedText(t *testing.T) {
	im, err := ImportRepository(importTree(map[string]string{"AGENTS.md": "12345678", "web/AGENTS.md": "1234"}), ImportOptions{Name: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	if im.PinnedTokens != 2 || im.PinnedBytes != 8 {
		t.Fatalf("pinned = %d tokens, %d bytes", im.PinnedTokens, im.PinnedBytes)
	}
}

func TestPackageName(t *testing.T) {
	for in, want := range map[string]string{"My Shop_v2": "my-shop-v2", ".dot": "dot", "___": "", strings.Repeat("a", 70): strings.Repeat("a", 63), "é1": "1"} {
		if got := PackageName(in); got != want {
			t.Errorf("PackageName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestManifestYAMLRoundTrips(t *testing.T) {
	raw, err := ManifestYAML(Manifest{Name: "shop", Description: "a: b"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseManifest("shop", raw)
	if err != nil || m.Description != "a: b" {
		t.Fatalf("m = %+v, err = %v", m, err)
	}
}
