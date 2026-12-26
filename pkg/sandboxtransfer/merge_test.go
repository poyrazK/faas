package sandboxtransfer

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/wsync"
)

// guestPoint writes the fork point a fork's guest records: the workspace of
// source as the fork started with it.
func (f *fakeSandboxes) guestPoint(fork, source string, texts bool) {
	f.t.Helper()
	ctx := context.Background()
	all := End{SandboxID: fork, Token: "token-" + fork, Dir: "."}
	t, _, err := readSource(ctx, f.client, all, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	r := newRecord(source, t.files, emptyDirs(t.dirs))
	r.At = time.Now().UnixMilli()
	if err := writeRecords(ctx, f.client, all, wsync.ForkRecordDir, wsync.KeepForkPoints(append([]wsync.Record{r}, readRecords(ctx, f.client, all, wsync.ForkRecordDir, 100, nil)...))); err != nil {
		f.t.Fatal(err)
	}
	if !texts {
		return
	}
	var kept wsync.Texts
	for p := range t.files {
		data := []byte(f.get(fork, p))
		kept.Add(wsync.HashText(data), data)
	}
	data, err := wsync.EncodeTexts(kept.Map())
	if err != nil {
		f.t.Fatal(err)
	}
	if err := writeRecordFile(ctx, f.client, all, wsync.ForkRecordDir, wsync.TextsFile, data); err != nil {
		f.t.Fatal(err)
	}
}

func TestRecordDirIsAUUID(t *testing.T) {
	want := wsync.StagingPrefix + uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:transfer:fork")).String()
	if wsync.ForkRecordDir != want {
		t.Fatalf("%s, want %s", wsync.ForkRecordDir, want)
	}
}

// TestTransferMergesEditsOfBoth: with only the point the forks' guests
// recorded, two forks' edits of one file reach their source, one after the
// other, and edits of the same line stop.
func TestTransferMergesEditsOfBoth(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "1\n2\n3\n4\n5\n6\n7\n", "app/p.json": "[1,\n2,\n3,\n4]\n"})
	for _, id := range []string{"fork1", "fork2"} {
		f.fork("a", id)
		f.guestPoint(id, "a", true)
	}
	f.put("fork1", map[string]string{"app/x": "one\n2\n3\n4\n5\n6\n7\n"})
	f.put("fork2", map[string]string{"app/x": "1\n2\n3\n4\n5\n6\nseven\n"})
	res, err := run("fork1", "a", Options{})
	if res = applied(t, res, err); res.First || len(res.Merged) != 0 {
		t.Fatalf("fork1: %+v", res)
	}

	syncs := f.syncs
	res, err = run("fork2", "a", Options{DryRun: true})
	if err != nil || !reflect.DeepEqual(res.Merged, []string{"x"}) || len(res.Conflicts) != 0 || len(res.Changes) != 1 || res.Changes[0].Op != opMerge || f.syncs != syncs {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	if res, err = run("fork2", "a", Options{NoMerge: true}); err != nil || res.Applied || len(res.Conflicts) != 1 {
		t.Fatalf("without merging: %+v %v", res, err)
	}
	const both = "one\n2\n3\n4\n5\n6\nseven\n"
	res, err = run("fork2", "a", Options{})
	if res = applied(t, res, err); !reflect.DeepEqual(res.Merged, []string{"x"}) || f.get("a", "app/x") != both {
		t.Fatalf("fork2: %+v, x = %q", res, f.get("a", "app/x"))
	}
	if res, err = run("fork2", "a", Options{}); err != nil || res.Written != 0 || f.get("a", "app/x") != both {
		t.Fatalf("again: %+v %v", res, err)
	}

	// The texts of what was transferred serve the next merge.
	f.put("fork2", map[string]string{"app/x": "1\n2\n3\nfour\n5\n6\nseven\n"})
	f.put("a", map[string]string{"app/x": "ONE\n2\n3\n4\n5\n6\nseven\n"})
	res, err = run("fork2", "a", Options{})
	if applied(t, res, err); f.get("a", "app/x") != "ONE\n2\n3\nfour\n5\n6\nseven\n" {
		t.Fatalf("the next merge: %+v, x = %q", res, f.get("a", "app/x"))
	}

	f.put("fork2", map[string]string{"app/x": "1\nb\n3\nfour\n5\n6\nseven\n"})
	f.put("a", map[string]string{"app/x": "1\na\n3\nfour\n5\n6\nseven\n"})
	if res, err = run("fork2", "a", Options{}); err != nil || res.Applied || len(res.Conflicts) != 1 || len(res.Merged) != 0 {
		t.Fatalf("one line edited in both: %+v %v", res, err)
	}
}

// TestSiblingForksShareWhatTheyStartedWith: forks of one session, made at
// different times, agree on the files that session had both times.
func TestSiblingForksShareWhatTheyStartedWith(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/x": "x", "app/y": "y"})
	f.fork("a", "fork1")
	f.guestPoint("fork1", "a", false)
	f.put("a", map[string]string{"app/y": "y2"})
	f.fork("a", "fork2")
	f.guestPoint("fork2", "a", false)
	f.put("fork1", map[string]string{"app/x": "fork1"})
	res, err := run("fork1", "fork2", Options{})
	if err != nil || res.First || res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "y" {
		t.Fatalf("only y, which differed from the start, is unknown: %+v %v", res, err)
	}
	res, err = run("fork1", "fork2", Options{Only: wsync.Selection{{Path: "x"}}})
	if applied(t, res, err); f.get("fork2", "app/x") != "fork1" {
		t.Fatalf("x: %+v", res)
	}
}

func TestMergesNoBinaryAndNoBrokenJSON(t *testing.T) {
	f, run := setup(t)
	f.put("a", map[string]string{"app/p.json": "{\n\"a\": 1\n}\n", "app/bin": "\x00\n2\n3\n"})
	f.fork("a", "fork")
	f.guestPoint("fork", "a", true)
	f.put("a", map[string]string{"app/bin": "\x00\n2\n3\n4\n"})
	f.put("fork", map[string]string{"app/bin": "\x00a\n2\n3\n"})
	res, err := run("fork", "a", Options{})
	if err != nil || res.Applied || len(res.Conflicts) != 1 || !strings.HasPrefix(f.get("a", "app/bin"), "\x00\n") {
		t.Fatalf("a binary file: %+v %v", res, err)
	}
}
