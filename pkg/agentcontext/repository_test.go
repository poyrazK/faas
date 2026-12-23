package agentcontext

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReadTree(t *testing.T) {
	pkg := importTree(map[string]string{"context.yaml": "name: shop\npinned: [rules.md]\n", "rules.md": "Rule.", "k/a.md": "A", ".hidden/x.md": "no", "k/.env": "S=1"})
	tree, err := ReadTree("shop", pkg)
	if err != nil || tree.Kind != TreePackage || importedPaths(Import{Bundle: tree.Bundle}) != "k/a.md rules.md" || tree.Bundle.Manifest.Pinned[0] != "rules.md" {
		t.Fatalf("package tree: %+v %v", tree, err)
	}
	tree, err = ReadTree("shop", importTree(map[string]string{"AGENTS.md": "x @package.json @gone.yaml", "package.json": "{}"}))
	if err != nil || tree.Kind != TreeImport || importedPaths(Import{Bundle: tree.Bundle}) != "instructions/agents.md instructions/imported/package.json" ||
		strings.Join(tree.Reads, " ") != "package.json gone.yaml" {
		t.Fatalf("import tree: %+v %v", tree, err)
	}
	for want, files := range map[string]map[string]string{
		"agent_context_invalid_manifest":  {"context.yaml": "name: other\n", "a.md": "A"},
		"agent_context_binary_file":       {"context.yaml": "", "a.png": "\x00"},
		"agent_context_empty":             {"context.yaml": "name: shop\n"},
		"agent_context_nothing_to_import": {"README.md": "x"},
	} {
		_, err := ReadTree("shop", importTree(files))
		var p *Problem
		if !errors.As(err, &p) || p.Code != want {
			t.Errorf("err = %v, want %s", err, want)
		}
	}
}

func TestNormalizeGitSource(t *testing.T) {
	got, err := NormalizeGitSource(api.PutAgentContextGitSourceRequest{Repository: " acme/shop ", Path: "/agent-context/"})
	if err != nil || got.Branch != "main" || got.Path != "agent-context" || got.Repository != "acme/shop" {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, bad := range []api.PutAgentContextGitSourceRequest{
		{Repository: "acme"}, {Repository: "acme/shop", Branch: "a..b"}, {Repository: "acme/shop", Path: "../x"}, {Repository: "acme/shop", InstallationID: -1},
	} {
		if _, err := NormalizeGitSource(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestTreeTouched(t *testing.T) {
	cases := []struct {
		dir, kind, path string
		want            bool
	}{
		{"ctx", TreePackage, "ctx/a.json", true}, {"ctx", TreePackage, "ctxs/a.md", false}, {"ctx", "", "src/a.go", false},
		{"", TreeImport, "src/a.go", false}, {"", TreeImport, "web/AGENTS.md", true}, {"", TreeImport, "docs/a.md", false}, {"", TreeImport, "package.json", true}, {"", TreeImport, "sub/context.yaml", true},
		{"", TreeImport, "node_modules/p/README.md", false}, {"", TreeImport, "context.yaml", true},
		{"", TreePackage, "src/a.go", true}, {"", "", "src/a.go", true},
	}
	for _, tc := range cases {
		if got := TreeTouched(tc.dir, tc.kind, []string{"package.json"}, tc.path); got != tc.want {
			t.Errorf("TreeTouched(%q, %q, %q) = %v", tc.dir, tc.kind, tc.path, got)
		}
	}
}

func TestPullRequestComment(t *testing.T) {
	read := func(files map[string]string) Bundle {
		tree, err := ReadTree("shop", importTree(files))
		if err != nil {
			t.Fatal(err)
		}
		return tree.Bundle
	}
	before := read(map[string]string{"context.yaml": "", "instructions/a.md": "12345678", "k/gone.md": "1234", "k/same.md": "s"})
	after := read(map[string]string{"context.yaml": "description: d\n", "instructions/a.md": "1234567890123456", "k/`@evil`|x.md": "1234", "k/same.md": "s"})
	c := CompareBundles(before, after)
	if len(c.Files) != 3 || !c.ManifestChanged || c.PinnedBefore != 2 || c.PinnedAfter != 4 {
		t.Fatalf("change = %+v", c)
	}
	body := PullRequestComment("shop", "ctx", false, c, []string{"k.md:1 may hold a secret"})
	for _, want := range []string{"| In every injected call | ~2 | ~4 | +2 |", "| `instructions/a.md` | changed, always read | +2 |",
		"| `k/gone.md` | removed | -1 |", "| `k/'@evil'¦x.md` | added | +1 |", "stores a draft version", "may hold a secret"} {
		if !strings.Contains(body, want) {
			t.Errorf("comment misses %q:\n%s", want, body)
		}
	}
	if body := PullRequestComment("shop", "", true, CompareBundles(before, before), nil); !strings.Contains(body, "no longer changes") {
		t.Errorf("unchanged comment: %s", body)
	}
	if c := CompareBundles(Bundle{}, after); c.ManifestChanged || len(c.Files) != 3 || c.PinnedBefore != 0 {
		t.Errorf("against nothing: %+v", c)
	}
}
