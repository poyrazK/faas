package sandboxtransfer

// adr: 20261218140941 amendment 17 — what two sandboxes had in common, and
// what is not known of it.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func (f *fakeSandboxes) remove(id, p string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.dirs[id], p)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeSandboxes) mark(id string) {
	f.t.Helper()
	if err := MarkFork(context.Background(), f.client, id, "token-"+id, 100); err != nil {
		f.t.Fatal(err)
	}
}

// editPoint changes the newest fork point of a sandbox.
func (f *fakeSandboxes) editPoint(id string, edit func(*wsync.Record)) {
	f.t.Helper()
	all := End{SandboxID: id, Token: "token-" + id, Dir: "."}
	r := readRecords(context.Background(), f.client, all, wsync.ForkRecordDir, 100, nil)
	edit(&r[0])
	if err := writeRecords(context.Background(), f.client, all, wsync.ForkRecordDir, r); err != nil {
		f.t.Fatal(err)
	}
}

func conflictPaths(res Result) string {
	var out []string
	for _, c := range res.Conflicts {
		out = append(out, c.Path)
	}
	return strings.Join(out, " ")
}

// TestAnUnknownPathIsAConflict: a file only one side has, which the fork may
// have started with, is asked about in both directions; one in a directory
// that is known in full is not.
func TestAnUnknownPathIsAConflict(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "x", "app/old": "old", "app/sub/s": "s"})
	f.fork("a", "fork")
	f.remove("fork", "app/old") // before the guest listed it
	f.guestPoint("fork", "a", false)
	f.editPoint("fork", func(r *wsync.Record) { r.UnknownDirs = []string{"app"} })
	f.put("fork", map[string]string{"app/sub/new": "new", "app/deep/er/new": "new"})
	for _, ends := range [][2]string{{"fork", "a"}, {"a", "fork"}} {
		res, err := run(ends[0], ends[1], Options{})
		if err != nil || res.Applied || res.First || conflictPaths(res) != "deep/er/new old" || res.Conflicts[1].Base != wsync.Absent {
			t.Fatalf("%v: %+v %v", ends, res, err)
		}
	}
	res, err := run("fork", "a", Options{OnConflict: OnConflictFrom})
	if applied(t, res, err); f.get("a", "app/old") != "(none)" || f.get("a", "app/sub/new") != "new" || f.get("a", "app/deep/er/new") != "new" {
		t.Fatalf("from: %+v", res)
	}

	// A file listed as unknown needs no unknown directory.
	f.put("a", map[string]string{"app/y": "y"})
	f.fork("a", "fork2")
	f.guestPoint("fork2", "a", false)
	f.editPoint("fork2", func(r *wsync.Record) { r.Unknown = []string{"app/gone"} })
	f.put("a", map[string]string{"app/gone": "?", "app/mine": "mine"})
	if res, err = run("fork2", "a", Options{}); err != nil || conflictPaths(res) != "gone" || strings.Join(res.Kept, " ") != "mine" {
		t.Fatalf("a listed file: %+v %v", res, err)
	}
	if res, err = run("fork2", "a", Options{Only: wsync.Selection{{Path: "x"}}}); err != nil || !res.Applied {
		t.Fatalf("without it: %+v %v", res, err)
	}
	if res, err = run("fork2", "a", Options{}); err != nil || conflictPaths(res) != "gone" {
		t.Fatalf("it stays unknown after a partial transfer: %+v %v", res, err)
	}
}

// TestSiblingForksShareAMark: forks made at different times both hold the
// older mark, so what only their source changed between them is no conflict.
func TestSiblingForksShareAMark(t *testing.T) {
	for _, guest := range []bool{false, true} {
		f, run := setup(t)
		f.put("a", map[string]string{"app/x": "x", "app/y": "y", "app/gone": "gone"})
		f.mark("a")
		f.fork("a", "fork1")
		f.put("a", map[string]string{"app/y": "y2"})
		f.remove("a", "app/gone")
		f.mark("a")
		f.fork("a", "fork2")
		if guest {
			f.guestPoint("fork1", "a", false)
			f.guestPoint("fork2", "a", false)
		}
		f.put("fork1", map[string]string{"app/x": "fork1"})
		res, err := run("fork1", "fork2", Options{})
		if applied(t, res, err); f.get("fork2", "app/x") != "fork1" || f.get("fork2", "app/y") != "y2" || f.get("fork2", "app/gone") != "(none)" {
			t.Fatalf("guest %v: %+v", guest, res)
		}
	}
}

// TestATransferIsNewerThanAForkPoint: whatever the clocks that dated them.
func TestATransferIsNewerThanAForkPoint(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "one"})
	f.fork("a", "fork")
	f.guestPoint("fork", "a", false)
	f.editPoint("fork", func(r *wsync.Record) { r.At = time.Now().Add(time.Hour).UnixMilli() })
	for _, text := range []string{"two", "one"} {
		f.put("fork", map[string]string{"app/x": text})
		res, err := run("fork", "a", Options{})
		if applied(t, res, err); f.get("a", "app/x") != text {
			t.Fatalf("%s: %+v", text, res)
		}
	}
}

// TestAPolicyDecidesOnlyWhatDoesNotMerge: taking one side of a conflict keeps
// both sides' edits of the files that merge.
func TestAPolicyDecidesOnlyWhatDoesNotMerge(t *testing.T) {
	const text, both = "1\n2\n3\n4\n5\n", "from\n2\n3\n4\nto\n"
	for policy, y := range map[string]string{OnConflictFrom: "from", OnConflictTo: "to"} {
		f, run := setup(t)
		f.put("a", map[string]string{"app/x": text, "app/y": "y"})
		f.fork("a", "fork")
		f.guestPoint("fork", "a", true)
		f.put("fork", map[string]string{"app/x": strings.Replace(text, "1", "from", 1), "app/y": "from"})
		f.put("a", map[string]string{"app/x": strings.Replace(text, "5", "to", 1), "app/y": "to"})
		res, err := run("fork", "a", Options{OnConflict: policy})
		if applied(t, res, err); f.get("a", "app/x") != both || f.get("a", "app/y") != y || len(res.Merged) != 1 {
			t.Fatalf("%s: %+v, x = %q, y = %q", policy, res, f.get("a", "app/x"), f.get("a", "app/y"))
		}
		if res, err = run("fork", "a", Options{}); err != nil || !res.Applied || len(res.Changes) != 0 {
			t.Fatalf("%s, again: %+v %v", policy, res, err)
		}
	}
}

// TestMergedTextIsBounded: many files can share one small common text.
func TestMergedTextIsBounded(t *testing.T) {
	f, run := setup(t)
	files := map[string]string{}
	for i := range 90 {
		files[fmt.Sprintf("app/f%d", i)] = "1\n2\n3\n"
	}
	f.put("a", files)
	f.fork("a", "fork")
	f.guestPoint("fork", "a", true)
	for p := range files {
		f.put("a", map[string]string{p: strings.Repeat("a", 200_000) + p + "\n2\n3\n"})
		f.put("fork", map[string]string{p: "1\n2\nthree\n"})
	}
	for _, dry := range []bool{true, false} {
		if res, err := run("fork", "a", Options{DryRun: dry, MaxEntries: 1000, MaxBytes: 1 << 30}); err == nil || !strings.Contains(err.Error(), "16 MiB") || res.Applied {
			t.Fatalf("dry run %v: %v", dry, err)
		}
	}
}

// TestNoRecordHoldsASecret: a transfer keeps no copy of such a file.
func TestNoRecordHoldsASecret(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/.env": "KEY=1\n", "app/x": "x\n"})
	res, err := run("a", "b", Options{})
	applied(t, res, err)
	for _, own := range []string{"a", "b"} {
		peer := map[string]string{"a": "b", "b": "a"}[own]
		dir := pairDir(End{SandboxID: own, Dir: "app"}, End{SandboxID: peer, Dir: "app"})
		texts := wsync.DecodeTexts([]byte(f.get(own, dir+"/"+wsync.TextsFile)))
		if len(texts) != 1 || texts[wsync.HashText([]byte("KEY=1\n"))] != nil {
			t.Errorf("%s keeps %q", own, texts)
		}
		if f.get(own, dir+"/.gitignore") != "*\n" {
			t.Errorf("git would add %s's records", own)
		}
	}
}

// TestMarkForkSendsIndependentRequestsAtOnce: a fork waits for its mark, so
// the older marks are read beside the listing, and the two files written
// beside each other.
func TestMarkForkSendsIndependentRequestsAtOnce(t *testing.T) {
	f, _ := setup(t)
	f.put("a", map[string]string{"app/x": "x"})
	var mu sync.Mutex
	arrived := map[string]chan struct{}{}
	signal := func(name string) chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		if arrived[name] == nil {
			arrived[name] = make(chan struct{})
		}
		return arrived[name]
	}
	// meet answers a request only once the other one is here too.
	meet := func(own, other string) {
		close(signal(own))
		select {
		case <-signal(other):
		case <-time.After(5 * time.Second):
			t.Errorf("%s was answered before %s was sent", own, other)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch at := r.URL.Query().Get("path"); {
		case strings.HasSuffix(r.URL.Path, "/files:manifest"):
			meet("the listing", "the older marks")
		case strings.HasSuffix(r.URL.Path, "/files:fetch") && at == wsync.ForkRecordDir:
			meet("the older marks", "the listing")
		case strings.HasSuffix(at, "/"+wsync.RecordIgnoreFile):
			meet("the ignore file", "the mark")
		case strings.HasSuffix(at, "/"+wsync.RecordFile):
			meet("the mark", "the ignore file")
		}
		f.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.client = api.NewClient(srv.URL, "key")
	f.mark("a")
	srv.Close()
	plain := httptest.NewServer(f)
	t.Cleanup(plain.Close)
	got := readRecords(context.Background(), api.NewClient(plain.URL, "key"), End{SandboxID: "a", Token: "token-a", Dir: "."}, wsync.ForkRecordDir, 100, nil)
	if len(got) != 1 || len(got[0].Entries) != 1 {
		t.Fatalf("the mark holds %+v", got)
	}
}
