package fcvm

// adr: 20261228053000 §3 and amendment 1 — files uploaded to a named volume,
// deleted or moved without a session. The node makes a copy of its own of the volume's newest version,
// changes the files in it with debugfs in the vmmd-guestdisk sandbox, and
// stores it as a new version. The copy then goes: no volume a session wrote
// on this node changes, and a write that fails leaves no trace. Where volumes
// load on demand, only the chunks debugfs reads are waited for.

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// SandboxVolumeEditPrefix starts the names of these copies in the volume
// store; one a crash left is deleted as vmmd starts.
const SandboxVolumeEditPrefix = "edit-"

// volumeEditUID owns a copy while debugfs writes it: just past the jail
// range, so it is no running VM's.
const volumeEditUID = JailUIDMax + 1

// Why an upload was left out of the version, for the customer.
const (
	volumeFileFull      = "the volume is full"
	volumeFileParent    = "a parent of this path is not a directory"
	volumeFileDirectory = "a directory is at this path"
	volumeFileDamaged   = "the volume's filesystem is damaged at this path"
	volumeFileMissing   = "nothing is at this path"
	volumeFileExists    = "something is already at the new path"
	volumeFileNotEmpty  = "the directory is not empty; delete it with recursive"
	volumeFileMoveDir   = "a directory can only be renamed within its parent directory"
	volumeFileTree      = "the directory holds more than 10,000 entries, more than 32 levels, a very long path or a name with a control character; delete parts of it first, or delete it in a session"
)

// SandboxVolumeFile is one change to a volume's files: an upload, whose bytes
// Read returns, or another of api.SandboxVolumeOperations.
type SandboxVolumeFile struct {
	UploadID string
	// Operation is an upload when empty.
	Operation string
	Path      string
	// ToPath is where a move takes Path.
	ToPath string
	// Recursive lets a delete take a directory that holds something.
	Recursive bool
	Mode      uint32
	Read      func(ctx context.Context) ([]byte, error)
}

// SandboxVolumeWrite writes Files over version BaseID of a volume ("" is an
// empty one) as version VersionID.
type SandboxVolumeWrite struct {
	AccountID, VolumeID string
	BaseID, VersionID   string
	SizeGB              int
	Files               []SandboxVolumeFile
}

// EnableFileWrites lets WriteFiles edit volumes with v's guest disk sandbox.
func (v *SandboxVolumes) EnableFileWrites(vmm *JailerVMM) { v.editor = vmm.guestDiskEditor }

// WriteFiles stores the version and returns the uploads left out of it and
// why. When none could be written it stores no version.
func (v *SandboxVolumes) WriteFiles(ctx context.Context, store storage.StorageBackend, w SandboxVolumeWrite) (b SandboxVolumeBackup, refused map[string]string, err error) {
	if store == nil || v.editor == nil {
		return b, nil, errors.New("fcvm: writing volume files needs a store and the guest disk sandbox")
	}
	scratch := SandboxVolumeEditPrefix + w.VersionID
	defer func() { err = errors.Join(err, v.Remove(w.AccountID, scratch)) }()
	refused = map[string]string{}
	var base *volbackup.Manifest
	for full := false; ; {
		if len(refused) == len(w.Files) {
			return b, refused, nil
		}
		if base, err = v.placeVolumeEdit(ctx, store, w, scratch); err != nil {
			return b, nil, err
		}
		stopped, err := v.writeVolumeFiles(ctx, w, scratch, refused)
		if err != nil {
			return b, nil, err
		}
		if stopped < 0 && len(refused) < len(w.Files) {
			break
		}
		if stopped < 0 {
			return b, refused, nil
		}
		// A file that did not fit left part of itself behind: start over
		// without it. If a second one does not fit either, the uploads after
		// it are not tried, up to a delete, which may make room again.
		refused[w.Files[stopped].UploadID] = volumeFileFull
		if full {
			for _, f := range w.Files[stopped+1:] {
				if f.Operation == api.SandboxVolumeDeleteFile {
					break
				}
				if refused[f.UploadID] == "" && (f.Operation == "" || f.Operation == api.SandboxVolumeUploadFile) {
					refused[f.UploadID] = volumeFileFull
				}
			}
		}
		full = true
	}
	p, err := v.PrepareBackup(w.AccountID, scratch, w.VersionID)
	if err != nil {
		return b, nil, err
	}
	// The copy's backup is the volume's version, later than the one it was
	// made from whichever node took that.
	p.SandboxID = w.VolumeID
	if base != nil {
		p.TakenAt = volbackup.TakenAfter(p.TakenAt, *base)
	}
	if b, err = p.Upload(ctx, store); err != nil {
		p.Discard()
		return b, nil, err
	}
	return b, refused, nil
}

// placeVolumeEdit makes scratch a fresh copy of the base version, which its
// backup compares with.
func (v *SandboxVolumes) placeVolumeEdit(ctx context.Context, store storage.StorageBackend, w SandboxVolumeWrite, scratch string) (*volbackup.Manifest, error) {
	if err := v.Remove(w.AccountID, scratch); err != nil {
		return nil, err
	}
	var base *volbackup.Manifest
	if w.BaseID != "" {
		m, err := volbackup.ReadManifest(ctx, store, w.AccountID, w.VolumeID, w.BaseID)
		if err != nil {
			return nil, err
		}
		base = &m
		path, err := v.RestoreBackupFrom(ctx, store, w.AccountID, w.VolumeID, scratch, w.BaseID)
		if err != nil {
			return nil, err
		}
		if _, ok := localManifest(path); !ok && !volumeLoading(path) {
			// Cloned from this node's copy: keep a base, so the backup reads
			// what changed and not the whole volume.
			clone := path + volumeBackupPendingInfix + m.ID
			if _, err := storage.CloneFile(clone, path); err == nil {
				if err := v.keepBackupBase(path, clone, m); err != nil {
					_ = os.Remove(clone)
				}
			}
		}
	}
	path, _, err := v.Ensure(ctx, w.AccountID, scratch, w.SizeGB)
	if err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(path, volumeEditUID, volumeEditUID); err != nil {
			return nil, fmt.Errorf("fcvm: own the volume copy: %w", err)
		}
	}
	return base, nil
}

// writeVolumeFiles writes the files not refused, adds to refused those that
// never can be, and returns the index of one that did not fit, or -1.
func (v *SandboxVolumes) writeVolumeFiles(ctx context.Context, w SandboxVolumeWrite, scratch string, refused map[string]string) (stopped int, err error) {
	path, err := v.Path(w.AccountID, scratch)
	if err != nil {
		return 0, err
	}
	ed, err := v.editor()
	if err != nil {
		return 0, err
	}
	// Asked first: what is loaded meanwhile may still have failed debugfs.
	loading := volumeLoading(path)
	img, err := ed.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, img.Close()) }()
	if _, err := img.Prepare(ctx); err != nil {
		return 0, fmt.Errorf("fcvm: replay the volume's journal: %w", err)
	}
	for i, f := range w.Files {
		if refused[f.UploadID] != "" {
			continue
		}
		err := changeVolumeFile(ctx, img, f)
		why := volumeFileRefusal(err)
		switch {
		case err == nil:
		case why != "":
			refused[f.UploadID] = why
		case errors.Is(err, guestdisk.ErrUnreadable) && !loading:
			refused[f.UploadID] = volumeFileDamaged
		case volumeFull(err):
			return i, nil
		default:
			// Among them an unreadable path in a copy that loads on demand: the
			// store may be away, and the volume sound.
			return 0, fmt.Errorf("fcvm: change volume file: %w", err)
		}
	}
	return -1, nil
}

func changeVolumeFile(ctx context.Context, img *guestdisk.Session, f SandboxVolumeFile) error {
	switch f.Operation {
	case "", api.SandboxVolumeUploadFile:
	case api.SandboxVolumeDeleteFile:
		return img.Remove(ctx, f.Path, f.Recursive)
	case api.SandboxVolumeMoveFile:
		return img.Move(ctx, f.Path, f.ToPath, sandboxVolumeOwnerUID, sandboxVolumeOwnerUID)
	case api.SandboxVolumeMakeDirectory:
		return img.Mkdir(ctx, f.Path, sandboxVolumeOwnerUID, sandboxVolumeOwnerUID)
	default:
		return fmt.Errorf("unknown operation %q", f.Operation)
	}
	data, err := f.Read(ctx)
	if err != nil {
		return fmt.Errorf("read upload %s: %w", f.UploadID, err)
	}
	return img.WriteFiles(ctx, []guestdisk.File{{Path: f.Path, Data: data, Mode: f.Mode & 0o777, UID: sandboxVolumeOwnerUID, GID: sandboxVolumeOwnerUID,
		Generation: max(crc32.ChecksumIEEE([]byte(f.UploadID)), 1)}})
}

// volumeFileRefusal is why a change can never be made, "" when it may be.
func volumeFileRefusal(err error) string {
	for _, r := range []struct {
		err error
		why string
	}{
		{guestdisk.ErrNotDirectory, volumeFileParent},
		{guestdisk.ErrIsDirectory, volumeFileDirectory},
		{guestdisk.ErrMissing, volumeFileMissing},
		{guestdisk.ErrExists, volumeFileExists},
		{guestdisk.ErrNotEmpty, volumeFileNotEmpty},
		{guestdisk.ErrMoveDirectory, volumeFileMoveDir},
		{guestdisk.ErrTree, volumeFileTree},
	} {
		if errors.Is(err, r.err) {
			return r.why
		}
	}
	return ""
}

// volumeFull recognises libext2fs's errors for no free block or inode.
func volumeFull(err error) bool { return strings.Contains(err.Error(), "Could not allocate") }
