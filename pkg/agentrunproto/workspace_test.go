// adr: 20261223080000
package agentrunproto_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

func keep() agentrunproto.KeepWorkspace {
	return agentrunproto.KeepWorkspace{MaxBytes: 1 << 20, MaxExtractedBytes: 4 << 20, MaxEntries: 100, HomePaths: []string{".codex/sessions"}}
}

func workspaceDirs(t *testing.T) agentrunproto.WorkspaceDirs {
	t.Helper()
	dir := t.TempDir()
	return agentrunproto.WorkspaceDirs{Work: filepath.Join(dir, "work"), Repo: filepath.Join(dir, "input", "repo"), Home: filepath.Join(dir, "home")}
}

func put(t *testing.T, dir, name, content string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func extractLimits(archive []byte) agentrunproto.Checkout {
	sum := sha256.Sum256(archive)
	return agentrunproto.Checkout{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(archive)), MaxExtractedBytes: 4 << 20, MaxEntries: 100}
}

// uid -1 leaves ownership alone, so the test needs no root.
const keepOwner = -1

func TestWorkspaceRoundTrip(t *testing.T) {
	from, to := workspaceDirs(t), workspaceDirs(t)
	put(t, from.Work, "notes/plan.md", "step 2", 0o640)
	put(t, from.Work, "run.sh", "#!/bin/sh\n", 0o755)
	put(t, from.Work, "output/report.md", "draft", 0o644)
	put(t, from.Work, "output/result.json", "{}", 0o644)
	put(t, from.Repo, "main.go", "package main // edited", 0o644)
	put(t, from.Home, ".codex/sessions/2026/a.jsonl", "{}", 0o600)
	put(t, from.Home, ".codex/plugins/big", "not a session", 0o600)
	if err := os.Symlink("notes/plan.md", filepath.Join(from.Work, "plan")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(from.Work, "outside")); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, p := range []string{filepath.Join(from.Work, "run.sh"), filepath.Join(from.Work, "notes")} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(from.Work, "notes"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(from.Work, "notes"), 0o755)
		_ = os.Chmod(filepath.Join(to.Work, "notes"), 0o755)
	})

	var archive bytes.Buffer
	session, err := agentrunproto.WriteWorkspace(&archive, from, keep(), map[string]bool{"work/output/result.json": true}, time.Now().Add(time.Minute))
	if err != nil || !session {
		t.Fatalf("write: session %v, %v", session, err)
	}
	// The guest has already created these when it restores.
	if err := os.MkdirAll(filepath.Join(to.Work, "output"), 0o755); err != nil {
		t.Fatal(err)
	}
	// So has the image: a link the archive holds too, and a file the earlier
	// run deleted.
	put(t, to.Work, "deleted/by-run", "image", 0o644)
	if err := os.Symlink("elsewhere", filepath.Join(to.Work, "plan")); err != nil {
		t.Fatal(err)
	}
	put(t, to.Home, ".codex/sessions/old.jsonl", "{}", 0o600)
	if err := agentrunproto.ExtractWorkspace(&archive, to, keepOwner, extractLimits(archive.Bytes()), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		filepath.Join(to.Work, "plan"):                         "step 2",
		filepath.Join(to.Work, "output/report.md"):             "draft",
		filepath.Join(to.Repo, "main.go"):                      "package main // edited",
		filepath.Join(to.Home, ".codex/sessions/2026/a.jsonl"): "{}",
	} {
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Errorf("%s: %q %v", p, got, err)
		}
	}
	for _, p := range []string{filepath.Join(to.Work, "output/result.json"), filepath.Join(to.Home, ".codex/plugins"), filepath.Join(to.Work, "deleted")} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was kept: %v", p, err)
		}
	}
	for name, mode := range map[string]os.FileMode{"run.sh": 0o755, "notes": 0o555} {
		info, err := os.Stat(filepath.Join(to.Work, name))
		if err != nil || info.Mode().Perm() != mode || !info.ModTime().Equal(old) {
			t.Errorf("%s: %v %v %v", name, info.Mode(), info.ModTime(), err)
		}
	}
	if link, err := os.Readlink(filepath.Join(to.Work, "outside")); err != nil || link != "/etc" {
		t.Errorf("symlink %q %v", link, err)
	}
}

func TestWorkspaceLimits(t *testing.T) {
	from := workspaceDirs(t)
	put(t, from.Work, "a", "12345", 0o644)
	put(t, from.Work, "b", "12345", 0o644)
	for name, tc := range map[string]struct {
		tune     func(*agentrunproto.KeepWorkspace)
		deadline time.Duration
		want     error
	}{
		"entries": {func(k *agentrunproto.KeepWorkspace) { k.MaxEntries = 1 }, time.Minute, agentrunproto.ErrWorkspaceTooLarge},
		"bytes":   {func(k *agentrunproto.KeepWorkspace) { k.MaxExtractedBytes = 9 }, time.Minute, agentrunproto.ErrWorkspaceTooLarge},
		"time":    {func(*agentrunproto.KeepWorkspace) {}, -time.Second, agentrunproto.ErrWorkspaceTimeout},
	} {
		k := keep()
		tc.tune(&k)
		if _, err := agentrunproto.WriteWorkspace(io.Discard, from, k, nil, time.Now().Add(tc.deadline)); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var archive bytes.Buffer
	if session, err := agentrunproto.WriteWorkspace(&archive, from, keep(), nil, time.Now().Add(time.Minute)); err != nil || session {
		t.Fatalf("a run without session files: %v %v", session, err)
	}
	if err := agentrunproto.ExtractWorkspace(bytes.NewReader(archive.Bytes()), workspaceDirs(t), keepOwner, extractLimits(archive.Bytes()),
		time.Now().Add(-time.Second)); !errors.Is(err, agentrunproto.ErrWorkspaceTimeout) {
		t.Errorf("extract past the deadline: %v", err)
	}
	small := extractLimits(archive.Bytes())
	small.MaxExtractedBytes = 9
	if err := agentrunproto.ExtractWorkspace(&archive, workspaceDirs(t), keepOwner, small, time.Now().Add(time.Minute)); !errors.Is(err, agentrunproto.ErrWorkspaceTooLarge) {
		t.Errorf("extract past the limit: %v", err)
	}
}

// A name that is not UTF-8 costs only that file, on the way out and, from an
// older guest's archive, on the way in.
func TestWorkspaceSkipsNamesThatAreNotUTF8(t *testing.T) {
	const bad = "caf\xe9"
	from := workspaceDirs(t)
	put(t, from.Work, "kept", "x", 0o644)
	if err := os.WriteFile(filepath.Join(from.Work, bad+".txt"), nil, 0o600); err != nil {
		t.Logf("this file system refuses the name: %v", err)
	} else if err := os.Mkdir(filepath.Join(from.Work, bad), 0o755); err != nil {
		t.Fatal(err)
	}
	var written, old bytes.Buffer
	if _, err := agentrunproto.WriteWorkspace(&written, from, keep(), nil, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(&old)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"work/" + bad, "work/kept"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Format: tar.FormatPAX}); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = tw.Close(), gz.Close()
	for _, archive := range [][]byte{written.Bytes(), old.Bytes()} {
		to := workspaceDirs(t)
		if err := agentrunproto.ExtractWorkspace(bytes.NewReader(archive), to, keepOwner, extractLimits(archive), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if left, err := os.ReadDir(to.Work); err != nil || len(left) != 1 || left[0].Name() != "kept" {
			t.Errorf("restored %v %v", left, err)
		}
	}
}

// A workspace is what a harness wrote, so its archive may try anything.
func TestWorkspaceStaysInsideItsDirectories(t *testing.T) {
	for name, entries := range map[string][]*tar.Header{
		"climbs out":        {{Name: "work/../../evil", Typeflag: tar.TypeReg}},
		"unknown directory": {{Name: "etc/passwd", Typeflag: tar.TypeReg}},
		"through a symlink": {{Name: "work/link", Typeflag: tar.TypeSymlink, Linkname: ".."}, {Name: "work/link/evil", Typeflag: tar.TypeReg}},
	} {
		var archive bytes.Buffer
		gz := gzip.NewWriter(&archive)
		tw := tar.NewWriter(gz)
		for _, h := range entries {
			h.Mode = 0o644
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		_, _ = tw.Close(), gz.Close()
		to := workspaceDirs(t)
		if err := agentrunproto.ExtractWorkspace(&archive, to, keepOwner, extractLimits(archive.Bytes()), time.Now().Add(time.Minute)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Lstat(filepath.Join(filepath.Dir(to.Work), "evil")); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
	}
}

func TestWorkspaceExchange(t *testing.T) {
	archive := make([]byte, 700<<10) // more than one frame
	_, _ = rand.Read(archive)
	sum := sha256.Sum256(archive)
	run := func(k *agentrunproto.KeepWorkspace, save func(io.Writer) (bool, error)) (agentrunproto.Result, []byte, error) {
		req := request()
		req.KeepWorkspace = k
		result, streamed, err, _ := exchange(t, req, func(_ context.Context, _ agentrunproto.Request, stdout, _ io.Writer, _ <-chan struct{}) (agentrunproto.Result, error) {
			_, _ = stdout.Write([]byte("hi"))
			return agentrunproto.Result{Status: agentrunproto.StatusTimedOut, SaveWorkspace: save}, nil
		}, nil)
		var got []byte
		for _, s := range streamed {
			if chunk, ok := strings.CutPrefix(s, agentrunproto.StreamWorkspace+":"); ok {
				got = append(got, chunk...)
			}
		}
		return result, got, err
	}
	whole := func(w io.Writer) (bool, error) { _, err := w.Write(archive); return true, err }
	k := keep()
	result, got, err := run(&k, whole)
	if err != nil || result.Status != agentrunproto.StatusTimedOut || !bytes.Equal(got, archive) || string(result.Stdout) != "hi" ||
		*result.Workspace != (agentrunproto.Workspace{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(archive)), Session: true}) {
		t.Fatalf("kept %+v, %d bytes, %v", result.Workspace, len(got), err)
	}
	// Failing to save never changes how the run ended.
	k.MaxBytes = 600 << 10
	for reason, save := range map[string]func(io.Writer) (bool, error){
		agentrunproto.WorkspaceTooLarge: whole,
		agentrunproto.WorkspaceTimeout:  func(io.Writer) (bool, error) { return false, agentrunproto.ErrWorkspaceTimeout },
		agentrunproto.WorkspaceFailed:   func(io.Writer) (bool, error) { return false, os.ErrPermission },
	} {
		if result, _, err := run(&k, save); err != nil || result.Status != agentrunproto.StatusTimedOut || *result.Workspace != (agentrunproto.Workspace{Reason: reason}) {
			t.Errorf("%s: %+v %v", reason, result.Workspace, err)
		}
	}
	// A run that did not ask gets none.
	if result, got, err := run(nil, whole); err != nil || result.Workspace != nil || len(got) != 0 {
		t.Errorf("unasked: %+v %d %v", result.Workspace, len(got), err)
	}
}

func TestWorkspaceKeysAndRequests(t *testing.T) {
	const acct, id = "11111111-2222-3333-4444-555555555555", "77777777-7777-7777-7777-777777777777"
	key := agentrunproto.WorkspaceImageKey(acct, id)
	image := agentrunproto.InputImageKey(acct, strings.Repeat("a", 64))
	archive := &agentrunproto.Checkout{SHA256: strings.Repeat("a", 64), Bytes: 1, MaxExtractedBytes: 1, MaxEntries: 1}
	fresh, restore, checkout := request(), request(), request()
	restore.Restore, checkout.Checkout = archive, archive
	rewind, steps := request(), *archive
	steps.Layers = 3
	rewind.Restore = &steps
	step := agentrunproto.RewindImageKey(acct, id, 2)
	for name, tc := range map[string]struct {
		req  agentrunproto.Request
		key  string
		want bool
	}{
		"fresh":                  {fresh, "", true},
		"fresh with a key":       {fresh, key, false},
		"restore":                {restore, key, true},
		"restore without a key":  {restore, "", false},
		"restore a checkout":     {restore, image, false},
		"restore another file":   {restore, agentrunproto.InputKeyPrefix + "workspaces/" + acct + "/../x.img", false},
		"restore a step":         {restore, step, false},
		"rewind":                 {rewind, step, true},
		"rewind to a workspace":  {rewind, key, false},
		"rewind to a checkpoint": {rewind, agentrunproto.CheckpointKey(acct, id, 1, 2), false},
		"rewind elsewhere":       {rewind, strings.Replace(step, "/2.img", "/../2.img", 1), false},
		"rewind to no step":      {rewind, strings.Replace(step, "/2.img", "/02.img", 1), false},
		"checkout":               {checkout, image, true},
		"checkout a workspace":   {checkout, key, false},
	} {
		if got := tc.req.ValidInputKey(tc.key, acct); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if rewind.ValidInputKey(step, id) {
		t.Error("another account's step accepted")
	}
	if restore.ValidInputKey(key, id) {
		t.Error("another account's workspace accepted")
	}
	k := keep()
	both, context, home := restore, fresh, fresh
	both.Checkout = archive
	context.Context, context.KeepWorkspace = &agentrunproto.Context{}, &k
	bad := keep()
	bad.HomePaths = []string{"../etc"}
	home.KeepWorkspace = &bad
	for name, req := range map[string]agentrunproto.Request{"restore and checkout": both, "context": context, "home path": home} {
		if err := req.Validate(); !errors.Is(err, agentrunproto.ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Every plan's workspace fits the input drive a preset snapshot has.
	for _, n := range api.AgentRunCheckpointsMaxBytes {
		if agentrunproto.InputImageBytes(n) > agentrunproto.InputDriveBytes {
			t.Errorf("%d bytes of checkpoints do not fit the input drive", n)
		}
	}
	for _, n := range api.AgentRunWorkspaceMaxBytes {
		if agentrunproto.InputImageBytes(n) > agentrunproto.InputDriveBytes {
			t.Errorf("%d bytes do not fit the input drive", n)
		}
	}
}
