package wsync

// adr: 20261218140941 slice 6 — the SDKs' sync ports (TypeScript, Python,
// Go) must select, hash, plan and read streams exactly as this package
// does. testdata/vectors.json records what this package answers for a
// fixed set of inputs; each SDK's tests replay it. Regenerate with
//
//	go test ./pkg/wsync -run TestVectors -update
//
// which also refreshes the SDK copies listed in sdkVectorCopies.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/textmerge"
)

var updateVectors = flag.Bool("update", false, "rewrite testdata/vectors.json and the SDK copies")

// sdkVectorCopies are the SDK copies of the vectors, relative to this
// package; each must equal testdata/vectors.json.
var sdkVectorCopies = []string{
	"../../sdk/sandbox-e2b/test/fixtures/wsync-vectors.json",
	"../../sdk/sandbox-e2b-python/tests/wsync_vectors.json",
	"../../sdk/go/sandboxsync/testdata/vectors.json",
}

type vectorIgnoreCase struct {
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Ignored bool   `json:"ignored"`
}

type vectorIgnore struct {
	Patterns []string           `json:"patterns"`
	Cases    []vectorIgnoreCase `json:"cases"`
}

// vectorIgnoreFile is one ignore file's patterns as lines: found in Dir below
// the sync root, or above it by the segments of Below.
type vectorIgnoreFile struct {
	Dir   string   `json:"dir"`
	Data  string   `json:"data"`
	Below []string `json:"below,omitempty"`
	Fold  bool     `json:"fold,omitempty"`
	Lines []string `json:"lines"`
}

type vectorVersion struct {
	Entry   Entry  `json:"entry"`
	Version string `json:"version"`
}

type vectorOp struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Base string `json:"base"`
	// Version is the version a put leaves (the entry's).
	Version string `json:"version,omitempty"`
}

type vectorPlanResult struct {
	Push       []vectorOp `json:"push"`
	Pull       []vectorOp `json:"pull"`
	KeepBoth   []string   `json:"keep_both"`
	Conflicts  []Conflict `json:"conflicts"`
	LeftLocal  []string   `json:"left_local"`
	LeftRemote []string   `json:"left_remote"`
	InSync     int        `json:"in_sync"`
}

type vectorPlan struct {
	Base      []Entry          `json:"base"`
	Local     []Entry          `json:"local"`
	Remote    []Entry          `json:"remote"`
	Direction string           `json:"direction"`
	Policy    string           `json:"policy"`
	Plan      vectorPlanResult `json:"plan"`
	NextBase  []Entry          `json:"next_base"`
	// BulkDeletes are the plan's deletes over the limit; HeldPush and
	// HeldPull are the paths left to sync once they are held. Only the
	// vectors that hold deletes carry them.
	BulkDeletes []BulkDelete `json:"bulk_deletes,omitempty"`
	HeldPush    []string     `json:"held_push,omitempty"`
	HeldPull    []string     `json:"held_pull,omitempty"`
}

type vectorTreeFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Exec    bool   `json:"exec,omitempty"`
}

type vectorTreeLink struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

type vectorScan struct {
	Files []vectorTreeFile `json:"files"`
	Links []vectorTreeLink `json:"links"`
	// Entries is the manifest of the tree scanned with the root's ignore
	// files and nested .gitignore files; Patterns the matcher's lines after.
	Entries  []Entry  `json:"entries"`
	Patterns []string `json:"patterns"`
}

// vectorLocal is a Git repository, a directory in it, and the files a sync of
// that directory sends.
type vectorLocal struct {
	Name   string            `json:"name"`
	Dir    string            `json:"dir"`
	Files  map[string]string `json:"files"`
	Config map[string]string `json:"config,omitempty"`
	Synced []string          `json:"synced"`
}

func buildLocalVectors(t *testing.T) []vectorLocal {
	t.Helper()
	var out []vectorLocal
	for _, c := range localCases {
		top := gitRepo(t, c.files)
		for k, v := range c.config {
			runGit(t, top, "config", k, v)
		}
		out = append(out, vectorLocal{Name: c.name, Dir: c.dir, Files: c.files, Config: c.config,
			Synced: localTree(t, filepath.Join(top, filepath.FromSlash(c.dir)))})
	}
	return out
}

type vectorStreamOp struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Type    string `json:"type,omitempty"`
	Mode    uint32 `json:"mode,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Target  string `json:"target,omitempty"`
	Content string `json:"content,omitempty"`
	Base    string `json:"base,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

type vectorFetch struct {
	// Stream is a gzip apply stream WriteFetchStream wrote, base64.
	Stream string           `json:"stream"`
	Ops    []vectorStreamOp `json:"ops"`
}

// vectorChunks is how this package cuts a file: the SDKs must cut the same
// chunks, or neither side finds the other's. The data is the SHA-256 of
// each decimal number below Seeds, in order, then Zeros zero bytes (which
// never cut, so they give chunks of the largest size).
type vectorChunks struct {
	Seeds  int        `json:"seeds"`
	Zeros  int        `json:"zeros"`
	SHA256 string     `json:"sha256"`
	Chunks []ChunkRef `json:"chunks"`
}

func chunkVectorData(seeds, zeros int) []byte {
	var data []byte
	for i := range seeds {
		sum := sha256.Sum256([]byte(strconv.Itoa(i)))
		data = append(data, sum[:]...)
	}
	return append(data, make([]byte, zeros)...)
}

// vectorMerge is what pkg/textmerge answers for three versions of a text.
type vectorMerge struct {
	Base   string `json:"base"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	OK     bool   `json:"ok"`
	Merged string `json:"merged,omitempty"`
}

// mergeVectors are fixed cases, then random texts of few distinct lines,
// where alignments are ambiguous and every tie an SDK breaks shows.
func mergeVectors() []vectorMerge {
	const base = "a\nb\nc\nd\ne\n"
	out := []vectorMerge{
		{Base: base, Local: "A\nb\nc\nd\ne\n", Remote: "a\nb\nc\nd\nE\n"},
		{Base: base, Local: "a\nL\nc\nd\ne\n", Remote: "a\nR\nc\nd\ne\n"},
		{Base: "a\r\nb\r\nc", Local: "A\r\nb\r\nc", Remote: "a\r\nb\r\nC\n"},
		{Base: base, Local: "", Remote: base},
		{Base: "é\nş\n\ufeffx\n", Local: "É\nş\n\ufeffx\n", Remote: "é\nş\n\ufeffx\n😀\n"},
		{Base: base, Local: strings.Repeat("x\n", 2100), Remote: base + "f\n"},
	}
	rng := rand.New(rand.NewPCG(5, 6))
	text := func() string {
		var b strings.Builder
		for range rng.IntN(14) {
			b.WriteString(strconv.Itoa(rng.IntN(4)) + "\n")
		}
		return b.String()
	}
	edit := func(s string) string {
		lines := strings.SplitAfter(s, "\n")
		lines[rng.IntN(len(lines))] = strconv.Itoa(rng.IntN(9)) + "\n"
		return strings.Join(lines, "")
	}
	for range 150 {
		b := text()
		out = append(out, vectorMerge{Base: b, Local: edit(b), Remote: edit(b)}, vectorMerge{Base: b, Local: text(), Remote: edit(b)})
	}
	for i := range out {
		merged, ok := textmerge.Merge([]byte(out[i].Base), []byte(out[i].Local), []byte(out[i].Remote))
		out[i].OK, out[i].Merged = ok, string(merged)
	}
	return out
}

type vectors struct {
	DefaultIgnore []string           `json:"default_ignore"`
	StagingPrefix string             `json:"staging_prefix"`
	Ignore        []vectorIgnore     `json:"ignore"`
	IgnoreFiles   []vectorIgnoreFile `json:"ignore_files"`
	Versions      []vectorVersion    `json:"versions"`
	Plans         []vectorPlan       `json:"plans"`
	Scan          vectorScan         `json:"scan"`
	Local         []vectorLocal      `json:"local"`
	Fetch         vectorFetch        `json:"fetch"`
	Chunks        vectorChunks       `json:"chunks"`
	Merges        []vectorMerge      `json:"merges"`
	Dirs          []vectorDirs       `json:"dirs"`
}

func buildVectors(t *testing.T) vectors {
	t.Helper()
	v := vectors{DefaultIgnore: DefaultIgnore, StagingPrefix: StagingPrefix}

	// Ignore grammar.
	paths := []vectorIgnoreCase{
		{Path: "a.log"}, {Path: "keep.log"}, {Path: "src/x.log"}, {Path: "build", Dir: true}, {Path: "build/out.js"},
		{Path: "src/build", Dir: true}, {Path: "docs/a.tmp"}, {Path: "docs/sub/a.tmp"}, {Path: "cache", Dir: true},
		{Path: "cache"}, {Path: "x/cache/y"}, {Path: "a/z"}, {Path: "a/b/c/z"}, {Path: "!bang"}, {Path: "#hash"},
		{Path: "node_modules", Dir: true}, {Path: "pkg/node_modules/x.js"}, {Path: ".git", Dir: true}, {Path: "sub/.git/config"},
		{Path: ".gregale-sync-abc", Dir: true}, {Path: "sub/.gregale-sync-abc"}, {Path: "file1.c"}, {Path: "fileA.c"},
		{Path: "lib/a.o"}, {Path: "lib/b/c.o"}, {Path: "data/x"}, {Path: "data", Dir: true}, {Path: "notes.md"},
		{Path: "star*name"}, {Path: "starXname"}, {Path: "q.txt"}, {Path: "qq.txt"}, {Path: "deep/q.txt"},
		{Path: ".DS_Store"}, {Path: "a/.DS_Store"}, {Path: "x/__pycache__/m.pyc"},
	}
	for _, patterns := range [][]string{
		{"*.log", "!keep.log", "/build", "docs/*.tmp", "cache/", "a/**/z", `\!bang`, `\#hash`, "# comment", ""},
		append(append([]string{}, DefaultIgnore...), "!pkg/node_modules/", "file[0-9].c", "lib/**/*.o", "data/**"),
		{`star\*name`, "?.txt", "/deep/*", "**/notes.md", "[^a-z]*.c"},
		{"*", "!*/", "!*.md"},
	} {
		m, err := NewMatcher(patterns)
		if err != nil {
			t.Fatal(err)
		}
		vi := vectorIgnore{Patterns: patterns}
		for _, c := range paths {
			c.Ignored = m.Ignored(c.Path, c.Dir)
			vi.Cases = append(vi.Cases, c)
		}
		v.Ignore = append(v.Ignore, vi)
	}
	for _, f := range []vectorIgnoreFile{
		{Dir: ".", Data: "*.log\n/build\ndocs/x\nout/\n!keep\n\\!lit\n# c\n\n  \ntrail \\\n"},
		{Dir: "src/pkg", Data: "*.o\n/gen\nsub/file\ncache/\n!important.o\r\n\\#x\n"},
		{Dir: "app/[slug]", Data: "generated/\n/x*\n"},
		{Dir: "notes[/a*b?\\c", Data: "tmp\n"},
		{Dir: ".", Data: "\ufeff[!a-c]x\n[]q]y\n[a-]z\n[!-b]w\n[^]]v\ntrail\\ \nplain  \nslash\\\\ \n[\n[]\na[\\]]\nab//c\n"},
		{Dir: "src", Fold: true, Data: "Secrets/\n*.LOG\n\\Top\\ \n[a-cX]lass\n[^d0-9]not\n**/É\n[a\\-Z]\n[A-z]\n\\\\a\n"},
		{Dir: ".", Below: []string{"apps", "web"}, Data: ".env\n!.env\n/apps/web/db\n/apps/*/gen/\napps/**/deep\n**/web/x\n**/y\nweb/z\n/README\n!/apps/web/keep\n!/apps/**\n"},
		{Dir: ".", Below: []string{"apps", "web"}, Data: "*\n!*\nweb\n!web\n/apps\n/apps/web/\napps/**\n**/web\n!**/web\na**\n"},
		{Dir: ".", Below: []string{"Apps"}, Fold: true, Data: "/apps/Db\nAPPS\n"},
		{Dir: ".", Below: []string{"apps", "web"}, Data: "*\n!*/\n!*.go\nweb/\n/apps/*\n!/apps/web\n*.tmp\n"},
	} {
		patterns, err := readPatterns([]byte(f.Data), f.Fold)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Below) > 0 {
			var found []foundPattern
			for _, p := range patterns {
				found = append(found, foundPattern{pattern: p, below: f.Below})
			}
			f.Lines, _ = linesBeneath(found, len(f.Below))
		} else {
			for _, p := range patterns {
				f.Lines = append(f.Lines, rebase(f.Dir, p))
			}
		}
		if f.Lines == nil {
			f.Lines = []string{}
		}
		v.IgnoreFiles = append(v.IgnoreFiles, f)
	}

	// Versions.
	for _, e := range []Entry{
		{Path: "a", Type: TypeFile, Mode: 0o644, Hash: hashOf('a')},
		{Path: "b", Type: TypeFile, Mode: 0o755, Hash: hashOf('b')},
		{Path: "c", Type: TypeFile, Mode: 0o100, Hash: hashOf('c')},
		{Path: "l", Type: TypeSymlink, Hash: HashLink("../target")},
	} {
		v.Versions = append(v.Versions, vectorVersion{Entry: e, Version: e.Version()})
	}

	// Plans: every combination of one path's base, local and remote
	// versions, each direction and each policy, plus keep-both cases with
	// a copy already present and several paths at once.
	states := []*Entry{nil, {Type: TypeFile, Mode: 0o644, Size: 1, Hash: hashOf('1')},
		{Type: TypeFile, Mode: 0o644, Size: 2, Hash: hashOf('2')}, {Type: TypeFile, Mode: 0o755, Size: 2, Hash: hashOf('2')}}
	at := func(e *Entry, p string) []Entry {
		if e == nil {
			return []Entry{}
		}
		c := *e
		c.Path = p
		return []Entry{c}
	}
	for _, b := range states {
		for _, l := range states {
			for _, r := range states {
				for _, dir := range []string{DirectionBoth, DirectionPush, DirectionPull} {
					for _, pol := range []string{OnConflictFail, OnConflictLocal, OnConflictRemote, OnConflictKeepBoth} {
						if ValidPolicy(dir, pol) != nil {
							continue
						}
						v.Plans = append(v.Plans, planVector(at(b, "p"), at(l, "p"), at(r, "p"), dir, pol))
					}
				}
			}
		}
	}
	f1, f2 := *states[1], *states[2]
	f1.Path, f2.Path = "p", "p"
	cp := f2
	cp.Path = ConflictCopy("p")
	v.Plans = append(v.Plans,
		planVector([]Entry{}, []Entry{f1}, []Entry{f2, cp}, DirectionBoth, OnConflictKeepBoth),
		// keep-both resumed after a stopped push: the copy here is the sandbox's version.
		planVector([]Entry{}, []Entry{f1, cp}, []Entry{f2}, DirectionBoth, OnConflictKeepBoth),
		planVector([]Entry{}, []Entry{f1, withPath(f1, cp.Path)}, []Entry{f2}, DirectionBoth, OnConflictKeepBoth),
		planVector([]Entry{withPath(f1, "a"), withPath(f1, "b"), withPath(f1, "c")},
			[]Entry{withPath(f2, "a"), withPath(f1, "b"), withPath(f1, "d"), withPath(f2, "e")},
			[]Entry{withPath(f1, "a"), withPath(f2, "b"), withPath(f2, "d"), withPath(f1, "e")}, DirectionBoth, OnConflictFail),
	)

	// Bulk deletes: at and over each limit, a move, both sides at once, and
	// puts that need a held delete gone first.
	big := manyEntries("d/", 60)
	small := manyEntries("s/", 40)
	mixed := append(manyEntries("d/", 60), withPath(f1, "file"), withPath(f1, "edit"))
	twoSided := append(manyEntries("a/", 60), manyEntries("b/", 60)...)
	v.Plans = append(v.Plans,
		planVector(small, small[10:], small, DirectionBoth, OnConflictFail),
		planVector(small, small[11:], small, DirectionBoth, OnConflictFail),
		planVector(small, small, small[11:], DirectionBoth, OnConflictFail),
		planVector(small[:12], small[9:12], small[:12], DirectionBoth, OnConflictFail),
		planVector(big, manyEntries("moved/", 60), big, DirectionBoth, OnConflictFail),
		planVector(mixed, []Entry{withPath(f2, "d"), withPath(f2, "file/in"), withPath(f2, "edit")}, mixed, DirectionBoth, OnConflictFail),
		planVector(twoSided, twoSided[60:], twoSided[:60], DirectionBoth, OnConflictFail),
	)

	// A scanned tree.
	v.Local = buildLocalVectors(t)
	v.Scan = vectorScan{
		Files: []vectorTreeFile{
			{Path: ".gitignore", Content: "*.log\n/dist\n"}, {Path: ".gregaleignore", Content: "secret.txt\n!keep.log\n"},
			{Path: "a.txt", Content: "alpha"}, {Path: "run.sh", Content: "#!/bin/sh\n", Exec: true},
			{Path: "x.log", Content: "log"}, {Path: "keep.log", Content: "kept"}, {Path: "secret.txt", Content: "s"},
			{Path: "dist/out.js", Content: "o"}, {Path: "src/dist/in.js", Content: "i"},
			{Path: "src/.gitignore", Content: "*.tmp\n/gen/\n"}, {Path: "src/.gregaleignore", Content: "own\n!b.tmp\n"}, {Path: "src/own", Content: "o"}, {Path: "src/b.tmp", Content: "b"}, {Path: "src/a.tmp", Content: "t"}, {Path: "src/gen/g.go", Content: "g"},
			{Path: "src/lib/gen/h.go", Content: "h"}, {Path: "src/lib/b.tmp", Content: "t"}, {Path: "other/a.tmp", Content: "kept"},
			{Path: "node_modules/m/index.js", Content: "m"}, {Path: "empty", Content: ""},
		},
		Links: []vectorTreeLink{{Path: "link", Target: "a.txt"}, {Path: "src/up", Target: "../a.txt"}},
	}
	dir := t.TempDir()
	for _, f := range v.Scan.Files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if f.Exec {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(f.Content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range v.Scan.Links {
		if err := os.Symlink(l.Target, filepath.Join(dir, filepath.FromSlash(l.Path))); err != nil {
			t.Fatal(err)
		}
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
	res, err := Scan(context.Background(), root, ".", ScanOptions{Matcher: m, ReadIgnoreFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	v.Scan.Entries, v.Scan.Patterns = res.Entries, res.Matcher.Patterns()

	// A fetch stream: a file, an executable, a link and a missing path.
	var buf bytes.Buffer
	if err := WriteFetchStream(&buf, root, ".", []string{"a.txt", "run.sh", "link", "gone.txt", "src/up"}, FetchOptions{MaxBytes: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	v.Fetch = vectorFetch{Stream: base64.StdEncoding.EncodeToString(buf.Bytes()), Ops: readVectorStream(t, buf.Bytes())}

	// Chunk cutting.
	v.Merges = mergeVectors()
	v.Dirs = dirVectors()
	v.Chunks = vectorChunks{Seeds: 32768, Zeros: 600 << 10}
	data := chunkVectorData(v.Chunks.Seeds, v.Chunks.Zeros)
	sum := sha256.Sum256(data)
	v.Chunks.SHA256 = hex.EncodeToString(sum[:])
	if err := Chunks(bytes.NewReader(data), func(ref ChunkRef, _ []byte) error {
		v.Chunks.Chunks = append(v.Chunks.Chunks, ref)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

func withPath(e Entry, p string) Entry {
	e.Path = p
	return e
}

func planVector(base, local, remote []Entry, dir, pol string) vectorPlan {
	b, l, r := NewIndex(base), NewIndex(local), NewIndex(remote)
	plan := PlanSync(b, l, r, dir, pol)
	ops := func(in []Op) []vectorOp {
		out := []vectorOp{}
		for _, op := range in {
			o := vectorOp{Kind: op.Kind, Path: op.Path, Base: op.Base}
			if op.Kind == OpPut {
				o.Version = op.Entry.Version()
			}
			out = append(out, o)
		}
		return out
	}
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	conflicts := plan.Conflicts
	if conflicts == nil {
		conflicts = []Conflict{}
	}
	next := plan.NextBase(b, l, r)
	nextEntries := make([]Entry, 0, len(next))
	for _, e := range next {
		nextEntries = append(nextEntries, e)
	}
	sort.Slice(nextEntries, func(i, j int) bool { return nextEntries[i].Path < nextEntries[j].Path })
	bulk := plan.BulkDeletes(b)
	var heldPush, heldPull []string
	if len(bulk) > 0 {
		rest := plan.HoldDeletes(bulk)
		for _, op := range rest.Push {
			heldPush = append(heldPush, op.Path)
		}
		for _, op := range rest.Pull {
			heldPull = append(heldPull, op.Path)
		}
	}
	return vectorPlan{Base: base, Local: local, Remote: remote, Direction: dir, Policy: pol, NextBase: nextEntries,
		BulkDeletes: bulk, HeldPush: heldPush, HeldPull: heldPull,
		Plan: vectorPlanResult{Push: ops(plan.Push), Pull: ops(plan.Pull), KeepBoth: orEmpty(plan.KeepBoth), Conflicts: conflicts,
			LeftLocal: orEmpty(plan.LeftLocal), LeftRemote: orEmpty(plan.LeftRemote), InSync: plan.InSync}}
}

func readVectorStream(t *testing.T, data []byte) []vectorStreamOp {
	t.Helper()
	sr, err := NewStreamReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sr.Close() }()
	var out []vectorStreamOp
	for {
		op, body, err := sr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		o := vectorStreamOp{Kind: op.Kind, Path: op.Path, Type: op.Type, Mode: uint32(op.Mode), Hash: op.Hash, Target: op.Target, Base: op.Base, Force: op.Force}
		if body != nil {
			content, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			o.Content = string(content)
		}
		out = append(out, o)
	}
}

func TestVectors(t *testing.T) {
	built := buildVectors(t)
	path := filepath.Join("testdata", "vectors.json")
	data, err := json.Marshal(built)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *updateVectors {
		for _, p := range append([]string{path}, sdkVectorCopies...) {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, p := range append([]string{path}, sdkVectorCopies...) {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("%s: %v (run go test ./pkg/wsync -run TestVectors -update)", p, err)
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%s is out of date: run go test ./pkg/wsync -run TestVectors -update", p)
		}
	}
}

// sdkPushStreams are apply streams each SDK's writer made (its tests
// rewrite them with UPDATE_WSYNC_FIXTURES=1).
var sdkPushStreams = []string{
	"../../sdk/sandbox-e2b/test/fixtures/wsync-push-stream.json",
	"../../sdk/sandbox-e2b-python/tests/wsync_push_stream.json",
	"../../sdk/go/sandboxsync/testdata/push_stream.json",
}

// TestVectorsPushStreamsFromSDKs reads the apply streams the SDKs wrote:
// this package's reader, which guest-init uses, must see the ops each SDK
// meant.
func TestVectorsPushStreamsFromSDKs(t *testing.T) {
	for _, p := range sdkPushStreams {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is missing: run that SDK's tests with UPDATE_WSYNC_FIXTURES=1", p)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			vectorFetch
			// Dirs is a stream of directory ops, which the SDKs write
			// and never read.
			Dirs vectorFetch `json:"dirs"`
		}
		if err := json.Unmarshal(data, &f); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, s := range []vectorFetch{f.vectorFetch, f.Dirs} {
			raw, err := base64.StdEncoding.DecodeString(s.Stream)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			got, _ := json.Marshal(readVectorStream(t, raw))
			want, _ := json.Marshal(s.Ops)
			if len(s.Ops) == 0 || !bytes.Equal(got, want) {
				t.Errorf("%s reads as\n%s\nwant\n%s", p, got, want)
			}
		}
	}
}

// vectorDirSide is a DirSide with its files as paths.
type vectorDirSide struct {
	Dirs  Dirs     `json:"dirs"`
	Files []string `json:"files"`
	After []string `json:"after"`
}

type vectorDirs struct {
	Name      string        `json:"name"`
	Base      []string      `json:"base"`
	BaseFiles []string      `json:"base_files"`
	Local     vectorDirSide `json:"local"`
	Remote    vectorDirSide `json:"remote"`
	Direction string        `json:"direction"`
	Plan      struct {
		PushMake   []string `json:"push_make"`
		PushRemove []string `json:"push_remove"`
		PullMake   []string `json:"pull_make"`
		PullRemove []string `json:"pull_remove"`
		Base       []string `json:"base"`
	} `json:"plan"`
}

func filesNamed(paths []string) Index {
	idx := Index{}
	for _, p := range paths {
		idx[p] = Entry{Path: p, Type: TypeFile, Hash: HashLink(p)}
	}
	return idx
}

// dirVectors plans directories for each case; TestPlanDirs says what a few
// of them must be, and the SDKs replay them all.
func dirVectors() []vectorDirs {
	side := func(dirs Dirs, files ...string) vectorDirSide {
		return vectorDirSide{Dirs: dirs, Files: files, After: files}
	}
	empty := func(paths ...string) Dirs {
		d := Dirs{}
		for _, p := range paths {
			d[p] = false
		}
		return d
	}
	after := func(s vectorDirSide, files ...string) vectorDirSide {
		s.After = files
		return s
	}
	cases := []vectorDirs{
		{Name: "made here", Local: side(empty("a/b")), Remote: side(empty())},
		{Name: "made there", Local: side(empty()), Remote: side(empty("a/b"))},
		{Name: "removed here", Base: []string{"a/b"}, Local: side(empty()), Remote: side(empty("a/b"))},
		{Name: "removed here, parent stays", Base: []string{"a/b"}, Local: side(empty("a")), Remote: side(empty("a/b"))},
		{Name: "removed there", Base: []string{"a"}, Local: side(empty("a")), Remote: side(empty())},
		{Name: "the last file deleted here", BaseFiles: []string{"a/f"}, Local: side(empty("a")), Remote: after(side(empty(), "a/f"))},
		{Name: "directory deleted here with its files, ignored ones left there", BaseFiles: []string{"a/f"}, Local: side(empty()), Remote: side(Dirs{"a": true})},
		{Name: "holds ignored files here", Local: side(Dirs{"logs": true}), Remote: side(empty())},
		{Name: "removed there, holds ignored files here", Base: []string{"logs"}, Local: side(Dirs{"logs": true}), Remote: side(empty())},
		{Name: "a file arrives in it", Base: []string{"a"}, Local: side(empty("a")), Remote: side(empty(), "a/f")},
		{Name: "a file is in its place", Local: side(empty("a/b")), Remote: side(empty(), "a")},
		{Name: "removed here, a new file there", Base: []string{"a"}, Local: after(side(empty()), "a/f"), Remote: side(empty(), "a/f")},
		{Name: "push only", Base: []string{"gone"}, Local: side(empty("gone", "new")), Remote: side(empty("theirs")), Direction: DirectionPush},
		{Name: "pull only", Base: []string{"gone"}, Local: side(empty("mine")), Remote: side(empty("gone", "theirs")), Direction: DirectionPull},
	}
	for i := range cases {
		c := &cases[i]
		if c.Direction == "" {
			c.Direction = DirectionBoth
		}
		plan := PlanDirs(c.Base, filesNamed(c.BaseFiles), c.Local.side(), c.Remote.side(), c.Direction)
		c.Plan.PushMake, c.Plan.PushRemove, c.Plan.PullMake, c.Plan.PullRemove, c.Plan.Base = plan.PushMake, plan.PushRemove, plan.PullMake, plan.PullRemove, plan.Base
	}
	return cases
}

func (s vectorDirSide) side() DirSide {
	return DirSide{Dirs: s.Dirs, Files: filesNamed(s.Files), After: filesNamed(s.After)}
}
