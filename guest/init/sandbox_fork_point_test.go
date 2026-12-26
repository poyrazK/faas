package main

// adr: 20261218140941 amendment 17 — a fork records the workspace it started
// with, leaving out what was written after the capture.

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func (f *sandboxFixture) forkPoints(t *testing.T) ([]wsync.Record, map[string][]byte) {
	t.Helper()
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(f.workspace, wsync.ForkRecordDir, name))
		if err != nil {
			return nil
		}
		return data
	}
	return wsync.DecodeRecords(read(wsync.RecordFile), wsync.RecordLimits{Entries: 100, Bytes: 1 << 20}, nil), wsync.DecodeTexts(read(wsync.TextsFile))
}

func TestForkedRecordsTheWorkspace(t *testing.T) {
	f := newSandboxFixture(t)
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(f.workspace, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const source, first = "6f1c1c0e-1111-4222-8333-944444444444", "6f1c1c0e-1111-4222-8333-955555555555"
	hash := func(text string) string { return wsync.HashText([]byte(text)) }
	write("app/a", "a")
	write("app/.gitignore", "*.log\n")
	write("app/x.log", "skipped")
	write("app/late", "late")
	// What the source brought along: its own fork point, and a client's mark
	// of it from before this fork.
	mark, err := wsync.EncodeRecords([]wsync.Record{
		{ID: "mark", SandboxID: source, Entries: []wsync.Entry{{Path: "app/late", Type: wsync.TypeFile, Hash: hash("late")}, {Path: "app/a", Type: wsync.TypeFile, Hash: hash("older")}}},
		{ID: "own", SandboxID: first},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(path.Join(wsync.ForkRecordDir, wsync.RecordFile), string(mark))
	time.Sleep(30 * time.Millisecond)
	captured := time.Now()
	f.srv.captureClock = func() (time.Time, bool) { return captured, true }
	time.Sleep(30 * time.Millisecond)
	write("app/late", "written in the fork")

	f.call(t, sandboxproto.Request{Op: sandboxproto.OpForked, ForkedFrom: source}, nil, nil).decode(t, &sandboxproto.ForkedResult{})
	var points []wsync.Record
	var texts map[string][]byte
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if points, texts = f.forkPoints(t); len(points) == 3 && points[0].ID != "mark" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("points = %+v", points)
		}
	}
	idx := wsync.NewIndex(points[0].Entries)
	if points[0].SandboxID != source || len(idx) != 3 || idx["app/a"].Hash != hash("a") || idx["app/late"].Hash != hash("late") {
		t.Errorf("the point = %+v, want app/a as it was, app/late as the client's mark has it, and .gitignore", points[0])
	}
	if points[1].ID != "mark" || points[2].ID != "own" {
		t.Errorf("a mark other forks may hold, or the source's own point, is gone: %+v", points)
	}
	if data, err := os.ReadFile(filepath.Join(f.workspace, wsync.ForkRecordDir, ".gitignore")); err != nil || string(data) != "*\n" {
		t.Errorf("git would add the record: %q %v", data, err)
	}
	if string(texts[hash("a")]) != "a" || texts[hash("written in the fork")] != nil {
		t.Errorf("texts = %q", texts)
	}
}

// TestForkPointSaysWhatItDoesNotKnow: with no mark, what was written since the
// capture, and the directories that changed, are unknown; a secret's contents
// are not kept, nor are texts that nothing lists any more.
func TestForkPointSaysWhatItDoesNotKnow(t *testing.T) {
	f := newSandboxFixture(t)
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(f.workspace, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := wsync.EncodeTexts(map[string][]byte{wsync.HashText([]byte("stale")): []byte("stale")})
	if err != nil {
		t.Fatal(err)
	}
	write(path.Join(wsync.ForkRecordDir, wsync.TextsFile), string(stale))
	for _, name := range []string{"app/a", "app/late", "app/gone", "lib/b", ".env"} {
		write(name, name)
	}
	if err := os.Mkdir(filepath.Join(f.workspace, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	captured := time.Now()
	time.Sleep(30 * time.Millisecond)
	if err := os.Mkdir(filepath.Join(f.workspace, "app/made"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("app/late", "written in the fork")
	if err := os.Remove(filepath.Join(f.workspace, "app/gone")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.srv.recordForkPoint(t.Context(), "6f1c1c0e-1111-4222-8333-944444444444", captured); err != nil {
		t.Fatal(err)
	}
	points, texts := f.forkPoints(t)
	if len(points) != 1 {
		t.Fatalf("points = %+v", points)
	}
	idx := wsync.NewIndex(points[0].Entries)
	if len(idx) != 3 || idx["app/a"].Hash == "" || idx["lib/b"].Hash == "" || idx[".env"].Hash == "" {
		t.Errorf("entries = %+v", points[0].Entries)
	}
	if !slices.Equal(points[0].Unknown, []string{"app/late"}) || !slices.Equal(points[0].UnknownDirs, []string{"app", "app/made"}) {
		t.Errorf("unknown = %v, directories %v", points[0].Unknown, points[0].UnknownDirs)
	}
	if !slices.Equal(points[0].Dirs, []string{"empty"}) {
		t.Errorf("empty directories = %v, want none made since", points[0].Dirs)
	}
	if len(texts) != 2 || texts[wsync.HashText([]byte(".env"))] != nil {
		t.Errorf("texts = %q", texts)
	}
}

// TestForkedWithoutACaptureClock: a session that was not restored records
// nothing rather than a state it cannot date.
func TestForkedWithoutACaptureClock(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.captureClock = func() (time.Time, bool) { return time.Time{}, false }
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpForked, ForkedFrom: "6f1c1c0e-1111-4222-8333-944444444444"}, nil, nil).decode(t, &sandboxproto.ForkedResult{})
	if points, _ := f.forkPoints(t); points != nil {
		t.Fatalf("points = %+v", points)
	}
}

func TestCaptureClock(t *testing.T) {
	t.Cleanup(func() { clockBeforeRestore.Store(0); lastProgramExit.Store(0) })
	if _, ok := captureClock(); ok {
		t.Error("a guest that was not restored has a capture clock")
	}
	now := time.Now()
	noteRestoreClock(now, now.Add(-time.Hour).UnixNano())
	if got := time.Unix(0, clockBeforeRestore.Load()); !got.Before(now.Add(-time.Hour)) {
		t.Errorf("a clock stepped back leaves %s, not before the files written since", got)
	}
	proc := t.TempDir()
	add := func(pid, stat string) {
		if err := os.MkdirAll(filepath.Join(proc, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, pid, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	add("2", "2 (kthreadd) S 0 0 0 0 -1 2129984 0 0")
	add("9", "9 (kworker/0:1) x) I 2 0 0 0 -1 69238880 0 0")
	add("self", "1 (init) S 0 1 1 0 -1 4194560 0 0")
	noteRestoreClock(now, now.Add(time.Hour).UnixNano())
	check := func(name string, want time.Time) {
		t.Helper()
		if got, ok := captureClockIn(proc); !ok || !got.Equal(want) {
			t.Errorf("%s: the clock is %s, want %s", name, got, want)
		}
	}
	quiet := time.Unix(0, now.UnixNano())
	busy := quiet.Add(-forkPointMargin)
	check("only the kernel's threads run", quiet)
	lastProgramExit.Store(now.Add(-time.Millisecond).UnixNano())
	check("a program ended before the restore", quiet)
	lastProgramExit.Store(now.Add(time.Hour).UnixNano())
	check("a program ended after the restore", busy)
	lastProgramExit.Store(0)
	add("77", "77 (a) S 2 0 0 0 -1 2129984 0) S 1 77 77 0 -1 4194304 0 0")
	check("a program runs", busy)
	if !otherProcesses(filepath.Join(proc, "none")) {
		t.Error("an unreadable list of programs did not count")
	}
}
