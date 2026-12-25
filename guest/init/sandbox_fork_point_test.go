package main

// adr: 20261218140941 amendment 17 — a fork records the workspace it started
// with, leaving out what was written after the capture.

import (
	"os"
	"path"
	"path/filepath"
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
	return wsync.DecodeRecords(read(wsync.RecordFile), 1<<20), wsync.DecodeTexts(read(wsync.TextsFile))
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
		if points, texts = f.forkPoints(t); len(points) == 2 && points[0].ID != "mark" {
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
	if points[1].ID != "own" {
		t.Errorf("the source's own point is gone: %+v", points)
	}
	if string(texts[hash("a")]) != "a" || texts[hash("written in the fork")] != nil {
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
	t.Cleanup(func() { clockBeforeRestore.Store(0) })
	now := time.Now()
	noteRestoreClock(now, now.Add(-time.Hour).UnixNano())
	if got := time.Unix(0, clockBeforeRestore.Load()); !got.Before(now.Add(-time.Hour)) {
		t.Errorf("a clock stepped back leaves %s, not before the files written since", got)
	}
	proc := t.TempDir()
	add := func(pid, cmdline string) {
		if err := os.MkdirAll(filepath.Join(proc, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, pid, "cmdline"), []byte(cmdline), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	add("2", "") // a kernel thread
	add("self", "init")
	if otherProcesses(proc) {
		t.Error("a kernel thread counted as a program")
	}
	add("77", "server\x00")
	if !otherProcesses(proc) || !otherProcesses(filepath.Join(proc, "none")) {
		t.Error("a program, or an unreadable list of them, did not count")
	}
}
