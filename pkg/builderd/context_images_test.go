package builderd_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/storage"
)

type ctxFile struct{ name, body string }

func ctxTar(t *testing.T, files ...ctxFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Name: f.name, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(f.body))}
		if strings.HasSuffix(f.name, "/") {
			hdr = &tar.Header{Name: f.name, Mode: 0o755, Typeflag: tar.TypeDir}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeContextStore holds one claimable version and records the outcome.
type fakeContextStore struct {
	mu       sync.Mutex
	claim    *agentcontexts.ImageClaim
	images   map[string]agentcontexts.Image
	finished *[3]agentcontexts.Image
	failed   string
	packages map[string]map[string]string
}

// PackageFiles serves packages as name@version → path → text.
func (s *fakeContextStore) PackageFiles(_ context.Context, _, name string, version int) (agentcontext.Resolution, map[string][]byte, error) {
	files, ok := s.packages[fmt.Sprintf("%s@%d", name, version)]
	if !ok {
		return agentcontext.Resolution{}, nil, agentcontexts.ErrNotFound
	}
	res := agentcontext.Resolution{Root: agentcontext.ResolvedPackage{Name: name, Version: version},
		Packages: []agentcontext.ResolvedPackage{{Name: name, Version: version}}, Digest: fmt.Sprintf("digest-%s-%d", name, version)}
	bodies := map[string][]byte{}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		sum := sha256.Sum256([]byte(files[p]))
		sha := hex.EncodeToString(sum[:])
		bodies[sha] = []byte(files[p])
		res.Files = append(res.Files, agentcontext.ResolvedFile{AgentContextFile: api.AgentContextFile{Path: p, SHA256: sha, Size: len(files[p])}, Package: name, Version: version})
	}
	return res, bodies, nil
}

func (s *fakeContextStore) ClaimImageBuild(context.Context, string) (agentcontexts.ImageClaim, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claim == nil {
		return agentcontexts.ImageClaim{}, false, nil
	}
	c := *s.claim
	s.claim = nil
	return c, true, nil
}
func (s *fakeContextStore) ExtendImageBuild(context.Context, agentcontexts.ImageClaim, string) error {
	return nil
}
func (s *fakeContextStore) FinishImageBuild(_ context.Context, _ agentcontexts.ImageClaim, _ string, src, deps, pkg agentcontexts.Image) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = &[3]agentcontexts.Image{src, deps, pkg}
	return nil
}
func (s *fakeContextStore) FailImageBuild(_ context.Context, _ agentcontexts.ImageClaim, _, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = code
	return nil
}
func (s *fakeContextStore) ContextImage(_ context.Context, acct, kind, key string) (agentcontexts.Image, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img, ok := s.images[acct+"/"+kind+"/"+key]
	return img, ok, nil
}
func (s *fakeContextStore) RecordContextImage(_ context.Context, acct, kind, key string, img agentcontexts.Image) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.images[acct+"/"+kind+"/"+key] = img
	return nil
}

// fakeMkfs writes a placeholder image naming the staged files.
type fakeMkfs struct {
	staged map[string][]string
	owned  int
}

func (f *fakeMkfs) Run(_ context.Context, argv []string) error {
	if argv[0] == "debugfs" {
		f.owned++
		return nil
	}
	var label, dir string
	for i := range argv {
		switch argv[i] {
		case "-L":
			label = argv[i+1]
		case "-d":
			dir = argv[i+1]
		}
	}
	var names []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	f.staged[label] = names
	return os.WriteFile(argv[len(argv)-2], []byte(strings.Join(names, "\n")), 0o600)
}

// depsVM checks the deps build context and exports a docker save whose
// layer holds the source plus node_modules.
type depsVM struct {
	t       *testing.T
	root    string
	spawned int
	exit    int
}

func (v *depsVM) Spawn(_ context.Context, r builderd.VMRequest) (builderd.BuildHandle, error) {
	v.spawned++
	if r.Framework != builderd.FrameworkDocker || r.RAMMB != api.BuildVMRAMMB || r.KeepWarm || r.Plan != "pro" || r.DockerfilePath != ".gregale-context/Dockerfile" || r.TimeoutSec != api.AgentContextBuildTimeoutSec {
		v.t.Fatalf("unsafe build envelope: %+v", r)
	}
	body, err := os.ReadFile(r.SourcePath)
	if err != nil {
		v.t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != r.SourceSHA256 {
		v.t.Fatal("source digest mismatch")
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		v.t.Fatal(err)
	}
	seen := map[string]bool{}
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			v.t.Fatal(err)
		}
		seen[hdr.Name] = true
	}
	if !seen["package-lock.json"] || !seen[".gregale-context/install.sh"] {
		v.t.Fatalf("deps build context %v", seen)
	}
	return builderd.BuildHandle{BuildID: r.BuildID}, nil
}

func (v *depsVM) WaitForCompletion(_ context.Context, h builderd.BuildHandle) (builderd.BuildOutcome, error) {
	dir := filepath.Join(v.root, h.BuildID)
	image := filepath.Join(dir, "build", "out", "image.tar")
	if err := os.MkdirAll(filepath.Dir(image), 0o700); err != nil {
		v.t.Fatal(err)
	}
	layer := ctxTar(v.t, ctxFile{"package-lock.json", "{}"}, ctxFile{"README.md", "hi"},
		ctxFile{".gregale-context/install.sh", "npm ci"}, ctxFile{"node_modules/", ""}, ctxFile{"node_modules/left-pad/index.js", "pad"})
	sum := sha256.Sum256(layer)
	config, _ := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64", "config": map[string]any{},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{"sha256:" + hex.EncodeToString(sum[:])}}})
	manifest, _ := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{"ctx:deps"}, "Layers": []string{"l/layer.tar"}}})
	save := ctxTar(v.t, ctxFile{"l/layer.tar", string(layer)}, ctxFile{"config.json", string(config)}, ctxFile{"manifest.json", string(manifest)})
	if err := os.WriteFile(image, save, 0o600); err != nil {
		v.t.Fatal(err)
	}
	return builderd.BuildOutcome{BuildID: h.BuildID, ExportDir: dir, OCIImage: image, ExitCode: v.exit, LogTail: "npm ERR! boom\n"}, nil
}

func (v *depsVM) Cancel(context.Context, string) error { return nil }

func githubTarGz(t *testing.T, files ...ctxFile) []byte {
	t.Helper()
	prefixed := []ctxFile{{"org-repo-abc/", ""}}
	for _, f := range files {
		prefixed = append(prefixed, ctxFile{"org-repo-abc/" + f.name, f.body})
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(ctxTar(t, prefixed...))
	_ = zw.Close()
	return buf.Bytes()
}

type contextBuildEnv struct {
	b       *builderd.Builderd
	store   *fakeContextStore
	backend storage.StorageBackend
	vm      *depsVM
	mkfs    *fakeMkfs
	claim   agentcontexts.ImageClaim
}

func newContextBuildEnv(t *testing.T, archive []byte, withDeps bool) *contextBuildEnv {
	t.Helper()
	ctx := context.Background()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("c", 40)
	acct := "11111111-1111-1111-1111-111111111111"
	if archive != nil {
		if err := backend.Put(ctx, agentcontext.ArchiveKey(acct, "org/repo", commit), bytes.NewReader(archive)); err != nil {
			t.Fatal(err)
		}
	}
	revs := []api.AgentContextRevision{{Source: "repo", Kind: api.AgentContextSourceGit, Repository: "org/repo", Commit: commit}}
	if withDeps {
		revs = append(revs, api.AgentContextRevision{Source: "npm", Kind: api.AgentContextSourceDeps, Command: "npm ci", In: "repo", Lockfiles: []string{"package-lock.json"}})
	}
	claim := agentcontexts.ImageClaim{VersionID: "22222222-2222-2222-2222-222222222222", ContextID: "33333333-3333-3333-3333-333333333333",
		AccountID: acct, Plan: api.PlanPro, Version: 1, BaseImage: "registry.example/agent-base@sha256:" + strings.Repeat("a", 64), Revisions: revs}
	env := &contextBuildEnv{store: &fakeContextStore{images: map[string]agentcontexts.Image{}}, backend: backend,
		vm: &depsVM{t: t, root: t.TempDir()}, mkfs: &fakeMkfs{staged: map[string][]string{}}, claim: claim}
	env.store.claim = &claim
	env.b = builderd.New(state.NewMemStore(), nil, env.vm, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil,
		builderd.Config{SourceSpoolDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithAgentContextImages(env.store, backend, env.mkfs, "node-a")
	return env
}

func TestContextImageBuildPublishesSourceAndDeps(t *testing.T) {
	ctx := context.Background()
	env := newContextBuildEnv(t, githubTarGz(t, ctxFile{"package-lock.json", "{}"}, ctxFile{"README.md", "hi"}), true)
	result, err := env.b.ProcessNext(ctx)
	if err != nil || result.BuildID != env.claim.VersionID {
		t.Fatalf("ProcessNext = %+v, %v", result, err)
	}
	if env.store.failed != "" || env.store.finished == nil {
		t.Fatalf("failed=%q finished=%v", env.store.failed, env.store.finished)
	}
	if got := strings.Join(env.mkfs.staged["ctxsrc"], ","); got != "README.md,package-lock.json" {
		t.Fatalf("source image holds %s", got)
	}
	if got := strings.Join(env.mkfs.staged["ctxdeps"], ","); got != "node_modules/left-pad/index.js" {
		t.Fatalf("deps image holds %s", got)
	}
	if env.mkfs.owned != 2 {
		t.Fatalf("ownership pass ran %d times, want once per image", env.mkfs.owned)
	}
	if env.store.finished[2] != (agentcontexts.Image{}) {
		t.Fatalf("a context without package sources got a package image %+v", env.store.finished[2])
	}
	for _, img := range env.store.finished[:2] {
		rc, err := env.backend.Get(ctx, img.StorageKey)
		if err != nil || img.Bytes <= 0 {
			t.Fatalf("image %+v not published: %v", img, err)
		}
		_ = rc.Close()
	}

	// A second version with the same archive and lockfile reuses both
	// images: no VM, no mkfs.
	env.mkfs.staged = map[string][]string{}
	env.store.claim = &env.claim
	if _, err := env.b.ProcessNext(ctx); err != nil {
		t.Fatal(err)
	}
	if env.vm.spawned != 1 || len(env.mkfs.staged) != 0 {
		t.Fatalf("reuse ran builds: spawned=%d mkfs=%v", env.vm.spawned, env.mkfs.staged)
	}
}

// Package sources become the /context image: one at the image root, several
// under their source names, each with a generated INDEX.md.
func TestContextImageBuildPublishesPackages(t *testing.T) {
	ctx := context.Background()
	docs := api.AgentContextRevision{Source: "docs", Kind: api.AgentContextSourcePackage, Package: "docs", PackageVersion: 2}
	style := api.AgentContextRevision{Source: "style", Kind: api.AgentContextSourcePackage, Package: "style", PackageVersion: 1}
	build := func(revs ...api.AgentContextRevision) *contextBuildEnv {
		env := newContextBuildEnv(t, nil, false)
		env.store.packages = map[string]map[string]string{"docs@2": {"guide/a.md": "A", "INDEX.md": "own"}, "style@1": {"tone.md": "T"}}
		env.claim.Revisions = revs
		env.store.claim = &env.claim
		if _, err := env.b.ProcessNext(ctx); err != nil {
			t.Fatal(err)
		}
		return env
	}

	one := build(docs)
	if one.store.failed != "" || one.store.finished == nil {
		t.Fatalf("failed=%q finished=%v", one.store.failed, one.store.finished)
	}
	if got := strings.Join(one.mkfs.staged["ctxpkg"], ","); got != "INDEX.md,guide/a.md" {
		t.Fatalf("package image holds %s", got)
	}
	pkg := one.store.finished[2]
	if !agentrunproto.ValidContextImageKey(pkg.StorageKey, one.claim.AccountID, agentrunproto.ContextImagePackages) || pkg.Bytes <= 0 || one.store.finished[1] != (agentcontexts.Image{}) {
		t.Fatalf("images %+v", one.store.finished)
	}
	rc, err := one.backend.Get(ctx, pkg.StorageKey)
	if err != nil {
		t.Fatalf("package image not published: %v", err)
	}
	_ = rc.Close()

	two := build(docs, style)
	if got := strings.Join(two.mkfs.staged["ctxpkg"], ","); got != "INDEX.md,docs/INDEX.md,docs/guide/a.md,style/INDEX.md,style/tone.md" {
		t.Fatalf("two-package image holds %s", got)
	}
	if two.store.finished[2].StorageKey == pkg.StorageKey {
		t.Fatal("a different set of packages reused the image key")
	}

	missing := build(api.AgentContextRevision{Source: "gone", Kind: api.AgentContextSourcePackage, Package: "gone", PackageVersion: 1})
	if missing.store.failed != "agent_context_package_unresolved" || missing.store.finished != nil {
		t.Fatalf("missing package: failed=%q finished=%v", missing.store.failed, missing.store.finished)
	}
}

func TestContextImageBuildFailures(t *testing.T) {
	secret := "const GITHUB_TOKEN = \"ghp_" + "aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789\"\n"
	cases := []struct {
		name     string
		archive  []byte
		deps     bool
		exit     int
		wantCode string
	}{
		{name: "archive missing", wantCode: "agent_context_archive_missing"},
		{name: "secret in source", archive: githubTarGz(t, ctxFile{"config.js", secret}), wantCode: "agent_context_secret_found"},
		{name: "lockfile missing", archive: githubTarGz(t, ctxFile{"README.md", "hi"}), deps: true, wantCode: "agent_context_lockfile_missing"},
		{name: "deps command fails", archive: githubTarGz(t, ctxFile{"package-lock.json", "{}"}), deps: true, exit: 1, wantCode: "agent_context_deps_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newContextBuildEnv(t, tc.archive, tc.deps)
			env.vm.exit = tc.exit
			if _, err := env.b.ProcessNext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if env.store.failed != tc.wantCode || env.store.finished != nil {
				t.Fatalf("failed=%q finished=%v, want %s", env.store.failed, env.store.finished, tc.wantCode)
			}
		})
	}
}

func TestContextImagesOffLeavesQueueEmpty(t *testing.T) {
	b := builderd.New(state.NewMemStore(), nil, &depsVM{t: t}, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil,
		builderd.Config{SourceSpoolDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := b.ProcessNext(context.Background()); err == nil {
		t.Fatal("ProcessNext found work with context images off")
	}
}
