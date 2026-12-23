package agentcontext_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

type entry struct {
	name string
	body string
	kind byte
}

func archive(t *testing.T, gz bool, entries ...entry) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	var w = &buf
	var zw *gzip.Writer
	tw := tar.NewWriter(w)
	if gz {
		zw = gzip.NewWriter(w)
		tw = tar.NewWriter(zw)
	}
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: kind, Mode: 0o644, Size: int64(len(e.body))}
		if kind == tar.TypeSymlink {
			h.Size, h.Linkname = 0, "/etc/passwd"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if kind == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

func code(err error) string {
	var p *agentcontext.Problem
	if errors.As(err, &p) {
		return p.Code
	}
	if err == nil {
		return ""
	}
	return "untyped: " + err.Error()
}

func TestReadArchiveChecksFilesAndManifest(t *testing.T) {
	manifest := "name: frontend\ndescription: Frontend conventions\nrequires: [engineering@3, design@live]\nbudget_tokens: 8000\n"
	skill := "---\nname: react-review\ndescription: How we review React changes\n---\n# Ignored heading\nbody\n"
	for _, gz := range []bool{false, true} {
		b, err := agentcontext.ReadArchive("frontend", archive(t, gz,
			entry{name: "./context.yaml", body: manifest},
			entry{name: "instructions/", kind: tar.TypeDir},
			entry{name: "instructions/rules.md", body: "# Rules\nUse the Dialog component.\n"},
			entry{name: "skills/react-review/SKILL.md", body: skill},
		))
		if err != nil {
			t.Fatalf("gz=%v: %v", gz, err)
		}
		if len(b.Files) != 2 || b.Files[0].Path != "instructions/rules.md" || b.Files[0].Title != "Rules" {
			t.Fatalf("files = %+v", b.Files)
		}
		if b.Files[1].Title != "react-review" || b.Files[1].Description != "How we review React changes" {
			t.Fatalf("skill front matter = %+v", b.Files[1])
		}
		if b.Manifest.BudgetTokens != 8000 || len(b.Manifest.Requires) != 2 || len(b.Digest) != 64 {
			t.Fatalf("bundle = %+v", b)
		}
		if got := agentcontext.PinnedGlobs(b.Manifest); len(got) != 1 || got[0] != "instructions/**" {
			t.Fatalf("default pinned = %v", got)
		}
	}
	// Identical content, different archive order and compression: same digest.
	a, _ := agentcontext.ReadArchive("p", archive(t, false, entry{name: "a.md", body: "a"}, entry{name: "b.md", body: "b"}))
	c, _ := agentcontext.ReadArchive("p", archive(t, true, entry{name: "b.md", body: "b"}, entry{name: "a.md", body: "a"}))
	if a.Digest == "" || a.Digest != c.Digest {
		t.Fatalf("digests differ: %s %s", a.Digest, c.Digest)
	}

	refusals := []struct {
		name    string
		pkg     string
		entries []entry
		want    string
	}{
		{"bad name", "Bad_Name", []entry{{name: "a.md", body: "a"}}, "agent_context_invalid_name"},
		{"symlink", "p", []entry{{name: "a.md", kind: tar.TypeSymlink}}, "agent_context_invalid_path"},
		{"dotdot", "p", []entry{{name: "../a.md", body: "a"}}, "agent_context_invalid_path"},
		{"absolute", "p", []entry{{name: "/a.md", body: "a"}}, "agent_context_invalid_path"},
		{"unclean", "p", []entry{{name: "a//b.md", body: "a"}}, "agent_context_invalid_path"},
		{"duplicate", "p", []entry{{name: "a.md", body: "a"}, {name: "./a.md", body: "b"}}, "agent_context_invalid_path"},
		{"binary", "p", []entry{{name: "a.bin", body: "a\x00b"}}, "agent_context_binary_file"},
		{"not utf8", "p", []entry{{name: "a.txt", body: "\xff\xfe"}}, "agent_context_binary_file"},
		{"empty", "p", []entry{{name: "context.yaml", body: "name: p\n"}}, "agent_context_empty"},
		{"name mismatch", "p", []entry{{name: "context.yaml", body: "name: q\n"}, {name: "a.md", body: "a"}}, "agent_context_invalid_manifest"},
		{"unknown field", "p", []entry{{name: "context.yaml", body: "nme: p\n"}, {name: "a.md", body: "a"}}, "agent_context_invalid_manifest"},
		{"bad ref", "p", []entry{{name: "context.yaml", body: "requires: [q]\n"}, {name: "a.md", body: "a"}}, "agent_context_invalid_manifest"},
		{"self", "p", []entry{{name: "context.yaml", body: "requires: [p@1]\n"}, {name: "a.md", body: "a"}}, "agent_context_cycle"},
		{"bad glob", "p", []entry{{name: "context.yaml", body: "pinned: [../x]\n"}, {name: "a.md", body: "a"}}, "agent_context_invalid_manifest"},
		{"secret", "p", []entry{{name: "a.md", body: "key: AKIAIOSFODNN7EXAMPLQ\nSTRIPE_SECRET_KEY=sk_live_" + strings.Repeat("a1B2c3D4", 4) + "\n"}}, "agent_context_secret_found"},
	}
	for _, tc := range refusals {
		_, err := agentcontext.ReadArchive(tc.pkg, archive(t, false, tc.entries...))
		if got := code(err); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReadArchiveBounds(t *testing.T) {
	var many []entry
	for i := 0; i <= api.AgentContextFilesMax; i++ {
		many = append(many, entry{name: "k/" + strings.Repeat("x", 3) + string(rune('a'+i%26)) + "/" + itoa(i) + ".md", body: "x"})
	}
	if _, err := agentcontext.ReadArchive("p", archive(t, false, many...)); code(err) != "agent_context_too_large" {
		t.Fatalf("too many files: %v", err)
	}
	big := strings.Repeat("a", api.AgentContextVersionBytesMax/2+1)
	if _, err := agentcontext.ReadArchive("p", archive(t, true, entry{name: "a.md", body: big}, entry{name: "b.md", body: big})); code(err) != "agent_context_too_large" {
		t.Fatalf("too many bytes: %v", err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

type store map[string]agentcontext.VersionInfo // "name@N" and "name@live"

func (s store) add(v agentcontext.VersionInfo, live bool) {
	s[v.Name+"@"+itoa(v.Version)] = v
	if live {
		s[v.Name+"@live"] = v
	}
}

func (s store) lookup(r agentcontext.Ref) (agentcontext.VersionInfo, error) {
	key := r.Name + "@live"
	if r.Version != 0 {
		key = r.Name + "@" + itoa(r.Version)
	}
	v, ok := s[key]
	if !ok {
		return v, agentcontext.ErrNotFound
	}
	return v, nil
}

func ver(name string, n int, m agentcontext.Manifest, paths ...string) agentcontext.VersionInfo {
	var files []agentcontext.FileInfo
	for _, p := range paths {
		files = append(files, agentcontext.FileInfo{Path: p, SHA256: name + p, Size: 4, Tokens: 1})
	}
	m.Name = name
	return agentcontext.VersionInfo{Name: name, Version: n, Manifest: m, Files: files}
}

func TestResolve(t *testing.T) {
	s := store{}
	s.add(ver("base", 1, agentcontext.Manifest{}, "instructions/base.md", "knowledge/go.md"), false)
	s.add(ver("base", 2, agentcontext.Manifest{}, "instructions/base.md", "knowledge/go.md", "knowledge/pg.md"), true)
	s.add(ver("design", 4, agentcontext.Manifest{Requires: []string{"base@live"}, Pinned: []string{"tokens/*.md"}}, "tokens/color.md", "knowledge/ui.md"), true)
	root := ver("frontend", 7, agentcontext.Manifest{Requires: []string{"design@4", "base@2"}, Overrides: []string{"knowledge/go.md"}},
		"instructions/frontend.md", "knowledge/go.md")

	res, err := agentcontext.Resolve(root, s.lookup)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range res.Packages {
		order = append(order, p.Name+"@"+itoa(p.Version))
	}
	if got := strings.Join(order, " "); got != "base@2 design@4 frontend@7" {
		t.Fatalf("order = %s", got)
	}
	byPath := map[string]agentcontext.ResolvedFile{}
	for _, f := range res.Files {
		byPath[f.Path] = f
	}
	if len(res.Files) != 6 || byPath["knowledge/go.md"].Package != "frontend" {
		t.Fatalf("files = %+v", res.Files)
	}
	if !byPath["instructions/base.md"].Pinned || !byPath["tokens/color.md"].Pinned || byPath["knowledge/ui.md"].Pinned {
		t.Fatalf("pinned flags wrong: %+v", byPath)
	}
	again, _ := agentcontext.Resolve(root, s.lookup)
	if again.Digest != res.Digest {
		t.Fatal("resolution digest is not stable")
	}

	s.add(ver("team", 1, agentcontext.Manifest{}, "knowledge/go.md"), true)
	cases := []struct {
		name string
		root agentcontext.VersionInfo
		want string
	}{
		{"conflict without override", ver("x", 1, agentcontext.Manifest{Requires: []string{"base@2"}}, "knowledge/go.md"), "agent_context_path_conflict"},
		// An override with no file of the root's own at the path.
		{"override without a file", ver("x", 1, agentcontext.Manifest{Requires: []string{"base@2", "team@1"}, Overrides: []string{"knowledge/go.md"}}, "a.md"),
			"agent_context_path_conflict"},
		{"version diamond", ver("x", 1, agentcontext.Manifest{Requires: []string{"design@4", "base@1"}}, "a.md"), "agent_context_version_conflict"},
		{"missing", ver("x", 1, agentcontext.Manifest{Requires: []string{"nope@live"}}, "a.md"), "agent_context_dependency_not_found"},
	}
	for _, tc := range cases {
		if _, err := agentcontext.Resolve(tc.root, s.lookup); code(err) != tc.want {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.want)
		}
	}

	// A cycle through dependencies.
	s.add(ver("c1", 1, agentcontext.Manifest{Requires: []string{"c2@1"}}, "1.md"), true)
	s.add(ver("c2", 1, agentcontext.Manifest{Requires: []string{"c1@1"}}, "2.md"), true)
	if _, err := agentcontext.Resolve(s["c1@1"], s.lookup); code(err) != "agent_context_cycle" {
		t.Fatalf("cycle: %v", err)
	}
	// Depth past the bound.
	for i := 0; i <= api.AgentContextResolutionDepthMax+1; i++ {
		m := agentcontext.Manifest{}
		if i > 0 {
			m.Requires = []string{"d" + itoa(i-1) + "@1"}
		}
		s.add(ver("d"+itoa(i), 1, m, "d"+itoa(i)+".md"), true)
	}
	if _, err := agentcontext.Resolve(s["d"+itoa(api.AgentContextResolutionDepthMax+1)+"@1"], s.lookup); code(err) != "agent_context_too_deep" {
		t.Fatalf("depth: %v", err)
	}
}

func TestMatchAny(t *testing.T) {
	cases := []struct {
		glob, path string
		want       bool
	}{
		{"instructions/**", "instructions/a.md", true},
		{"instructions/**", "instructions/x/y/a.md", true},
		{"instructions/**", "instructions", true},
		{"instructions/**", "knowledge/a.md", false},
		{"**/SKILL.md", "skills/x/SKILL.md", true},
		{"**/SKILL.md", "SKILL.md", true},
		{"tokens/*.md", "tokens/a.md", true},
		{"tokens/*.md", "tokens/x/a.md", false},
		{"a.md", "a.md", true},
		{"a/**/b/**/c.md", "a/x/b/y/z/c.md", true},
		{"a/**/b/**/c.md", "a/b/c.md", true},
		{"a/**/b/**/c.md", "a/x/c.md", false},
		{"**/**", "", true},
		{"**", "x/y", true},
	}
	for _, tc := range cases {
		if got := agentcontext.MatchAny([]string{tc.glob}, tc.path); got != tc.want {
			t.Errorf("%s ~ %s = %v", tc.glob, tc.path, got)
		}
	}

	// A manifest full of "**" against a deep path that does not match must
	// not backtrack exponentially (it took ~1e13 steps before).
	glob := strings.Repeat("**/", 40) + "zz"
	deep := strings.Repeat("a/", 60) + "a.md"
	done := make(chan bool, 1)
	go func() { done <- agentcontext.MatchAny([]string{glob}, deep) }()
	select {
	case got := <-done:
		if got {
			t.Fatal("a glob ending in zz matched a path without it")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MatchAny backtracks on repeated ** segments")
	}
}

func TestSearchAndIndex(t *testing.T) {
	docs := []agentcontext.Doc{
		{Path: "knowledge/modal.md", Text: []byte("# Modals\nAlways use the Dialog component.\nNever build a custom modal.\n")},
		{Path: "knowledge/nav.md", Text: []byte("Mobile navigation uses a drawer.\nThe dialog is for confirmation.\n")},
	}
	hits, err := agentcontext.Search("dialog MODAL", docs, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 4 || hits[0].Path != "knowledge/modal.md" {
		t.Fatalf("hits = %+v", hits)
	}
	if _, err := agentcontext.Search("   ", docs, 10); code(err) != "agent_context_invalid_query" {
		t.Fatalf("empty query: %v", err)
	}
	if hits, _ := agentcontext.Search("modal", docs, 1); len(hits) != 1 {
		t.Fatalf("limit not applied: %d", len(hits))
	}

	res := agentcontext.Resolution{
		Root:     agentcontext.ResolvedPackage{Name: "frontend", Version: 7},
		Packages: []agentcontext.ResolvedPackage{{Name: "base", Version: 2}, {Name: "frontend", Version: 7}},
		Files: []agentcontext.ResolvedFile{
			{AgentContextFile: agentcontext.FileInfo{Path: "context-notes.md", Tokens: 3}, Package: "frontend", Version: 7},
			{AgentContextFile: agentcontext.FileInfo{Path: "instructions/a.md", Tokens: 10, Title: "Rules"}, Package: "base", Version: 2, Pinned: true},
		},
	}
	idx := agentcontext.RenderIndex(res)
	for _, want := range []string{"# Context frontend@7", "2 files, about 13 tokens (10 pinned)", "base@2 frontend@7", "## instructions", "`instructions/a.md` · ~10 tokens · base@2 · pinned · Rules", "## ."} {
		if !strings.Contains(idx, want) {
			t.Errorf("index lacks %q:\n%s", want, idx)
		}
	}
}
