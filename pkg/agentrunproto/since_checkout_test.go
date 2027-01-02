// adr: 20261224211500 amendment 3
package agentrunproto_test

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

// checkedOutRun is a run whose checkout was just unpacked, and what it saves.
type checkedOutRun struct {
	layers
	commit []byte
	start  *agentrunproto.WorkspaceState
}

func deadline() time.Time { return time.Now().Add(time.Minute) }

func startFromCommit(t *testing.T) *checkedOutRun {
	t.Helper()
	big := make([]byte, 300<<10)
	_, _ = rand.Read(big)
	r := &checkedOutRun{layers: layers{dirs: workspaceDirs(t)}, commit: commitArchive(t,
		entry{name: "app-1/", typ: tar.TypeDir},
		entry{name: "app-1/big", body: string(big), typ: tar.TypeReg, mode: 0o644},
		entry{name: "app-1/bin/run", body: "#!/bin/sh", typ: tar.TypeReg, mode: 0o755},
		entry{name: "app-1/old/gone", body: "x", typ: tar.TypeReg, mode: 0o644},
		entry{name: "app-1/link", link: "big", typ: tar.TypeSymlink},
		entry{name: "app-1/edited", body: "before", typ: tar.TypeReg, mode: 0o644})}
	c := extractLimits(r.commit)
	c.KeepTimes = true
	k := keep()
	var err error
	if err = agentrunproto.ExtractCheckout(bytes.NewReader(r.commit), r.dirs.Repo, c); err == nil {
		r.start, err = agentrunproto.ScanCheckout(r.dirs, k, nil, deadline())
	}
	if err != nil {
		t.Fatal(err)
	}
	r.state = r.start
	return r
}

func (r *checkedOutRun) change(t *testing.T, name, body string) {
	t.Helper()
	p := filepath.Join(filepath.Dir(r.dirs.Repo), name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644)); err != nil {
		t.Fatal(err)
	}
}

// over is the drive of a run that goes on from archives, and its limits.
func (r *checkedOutRun) over(archives ...[]byte) ([]byte, agentrunproto.Checkout) {
	drive := append(bytes.Clone(r.commit), bytes.Join(archives, nil)...)
	c := extractLimits(drive)
	c.Layers, c.CheckoutBytes = len(archives), int64(len(r.commit))
	return drive, c
}

// sameTree compares workspaces, all but the times of directories: one of the
// checkout that did not change is as old as the restore. It names what differs.
func sameTree(t *testing.T, name string, got, want map[string]string) {
	t.Helper()
	without := func(entry string) string {
		if fields := strings.Fields(entry); len(fields) > 0 && strings.HasPrefix(fields[0], "d") {
			return fields[0]
		}
		return entry
	}
	for p := range want {
		if without(got[p]) != without(want[p]) {
			t.Errorf("%s: %s is %.60q, want %.60q", name, p, got[p], want[p])
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("%s: %s should be gone", name, p)
		}
	}
}

func TestSaveOnlyWhatChangedSinceTheCheckout(t *testing.T) {
	r := startFromCommit(t)
	repo := filepath.Base(r.dirs.Repo)
	r.take(t)
	r.change(t, repo+"/edited", "after!") // the same size
	r.change(t, repo+"/new/file", "new")
	r.change(t, filepath.Base(r.dirs.Work)+"/notes", "n")
	if err := os.RemoveAll(filepath.Join(r.dirs.Repo, "old")); err != nil {
		t.Fatal(err)
	}
	r.take(t)
	var workspace bytes.Buffer // what the run leaves
	if _, err := agentrunproto.WriteWorkspaceChanges(&workspace, r.dirs, keep(), nil, r.start, deadline()); err != nil {
		t.Fatal(err)
	}
	for i, a := range append(r.archives, workspace.Bytes()) {
		if len(a) > 10<<10 {
			t.Errorf("archive %d is %d bytes; want no unchanged files in it", i, len(a))
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(r.dirs.Repo, "bin"), old, old); err != nil {
		t.Fatal(err)
	}
	want := tree(t, r.dirs)

	for name, archives := range map[string][][]byte{"steps": r.archives, "workspace": {workspace.Bytes()}} {
		drive, c := r.over(archives...)
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		// The next run saves what changed since the same commit, so it can be
		// gone on from in turn.
		next, k := workspaceDirs(t), keep()
		state, err := agentrunproto.ExtractCheckoutChanges(bytes.NewReader(drive), next, keepOwner, c, &k, nil, deadline())
		if err != nil || state == nil {
			t.Fatalf("%s: %v, state %v", name, err, state)
		}
		sameTree(t, name, tree(t, next), want)
		at := func(dir string) time.Time {
			info, err := os.Stat(filepath.Join(dir, "big"))
			if err != nil {
				t.Fatal(err)
			}
			return info.ModTime()
		}
		if !at(next.Repo).Equal(at(r.dirs.Repo)) {
			t.Errorf("%s: an unchanged file is from %v, was from %v", name, at(next.Repo), at(r.dirs.Repo))
		}
		var again bytes.Buffer
		if _, err := agentrunproto.WriteWorkspaceChanges(&again, next, k, nil, state, deadline()); err != nil || again.Len() > 10<<10 {
			t.Fatalf("%s: the next run saves %d bytes, %v", name, again.Len(), err)
		}
		drive, c = r.over(again.Bytes())
		third := workspaceDirs(t)
		if _, err := agentrunproto.ExtractCheckoutChanges(bytes.NewReader(drive), third, keepOwner, c, nil, nil, deadline()); err != nil {
			t.Fatal(err)
		}
		sameTree(t, name+", the run after the next", tree(t, third), want)
	}
}

// Changes without their checkout, and a whole workspace over one, are refused:
// either would leave files missing or files that were deleted.
func TestChangesAndCheckoutBelongTogether(t *testing.T) {
	r := startFromCommit(t)
	r.take(t)
	if err := agentrunproto.ExtractWorkspace(bytes.NewReader(r.archives[0]), workspaceDirs(t), keepOwner, extractLimits(r.archives[0]), deadline()); !errors.Is(err, agentrunproto.ErrInputDrive) {
		t.Errorf("changes without their checkout: %v", err)
	}
	var whole bytes.Buffer
	if _, err := agentrunproto.WriteWorkspace(&whole, r.dirs, keep(), nil, deadline()); err != nil {
		t.Fatal(err)
	}
	drive, c := r.over(whole.Bytes())
	if _, err := agentrunproto.ExtractCheckoutChanges(bytes.NewReader(drive), workspaceDirs(t), keepOwner, c, nil, nil, deadline()); !errors.Is(err, agentrunproto.ErrInputDrive) {
		t.Errorf("a whole workspace over a checkout: %v", err)
	}
	c.CheckoutBytes = c.Bytes
	if err := c.Validate(); !errors.Is(err, agentrunproto.ErrInvalidRequest) {
		t.Errorf("a drive that is all checkout: %v", err)
	}
	// A checkout past the run's own limits is saved whole.
	k := keep()
	k.MaxEntries = 1
	if state, err := agentrunproto.ScanCheckout(r.dirs, k, nil, deadline()); state != nil || !errors.Is(err, agentrunproto.ErrWorkspaceTooLarge) {
		t.Errorf("scan past the limits: %v, %v", state, err)
	}
	if _, err := agentrunproto.WriteWorkspaceChanges(io.Discard, r.dirs, keep(), nil, r.start, time.Now()); !errors.Is(err, agentrunproto.ErrWorkspaceTimeout) {
		t.Errorf("past the deadline: %v", err)
	}
}
