package agentrunproto

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// A run that started from a commit saves only what changed since that
// commit's archive was unpacked (ADR-20261224211500 amendment 3), in its first
// checkpoint and in the workspace it leaves. Such an archive is restored over
// the commit archive, which comes before it on the input drive;
// Checkout.CheckoutBytes says how long that one is.

// SinceCheckoutEnv is "1" for a run that is to save only what changed since
// its checkout. It is not a request field, which a guest from before it would
// refuse: that one saves everything, and says so.
const SinceCheckoutEnv = "GREGALE_SAVE_SINCE_CHECKOUT"

// checkoutRecord marks the first entry of an archive that holds only what
// changed since a checkout. A guest from before it knows no directory
// "checkout" and refuses the archive, so it never restores half a workspace.
const (
	checkoutRecord = "GREGALE.checkout"
	checkoutEntry  = "checkout/changes"
)

func writeCheckoutMarker(tw *tar.Writer) error {
	if err := tw.WriteHeader(&tar.Header{Name: checkoutEntry, Typeflag: tar.TypeReg, Format: tar.FormatPAX,
		PAXRecords: map[string]string{checkoutRecord: "1"}}); err != nil {
		return fmt.Errorf("agentrunproto: mark the archive: %w", err)
	}
	return nil
}

// ScanCheckout returns the state of a checkout that was just unpacked, for
// WriteWorkspaceChanges to leave out what is still as it was. Nothing may
// have changed it yet.
func ScanCheckout(dirs WorkspaceDirs, k KeepWorkspace, skip map[string]bool, deadline time.Time) (*WorkspaceState, error) {
	time.Sleep(FreshWindow) // files newer than that count as changed at the next scan
	s := workspaceScan{limits: k, skip: skip, deadline: deadline, since: &WorkspaceState{}, fresh: time.Now().Add(-FreshWindow).UnixNano(),
		now: &WorkspaceState{entries: map[string]entryState{}, checkout: true}}
	defer s.close()
	if err := s.tree(dirs.Own().Repo, WorkspaceRepo, "."); err != nil {
		return nil, err
	}
	return s.now, nil
}

// ExtractCheckoutChanges unpacks the commit archive at the start of archive
// into dirs.Repo, then applies the workspace archives after it, as
// ExtractWorkspace does. With k it also returns the checkout's state between
// the two, so the run can save what changed since the same commit; a checkout
// past the limits in k has none.
func ExtractCheckoutChanges(archive io.Reader, dirs WorkspaceDirs, uid int, c Checkout, k *KeepWorkspace, skip map[string]bool, deadline time.Time) (*WorkspaceState, error) {
	commit := io.LimitReader(&deadlineReader{archive, deadline}, c.CheckoutBytes)
	c.KeepTimes = true
	if err := extractCheckout(commit, dirs.Repo, c, nil, dirs.Upper != nil); err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, commit); err != nil { // up to the first workspace archive
		return nil, fmt.Errorf("agentrunproto: read checkout: %w", err)
	}
	if err := ChownTree(dirs.Own().Repo, dirs.Repo, uid); err != nil {
		return nil, err
	}
	var state *WorkspaceState
	if k != nil {
		state, _ = ScanCheckout(dirs, *k, skip, deadline) // without it the run saves everything
	}
	return state, ExtractWorkspace(archive, dirs, uid, c, deadline)
}

// ChownTree gives dir and what listed holds of it to uid. The two differ when
// dir is an overlay: giving away all of dir would copy every file of the setup
// image up to the run's disk.
func ChownTree(listed, dir string, uid int) error {
	err := filepath.WalkDir(listed, func(p string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(listed, p)
		if err != nil {
			return err
		}
		return os.Lchown(filepath.Join(dir, rel), uid, uid)
	})
	if err != nil {
		return fmt.Errorf("agentrunproto: chown checkout: %w", err)
	}
	return nil
}
