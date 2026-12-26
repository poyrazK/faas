package wsync

// adr: 20261218140941 — workspace sync: ignore rules, manifests, the
// three-way push plan and the apply stream.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestMatcherGitignoreGrammar(t *testing.T) {
	m, err := NewMatcher([]string{"*.log", "!keep.log", "/build", "docs/*.tmp", "cache/", "a/**/z", `\!bang`, "# comment", ""})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"x.log", false, true},
		{"deep/dir/x.log", false, true},
		{"keep.log", false, false},
		{"build", true, true},
		{"sub/build", true, false}, // anchored to the root
		{"docs/a.tmp", false, true},
		{"sub/docs/a.tmp", false, false}, // inner slash anchors
		{"cache", false, false},          // dir-only
		{"cache", true, true},
		{"cache/inner.txt", false, true}, // under an ignored dir
		{"a/z", false, true},
		{"a/b/c/z", false, true},
		{"!bang", false, true},
		{".git", true, true},
		{"sub/.git/config", false, true},
		{StagingPrefix + "abc", true, true},
		{"sub/" + StagingPrefix + "abc", true, false}, // only at the root
		{FolderStageName(time.Unix(1766750000, 0), "0b0e5bd2-6a43-4a43-9c5e-7f3b5a9d1c2e"), true, true},
		{".gregale-folder-notes", true, false},
		{"src/main.go", false, false},
	} {
		if got := m.Ignored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("Ignored(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}
	if len(m.Patterns()) != 7 {
		t.Errorf("patterns = %q", m.Patterns())
	}
}

func TestMatcherRefusesBadPatterns(t *testing.T) {
	for _, bad := range [][]string{{"a[b"}, {"a\nb"}, {string(make([]byte, MaxPatternBytes+1))}} {
		if _, err := NewMatcher(bad); err == nil {
			t.Errorf("NewMatcher(%q) accepted", bad)
		}
	}
}

func TestParseIgnoreFileRebasesNestedPatterns(t *testing.T) {
	got, err := ParseIgnoreFile("pkg/sub", []byte("*.o\n/only-here\nnested/x\n!keep.o\nout/\n# c\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/pkg/sub/**/*.o", "/pkg/sub/only-here", "/pkg/sub/nested/x", "!/pkg/sub/**/keep.o", "/pkg/sub/**/out/"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	m, err := NewMatcher(got)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Ignored("pkg/sub/a/b.o", false) || m.Ignored("pkg/other/b.o", false) || m.Ignored("pkg/sub/keep.o", false) {
		t.Fatal("nested patterns apply outside their directory or miss inside it")
	}
	root, err := ParseIgnoreFile(".", []byte("/top\nany\n"))
	if err != nil || !reflect.DeepEqual(root, []string{"/top", "any"}) {
		t.Fatalf("root file = %q, %v", root, err)
	}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func scan(t *testing.T, root *os.Root, m *Matcher, cache Cache) Index {
	t.Helper()
	res, err := Scan(context.Background(), root, ".", ScanOptions{Matcher: m, Cache: cache, ReadIgnoreFiles: true,
		Limits: ScanLimits{MaxEntries: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	return NewIndex(res.Entries)
}

func TestScanHashesAndIgnores(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"a.txt": "a", "src/b.go": "b", ".gitignore": "*.log\n", "x.log": "no",
		"sub/.gitignore": "gen/\n", "sub/gen/out.txt": "no", "sub/keep.txt": "k",
		"node_modules/m/index.js": "no", ".git/HEAD": "no",
	})
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "src/b.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	lines, err := RootIgnore(root, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewMatcher(lines)
	if err != nil {
		t.Fatal(err)
	}
	full, err := Scan(context.Background(), root, ".", ScanOptions{Matcher: m, ReadIgnoreFiles: true, Limits: ScanLimits{MaxEntries: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	idx := NewIndex(full.Entries)
	var paths []string
	for p := range idx {
		paths = append(paths, p)
	}
	want := map[string]bool{"a.txt": true, "src/b.go": true, ".gitignore": true, "sub/.gitignore": true, "sub/keep.txt": true, "link": true}
	if len(idx) != len(want) {
		t.Fatalf("entries = %q", paths)
	}
	for p := range want {
		if _, ok := idx[p]; !ok {
			t.Fatalf("missing %s in %q", p, paths)
		}
	}
	if got := idx["a.txt"].Hash; got != "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb" {
		t.Errorf("a.txt hash = %s", got)
	}
	b := idx["src/b.go"]
	if b.Version() != "f:"+b.Hash+":x" {
		t.Errorf("executable version = %s", b.Version())
	}
	l := idx["link"]
	if l.Type != TypeSymlink || l.Hash != HashLink("a.txt") {
		t.Errorf("link = %+v", l)
	}
	if pats := full.Matcher.Patterns(); pats[len(pats)-1] != "/sub/**/gen/" {
		t.Errorf("matcher did not learn nested patterns: %q", pats)
	}
}

// countingCache counts hits, to show a rescan reads only changed files.
type countingCache struct {
	*MemoryCache
	hits int
}

func (c *countingCache) Get(k StatKey) (string, bool) {
	h, ok := c.MemoryCache.Get(k)
	if ok {
		c.hits++
	}
	return h, ok
}

func TestScanCacheReusesUnchangedHashes(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "1", "b": "2"})
	cache := &countingCache{MemoryCache: NewMemoryCache(10)}
	root := openRoot(t, dir)
	scan(t, root, nil, cache)
	writeTree(t, dir, map[string]string{"b": "22"})
	idx := scan(t, root, nil, cache)
	if cache.hits != 1 {
		t.Fatalf("cache hits = %d, want 1 (only the unchanged file)", cache.hits)
	}
	if idx["b"].Size != 2 {
		t.Fatalf("b = %+v", idx["b"])
	}
}

func TestScanLimits(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "1", "b": "2", "c": "3"})
	_, err := Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{Limits: ScanLimits{MaxEntries: 2}})
	if !errors.Is(err, ErrScanLimit) {
		t.Fatalf("err = %v", err)
	}
}

func e(p, hash string) Entry { return Entry{Path: p, Type: TypeFile, Mode: 0o644, Hash: hash} }

func TestPlanPushThreeWay(t *testing.T) {
	base := NewIndex([]Entry{e("same", "1"), e("local-edit", "1"), e("remote-edit", "1"), e("both", "1"), e("both-same", "1"),
		e("local-del", "1"), e("del-vs-edit", "1")})
	local := NewIndex([]Entry{e("same", "1"), e("local-edit", "2"), e("remote-edit", "1"), e("both", "2"), e("both-same", "2"),
		e("new", "9"), e("new-both", "7"), e("del-vs-edit", "1")})
	remote := NewIndex([]Entry{e("same", "1"), e("local-edit", "1"), e("remote-edit", "3"), e("both", "3"), e("both-same", "2"),
		e("local-del", "1"), e("new-both", "8")})
	// del-vs-edit: remote deleted it, local left it alone → remote change.
	plan := PlanPush(base, local, remote, OnConflictFail)
	ops := map[string]Op{}
	for _, op := range plan.Push {
		ops[op.Path] = op
	}
	if len(ops) != 3 || ops["local-edit"].Kind != OpPut || ops["local-edit"].Base != remote.get("local-edit").Version() ||
		ops["new"].Base != Absent || ops["local-del"].Kind != OpDelete {
		t.Fatalf("ops = %+v", plan.Push)
	}
	if len(plan.Conflicts) != 2 || plan.Conflicts[0].Path != "both" || plan.Conflicts[1].Path != "new-both" ||
		plan.Conflicts[1].Base != Absent {
		t.Fatalf("conflicts = %+v", plan.Conflicts)
	}
	if !reflect.DeepEqual(plan.LeftRemote, []string{"del-vs-edit", "remote-edit"}) {
		t.Fatalf("remote changes = %q", plan.LeftRemote)
	}
	if plan.InSync != 2 {
		t.Fatalf("in sync = %d", plan.InSync)
	}
	next := plan.NextBase(base, local, remote)
	if next["local-edit"].Hash != "2" || next["remote-edit"].Hash != "1" || next["both"].Hash != "1" || next["both-same"].Hash != "2" {
		t.Fatalf("next base = %+v", next)
	}
	if _, ok := next["local-del"]; ok {
		t.Fatal("a deleted path stays in the base")
	}
	if _, ok := next["new-both"]; ok {
		t.Fatal("an unresolved new conflict entered the base")
	}
	forced := PlanPush(base, local, remote, OnConflictLocal)
	if len(forced.Conflicts) != 0 || len(forced.Push) != 5 {
		t.Fatalf("forced plan = %+v", forced)
	}
}

func TestPlanPushModeChangeIsAChange(t *testing.T) {
	x := e("run.sh", "1")
	x.Mode = 0o755
	plan := PlanPush(Index{}, NewIndex([]Entry{x}), NewIndex([]Entry{e("run.sh", "1")}), OnConflictLocal)
	if len(plan.Push) != 1 {
		t.Fatalf("chmod +x not sent: %+v", plan)
	}
}

func TestVersionAndHashValidation(t *testing.T) {
	h := HashLink("x")
	for v, want := range map[string]bool{Absent: true, "f:" + h: true, "f:" + h + ":x": true, "s:" + h: true,
		"s:" + h + ":x": false, "d:" + h: false, "f:abc": false, "f:" + h + ":y": false, "": false} {
		if ValidVersion(v) != want {
			t.Errorf("ValidVersion(%q) = %v", v, !want)
		}
	}
	for p, want := range map[string]bool{"a/b": true, "": false, ".": false, "../a": false, "/a": false, "a/../b": false, `a\b`: false} {
		if ValidPath(p) != want {
			t.Errorf("ValidPath(%q) = %v", p, !want)
		}
	}
}

// push runs one push from local to remote dir with the given base.
func push(t *testing.T, localDir, remoteDir string, base Index, force bool) (ApplyResult, SyncPlan, Index, Index, error) {
	t.Helper()
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	local, remote := scan(t, lroot, nil, nil), scan(t, rroot, nil, nil)
	policy := OnConflictFail
	if force {
		policy = OnConflictLocal
	}
	plan := PlanPush(base, local, remote, policy)
	var buf bytes.Buffer
	if err := WriteStream(&buf, lroot, plan.Push, force); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(context.Background(), rroot, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "t", MaxEntries: 100, MaxBytes: 1 << 20})
	return res, plan, local, remote, err
}

func TestApplyRoundTrip(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"a.txt": "hello", "dir/b.txt": "b", "gone/c.txt": "c"})
	if err := os.Symlink("a.txt", filepath.Join(localDir, "ln")); err != nil {
		t.Fatal(err)
	}
	res, plan, local, remote, err := push(t, localDir, remoteDir, Index{}, false)
	if err != nil || !res.Applied || res.Written != 4 || res.Bytes != 7 {
		t.Fatalf("first push = %+v, %v", res, err)
	}
	base := plan.NextBase(Index{}, local, remote)
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "dir/b.txt")); string(got) != "b" {
		t.Fatalf("dir/b.txt = %q", got)
	}
	if target, _ := os.Readlink(filepath.Join(remoteDir, "ln")); target != "a.txt" {
		t.Fatalf("link target = %q", target)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, StagingPrefix+"t")); !os.IsNotExist(err) {
		t.Fatal("staging directory left behind")
	}
	// Second push: an edit and a delete; the emptied directory is pruned.
	writeTree(t, localDir, map[string]string{"a.txt": "hello again"})
	if err := os.RemoveAll(filepath.Join(localDir, "gone")); err != nil {
		t.Fatal(err)
	}
	res, plan, local, remote, err = push(t, localDir, remoteDir, base, false)
	if err != nil || !res.Applied || res.Written != 1 || res.Deleted != 1 {
		t.Fatalf("second push = %+v, %v", res, err)
	}
	base = plan.NextBase(base, local, remote)
	if _, err := os.Stat(filepath.Join(remoteDir, "gone")); !os.IsNotExist(err) {
		t.Fatal("the emptied directory was not pruned")
	}
	// Third: both sides edit a.txt → conflict, nothing changes.
	writeTree(t, localDir, map[string]string{"a.txt": "local", "dir/b.txt": "local b"})
	writeTree(t, remoteDir, map[string]string{"a.txt": "remote"})
	res, plan, _, _, err = push(t, localDir, remoteDir, base, false)
	if err != nil {
		t.Fatal(err)
	}
	// The plan sees the conflict and sends only dir/b.txt.
	if len(plan.Conflicts) != 1 || plan.Conflicts[0].Path != "a.txt" || !res.Applied || res.Written != 1 {
		t.Fatalf("conflicting push = %+v, plan %+v", res, plan)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "a.txt")); string(got) != "remote" {
		t.Fatalf("conflicting remote file overwritten: %q", got)
	}
	// Forced: local wins.
	res, _, _, _, err = push(t, localDir, remoteDir, base, true)
	if err != nil || !res.Applied {
		t.Fatalf("forced push = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "a.txt")); string(got) != "local" {
		t.Fatalf("forced push left %q", got)
	}
}

func TestApplyDetectsRemoteWriteAfterManifest(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	writeTree(t, localDir, map[string]string{"a": "local", "b": "new"})
	writeTree(t, remoteDir, map[string]string{"a": "old"})
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	base := scan(t, rroot, nil, nil)
	plan := PlanPush(base, scan(t, lroot, nil, nil), base, OnConflictFail)
	writeTree(t, remoteDir, map[string]string{"a": "raced"}) // after the manifest was read
	var buf bytes.Buffer
	if err := WriteStream(&buf, lroot, plan.Push, false); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(context.Background(), rroot, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "r", MaxEntries: 10, MaxBytes: 100})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "a" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "b")); !os.IsNotExist(err) {
		t.Fatal("a conflicting sync still wrote other files")
	}
}

func TestApplyRefusals(t *testing.T) {
	localDir := t.TempDir()
	writeTree(t, localDir, map[string]string{"in/a": "aaaa"})
	lroot := openRoot(t, localDir)
	ops := PlanPush(Index{}, scan(t, lroot, nil, nil), Index{}, OnConflictFail).Push
	stream := func() *bytes.Buffer {
		var buf bytes.Buffer
		if err := WriteStream(&buf, lroot, ops, false); err != nil {
			t.Fatal(err)
		}
		return &buf
	}
	code := func(err error) string {
		var ae *ApplyError
		if errors.As(err, &ae) {
			return ae.Code
		}
		return ""
	}
	// A directory reached through a link is refused.
	remoteDir, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(remoteDir, "in")); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(context.Background(), openRoot(t, remoteDir), ".", stream(), ApplyOptions{StagingDir: StagingPrefix + "1", MaxEntries: 10, MaxBytes: 100})
	if code(err) != ApplyCodeOutside {
		t.Fatalf("through a link: %v", err)
	}
	// Over the byte bound.
	_, err = Apply(context.Background(), openRoot(t, t.TempDir()), ".", stream(), ApplyOptions{StagingDir: StagingPrefix + "2", MaxEntries: 10, MaxBytes: 3})
	if code(err) != ApplyCodeTooLarge {
		t.Fatalf("too large: %v", err)
	}
	// A tampered hash.
	ops[0].Entry.Hash = HashLink("other")
	_, err = Apply(context.Background(), openRoot(t, t.TempDir()), ".", stream(), ApplyOptions{StagingDir: StagingPrefix + "3", MaxEntries: 10, MaxBytes: 100})
	if code(err) != ApplyCodeHash {
		t.Fatalf("hash mismatch: %v", err)
	}
	// Not gzip.
	_, err = Apply(context.Background(), openRoot(t, t.TempDir()), ".", bytes.NewBufferString("nope"), ApplyOptions{StagingDir: StagingPrefix + "4", MaxEntries: 10, MaxBytes: 100})
	if code(err) != ApplyCodeInvalid {
		t.Fatalf("not gzip: %v", err)
	}
	// A staging name outside the prefix.
	_, err = Apply(context.Background(), openRoot(t, t.TempDir()), ".", stream(), ApplyOptions{StagingDir: "x", MaxEntries: 10, MaxBytes: 100})
	if code(err) != ApplyCodeInvalid {
		t.Fatalf("bad staging: %v", err)
	}
}

func TestPlanSyncTwoWayAndPolicies(t *testing.T) {
	base := NewIndex([]Entry{e("local-edit", "1"), e("remote-edit", "1"), e("both", "1"), e("remote-del", "1"), e("del-here", "1")})
	local := NewIndex([]Entry{e("local-edit", "2"), e("remote-edit", "1"), e("both", "2"), e("remote-del", "1"), e("new-local", "5")})
	remote := NewIndex([]Entry{e("local-edit", "1"), e("remote-edit", "3"), e("both", "3"), e("del-here", "4"), e("new-remote", "6")})
	paths := func(ops []Op) []string {
		var out []string
		for _, op := range ops {
			out = append(out, op.Kind+":"+op.Path)
		}
		return out
	}
	plan := PlanSync(base, local, remote, DirectionBoth, OnConflictFail)
	if got := paths(plan.Push); !reflect.DeepEqual(got, []string{"put:local-edit", "put:new-local"}) {
		t.Fatalf("push = %q", got)
	}
	// del-here: deleted here, changed there → both changed → conflict.
	if got := paths(plan.Pull); !reflect.DeepEqual(got, []string{"put:new-remote", "delete:remote-del", "put:remote-edit"}) {
		t.Fatalf("pull = %q", got)
	}
	if len(plan.Conflicts) != 2 || plan.Conflicts[0].Path != "both" || plan.Conflicts[1].Path != "del-here" {
		t.Fatalf("conflicts = %+v", plan.Conflicts)
	}
	for _, op := range plan.Pull {
		if want := local.get(op.Path).Version(); op.Base != want {
			t.Errorf("pull %s base = %s, want the local version %s", op.Path, op.Base, want)
		}
	}
	next := plan.NextBase(base, local, remote)
	if next["remote-edit"].Hash != "3" || next["new-remote"].Hash != "6" || next["local-edit"].Hash != "2" || next["both"].Hash != "1" {
		t.Fatalf("next base = %+v", next)
	}
	if _, ok := next["remote-del"]; ok {
		t.Fatal("a pulled delete stays in the base")
	}

	pullOnly := PlanSync(base, local, remote, DirectionPull, OnConflictFail)
	if len(pullOnly.Push) != 0 || !reflect.DeepEqual(pullOnly.LeftLocal, []string{"local-edit", "new-local"}) {
		t.Fatalf("pull-only plan = %+v", pullOnly)
	}
	remoteWins := PlanSync(base, local, remote, DirectionBoth, OnConflictRemote)
	if len(remoteWins.Conflicts) != 0 || len(remoteWins.Pull) != 5 {
		t.Fatalf("remote policy = %+v", remoteWins)
	}
	keep := PlanSync(base, local, remote, DirectionBoth, OnConflictKeepBoth)
	if len(keep.Conflicts) != 0 || !reflect.DeepEqual(keep.KeepBoth, []string{"both"}) {
		t.Fatalf("keep-both = %+v", keep)
	}
	if got := paths(keep.Push); !reflect.DeepEqual(got, []string{"put:both", "put:both.remote-conflict", "put:local-edit", "put:new-local"}) {
		t.Fatalf("keep-both push = %q", got)
	}
	if got := paths(keep.Pull); !reflect.DeepEqual(got, []string{"put:del-here", "put:new-remote", "delete:remote-del", "put:remote-edit"}) {
		t.Fatalf("keep-both pull = %q (deleted here, changed there keeps the change)", got)
	}
	kb := keep.NextBase(base, local, remote)
	if kb["both"].Hash != "2" || kb["both.remote-conflict"].Hash != "3" {
		t.Fatalf("keep-both base = %+v", kb)
	}
	for _, tc := range [][2]string{{"sideways", OnConflictFail}, {DirectionPush, "merge"}, {DirectionPush, OnConflictKeepBoth}} {
		if ValidPolicy(tc[0], tc[1]) == nil {
			t.Errorf("ValidPolicy(%q, %q) accepted", tc[0], tc[1])
		}
	}
}

func TestFetchStreamAppliesLocallyWithChecks(t *testing.T) {
	remoteDir, localDir := t.TempDir(), t.TempDir()
	writeTree(t, remoteDir, map[string]string{"app/a.txt": "from sandbox", "app/b.txt": "b", "app/.svc/db": "state"})
	if err := os.Symlink("a.txt", filepath.Join(remoteDir, "app/ok-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../etc/passwd", filepath.Join(remoteDir, "app/bad-link")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, localDir, map[string]string{"a.txt": "local", "b.txt": "b"})
	rroot, lroot := openRoot(t, remoteDir), openRoot(t, localDir)
	fetch := func(paths ...string) *bytes.Buffer {
		t.Helper()
		var buf bytes.Buffer
		if err := WriteFetchStream(&buf, rroot, "app", paths, FetchOptions{Reserved: ".svc", MaxBytes: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		return &buf
	}
	var buf bytes.Buffer
	if err := WriteFetchStream(&buf, rroot, "app", []string{".svc/db"}, FetchOptions{Reserved: ".svc", MaxBytes: 100}); err == nil {
		t.Fatal("fetched template state")
	}
	local := scan(t, lroot, nil, nil)
	opts := func(n string) ApplyOptions {
		return ApplyOptions{StagingDir: StagingPrefix + n, MaxEntries: 10, MaxBytes: 1 << 20, ConfineLinks: true,
			Rename: map[string]string{"a.txt": ConflictCopy("a.txt")},
			Expect: map[string]string{"gone.txt": Absent, "ok-link": Absent}}
	}
	res, err := Apply(context.Background(), lroot, ".", fetch("a.txt", "ok-link", "gone.txt"), opts("1"))
	if err != nil || !res.Applied || res.Written != 2 || res.Deleted != 1 {
		t.Fatalf("pull = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(localDir, "a.txt.remote-conflict")); string(got) != "from sandbox" {
		t.Fatalf("conflict copy = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(localDir, "a.txt")); string(got) != "local" {
		t.Fatalf("renamed pull overwrote the local file: %q", got)
	}
	if _, err := Apply(context.Background(), lroot, ".", fetch("bad-link"), opts("2")); err == nil {
		t.Fatal("a link out of the tree was written")
	}
	// A local edit since the plan: the pull meets it as a conflict.
	o := opts("3")
	o.Expect["b.txt"] = local.get("b.txt").Version()
	writeTree(t, localDir, map[string]string{"b.txt": "edited locally meanwhile"})
	res, err = Apply(context.Background(), lroot, ".", fetch("b.txt"), o)
	if err != nil || res.Applied || len(res.Conflicts) != 1 {
		t.Fatalf("raced pull = %+v, %v", res, err)
	}
	// OnOp refuses what was not asked for.
	o = opts("4")
	o.OnOp = func(op StreamOp) error { return errors.New("unexpected " + op.Path) }
	if _, err := Apply(context.Background(), lroot, ".", fetch("b.txt"), o); err == nil {
		t.Fatal("OnOp did not stop the pull")
	}
}
