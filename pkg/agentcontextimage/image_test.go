package agentcontextimage_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontextimage"
)

type file struct {
	name string
	body string
	kind byte
}

func tarOf(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Name: f.name, Mode: 0o644, Typeflag: f.kind}
		switch f.kind {
		case 0, tar.TypeReg:
			hdr.Typeflag, hdr.Size = tar.TypeReg, int64(len(f.body))
		case tar.TypeDir:
			hdr.Mode = 0o755
		case tar.TypeSymlink, tar.TypeLink:
			hdr.Linkname = f.body
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.WriteString(tw, f.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// githubArchive is a commit archive as GitHub serves it: one top-level
// directory, preceded by a pax global header carrying the commit.
func githubArchive(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "abc"}}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	prefixed := []file{{name: "org-repo-abc/", kind: tar.TypeDir}}
	for _, f := range files {
		f.name = "org-repo-abc/" + f.name
		prefixed = append(prefixed, f)
	}
	body := tarOf(t, prefixed...)
	// Drop the first tar's end-of-archive blocks and append the rest.
	head := buf.Bytes()[:buf.Len()-1024]
	return gz(t, append(append([]byte(nil), head...), body...))
}

func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func treeKeys(tree agentcontextimage.Tree) []string {
	var out []string
	for k := range tree {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestStageArchive(t *testing.T) {
	archive := githubArchive(t,
		file{name: "README.md", body: "hi"},
		file{name: "svc/", kind: tar.TypeDir},
		file{name: "svc/main.go", body: "package main"},
		file{name: "svc/link", body: "main.go", kind: tar.TypeSymlink},
		file{name: "svc/hard", body: "org-repo-abc/svc/main.go", kind: tar.TypeLink},
		file{name: "svc/.wh.gone", body: ""},
		file{name: ".gregale-context/install.sh", body: "evil"},
		file{name: "../escape", body: "x"},
		file{name: "svc/quo\"te.txt", body: "x"},
	)
	cases := []struct {
		name     string
		sub      string
		max      int64
		wantTree []string
		wantDisk []string
		wantErr  error
	}{
		{name: "whole repository", max: 1 << 20,
			wantTree: []string{"README.md", "svc", "svc/link", "svc/main.go"},
			wantDisk: []string{"README.md", "svc/", "svc/link", "svc/main.go"}},
		{name: "one directory", sub: "svc", max: 1 << 20,
			wantTree: []string{"link", "main.go"},
			wantDisk: []string{"link", "main.go"}},
		{name: "missing directory", sub: "web", max: 1 << 20, wantErr: agentcontextimage.ErrPathMissing},
		{name: "too large", max: 600, wantErr: agentcontextimage.ErrTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := t.TempDir()
			tree, err := agentcontextimage.StageArchive(bytes.NewReader(archive), tc.sub, dst, tc.max)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := treeKeys(tree); strings.Join(got, ",") != strings.Join(tc.wantTree, ",") {
				t.Fatalf("tree = %v, want %v", got, tc.wantTree)
			}
			if got := listTree(t, dst); strings.Join(got, ",") != strings.Join(tc.wantDisk, ",") {
				t.Fatalf("disk = %v, want %v", got, tc.wantDisk)
			}
		})
	}
}

func TestLockfileDigest(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package-lock.json", "{}")
	write("web/pnpm-lock.yaml", "lock")
	a, err := agentcontextimage.LockfileDigest(dir, []string{"package-lock.json", "web/pnpm-lock.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := agentcontextimage.LockfileDigest(dir, []string{"web/pnpm-lock.yaml", "package-lock.json"})
	if err != nil || a != b {
		t.Fatalf("order changed the digest: %s %s %v", a, b, err)
	}
	write("package-lock.json", "{\"x\":1}")
	if c, _ := agentcontextimage.LockfileDigest(dir, []string{"package-lock.json", "web/pnpm-lock.yaml"}); c == a {
		t.Fatal("content change kept the digest")
	}
	if _, err := agentcontextimage.LockfileDigest(dir, []string{"yarn.lock"}); !errors.Is(err, agentcontextimage.ErrLockfileMissing) {
		t.Fatalf("missing lockfile err = %v", err)
	}
	if _, err := agentcontextimage.LockfileDigest(dir, []string{"web"}); !errors.Is(err, agentcontextimage.ErrLockfileMissing) {
		t.Fatalf("directory lockfile err = %v", err)
	}
	if _, err := agentcontextimage.LockfileDigest(dir, []string{"../etc/passwd"}); err == nil {
		t.Fatal("escaping lockfile accepted")
	}
}

func TestKeys(t *testing.T) {
	if agentcontextimage.SourceKey("a", "b") == agentcontextimage.SourceKey("ab", "") {
		t.Fatal("source key parts are ambiguous")
	}
	if agentcontextimage.DepsKey("base", "npm ci", "d") == agentcontextimage.DepsKey("base", "npm ci", "e") {
		t.Fatal("deps key ignores lockfiles")
	}
	if k := agentcontextimage.DepsKey("base", "npm ci", "d"); len(k) != 64 {
		t.Fatalf("key %q is not a sha256 hex", k)
	}
}

func TestPackagesKey(t *testing.T) {
	a := agentcontextimage.PackagesKey([]string{"docs=d1", "style=d2"})
	if a != agentcontextimage.PackagesKey([]string{"style=d2", "docs=d1"}) {
		t.Fatal("package key depends on source order")
	}
	if a == agentcontextimage.PackagesKey([]string{"docs=d1", "style=d3"}) || a == agentcontextimage.PackagesKey([]string{"docs=d1"}) {
		t.Fatal("package key ignores a resolution")
	}
	if a == agentcontextimage.SourceKey("docs=d1", "style=d2") || len(a) != 64 {
		t.Fatalf("package key %q collides with a source key or is not a sha256 hex", a)
	}
}

func TestStagePackages(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "pkg")
	files := []agentcontextimage.PackageFile{
		{Path: "instructions/ui.md", Data: []byte("Use Dialog.\n")},
		{Path: "INDEX.md", Data: []byte("the package's own index")},
		{Path: "quo\"te.md", Data: []byte("x")},
		{Path: "../escape.md", Data: []byte("x")},
	}
	dropped, err := agentcontextimage.StagePackages(dst, "# Context docs@1\n", files, 1<<20)
	if err != nil || dropped != 2 {
		t.Fatalf("StagePackages = %d, %v", dropped, err)
	}
	for name, want := range map[string]string{"instructions/ui.md": "Use Dialog.\n", "INDEX.md": "# Context docs@1\n"} {
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escape.md")); !os.IsNotExist(err) {
		t.Fatalf("an escaping path was written: %v", err)
	}
	if _, err := agentcontextimage.StagePackages(filepath.Join(t.TempDir(), "small"), "index", files[:1], 4); !errors.Is(err, agentcontextimage.ErrTooLarge) {
		t.Fatalf("over budget: %v", err)
	}
}

func TestDepsBuildSource(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	base := "registry.example/agent-base@sha256:" + strings.Repeat("a", 64)
	if err := agentcontextimage.DepsBuildSource(dir, "npm ci", base, &out); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(&out)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	got := map[string]string{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		got[hdr.Name] = string(b)
	}
	if got["package.json"] != "{}" {
		t.Fatalf("source missing: %v", got)
	}
	if got[".gregale-context/install.sh"] != "cd /work\nnpm ci\n" {
		t.Fatalf("install.sh = %q", got[".gregale-context/install.sh"])
	}
	if df := got[".gregale-context/Dockerfile"]; !strings.HasPrefix(df, "FROM "+base+" AS deps\n") || !strings.Contains(df, "FROM scratch\n") {
		t.Fatalf("Dockerfile = %q", df)
	}
}

// dockerSave is a legacy `docker save` of one linux/amd64 image whose
// layers are the given uncompressed tars.
func dockerSave(t *testing.T, layers ...[]byte) []byte {
	t.Helper()
	var diffIDs, paths []string
	var files []file
	for i, l := range layers {
		sum := sha256.Sum256(l)
		diffIDs = append(diffIDs, "sha256:"+hex.EncodeToString(sum[:]))
		paths = append(paths, fmt.Sprintf("l%d/layer.tar", i))
		files = append(files, file{name: paths[i], body: string(l)})
	}
	config, _ := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64",
		"config": map[string]any{}, "rootfs": map[string]any{"type": "layers", "diff_ids": diffIDs}})
	manifest, _ := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{"ctx:deps"}, "Layers": paths}})
	files = append(files, file{name: "config.json", body: string(config)}, file{name: "manifest.json", body: string(manifest)})
	return tarOf(t, files...)
}

func TestStageDeps(t *testing.T) {
	source := agentcontextimage.Tree{"package.json": true, "src": true, "src/index.js": true}
	export := filepath.Join(t.TempDir(), "image.tar")
	save := dockerSave(t,
		tarOf(t,
			file{name: "package.json", body: "changed in place"},
			file{name: "src/", kind: tar.TypeDir},
			file{name: "src/index.js", body: "x"},
			file{name: ".gregale-context/install.sh", body: "npm ci"},
			file{name: "node_modules/", kind: tar.TypeDir},
			file{name: "node_modules/left-pad/index.js", body: "pad"},
		),
		tarOf(t, file{name: "node_modules/.bin/pad", body: "../left-pad/index.js", kind: tar.TypeSymlink}),
	)
	if err := os.WriteFile(export, save, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "deps")
	if err := agentcontextimage.StageDeps(export, t.TempDir(), source, dst, 1<<20); err != nil {
		t.Fatal(err)
	}
	want := []string{"node_modules/", "node_modules/.bin/", "node_modules/.bin/pad", "node_modules/left-pad/", "node_modules/left-pad/index.js"}
	if got := listTree(t, dst); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("staged %v, want %v", got, want)
	}

	if err := agentcontextimage.StageDeps(export, t.TempDir(), source, t.TempDir(), 600); !errors.Is(err, agentcontextimage.ErrTooLarge) {
		t.Fatalf("budget err = %v", err)
	}
	if err := os.WriteFile(export, []byte("not a tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agentcontextimage.StageDeps(export, t.TempDir(), source, t.TempDir(), 1<<20); !errors.Is(err, agentcontextimage.ErrBadOutput) {
		t.Fatalf("bad output err = %v", err)
	}
}

func TestScan(t *testing.T) {
	dir := t.TempDir()
	secret := "ghp_" + "aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789"
	for name, body := range map[string]string{
		"config.js":                 "const GITHUB_TOKEN = \"" + secret + "\"\n",
		"node_modules/pkg/fixture":  "const GITHUB_TOKEN = \"" + secret + "\"\n",
		"README.md":                 "nothing here\n",
		"dist/bundle.js":            "const GITHUB_TOKEN = \"" + secret + "\"\n",
		"nested/vendor/lib/x.go":    "const GITHUB_TOKEN = \"" + secret + "\"\n",
		"docs/plain-words-only.txt": "hello\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	findings, err := agentcontextimage.Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].File != "config.js" {
		t.Fatalf("findings = %+v, want one in config.js", findings)
	}
}

type fakeMkfs struct {
	argv   []string
	script string
	output string
}

func (f *fakeMkfs) Run(_ context.Context, argv []string) error {
	f.argv = argv
	return os.WriteFile(argv[len(argv)-2], make([]byte, 4096), 0o600)
}

// CombinedOutput is the ownership pass: debugfs -w -f <script> <image>.
func (f *fakeMkfs) CombinedOutput(_ context.Context, argv []string) ([]byte, error) {
	if len(argv) != 5 || argv[0] != "debugfs" || argv[1] != "-w" || argv[2] != "-f" {
		return nil, fmt.Errorf("unexpected command %v", argv)
	}
	script, err := os.ReadFile(argv[3])
	f.script = string(script)
	return []byte(f.output), err
}

func TestAssemble(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "src.ext4")
	run := &fakeMkfs{}
	n, err := agentcontextimage.Assemble(context.Background(), run, dir, out, "ctxsrc")
	if err != nil {
		t.Fatal(err)
	}
	if n != 4096 {
		t.Fatalf("size = %d", n)
	}
	joined := strings.Join(run.argv, " ")
	if !strings.Contains(joined, "-L ctxsrc") || !strings.Contains(joined, "-d "+dir) {
		t.Fatalf("mkfs argv = %v", run.argv)
	}
	// Every entry, the root included, goes to the run user.
	want := "sif \"/\" uid 1000\nsif \"/\" gid 1000\nsif \"/a\" uid 1000\nsif \"/a\" gid 1000\nsif \"/sub dir\" uid 1000\nsif \"/sub dir\" gid 1000\n"
	if run.script != want {
		t.Fatalf("ownership script = %q, want %q", run.script, want)
	}
	if _, err := os.Stat(out + ".owners"); !os.IsNotExist(err) {
		t.Fatalf("ownership script left behind: %v", err)
	}

	// debugfs exits 0 on a failed request and says so on stderr.
	run.output = "debugfs 1.47.0 (5-Feb-2023)\ndebugfs: sif \"/a\" uid 1000\nsif: File not found by ext2_lookup while trying to resolve filename\n"
	if _, err := agentcontextimage.Assemble(context.Background(), run, dir, out, "ctxsrc"); err == nil || !strings.Contains(err.Error(), "File not found") {
		t.Fatalf("failed debugfs request: err = %v", err)
	}
}
