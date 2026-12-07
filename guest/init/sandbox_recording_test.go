package main

// adr: 20261201081510 §4 — a browser recording's segments are archived from
// their own area outside the workspace, and a path never leaves it.

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxArchiveBrowserRecordingArea(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.recordingArea = filepath.Join(filepath.Dir(f.workspace), "run", "faas", "browser-recording")
	if err := f.srv.ensureArea(f.srv.recordingArea); err != nil {
		t.Fatal(err)
	}
	seg := filepath.Join(f.srv.recordingArea, "segments", "000001")
	if err := os.MkdirAll(seg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seg, "events.jsonl"), []byte(`{"t":0,"type":"navigate"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var created sandboxproto.ArchiveResult
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Area: sandboxproto.AreaBrowserRecording, Path: "segments/000001",
		MaxBytes: 1 << 20}, nil, nil).decode(t, &created)
	if created.Entries < 1 || created.Bytes == 0 {
		t.Fatalf("segment archive %+v", created)
	}
	outside := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Area: sandboxproto.AreaBrowserRecording, Path: "../browser-profile", MaxBytes: 1 << 20}
	if r := f.call(t, outside, nil, nil); r.code() != sandboxproto.CodeOutsideWorkspace {
		t.Fatalf("an archive outside the recording area: %v", r.err)
	}
}

// adr: 20261128180713 §2 — both browser areas exist from boot. A session
// with a new profile loads nothing into its area, and gregale-browser,
// running as the session's user, could not make it under root-owned
// /run/faas to save the profile (prod, 2026-12-06: EACCES, 0-byte profile).
func TestSandboxBrowserAreasExistFromBoot(t *testing.T) {
	f := newSandboxFixture(t)
	run := filepath.Join(filepath.Dir(f.workspace), "run", "faas")
	f.srv.recordingArea = filepath.Join(run, "browser-recording")
	f.srv.profileArea = filepath.Join(run, "browser-profile")
	f.srv.ensureBrowserAreas(slog.New(slog.DiscardHandler))
	for _, dir := range []string{f.srv.recordingArea, f.srv.profileArea} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s after boot: %v, %v", dir, info, err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("%s mode %o, want 0700", dir, perm)
		}
	}
}
