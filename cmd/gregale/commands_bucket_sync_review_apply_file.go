package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/google/uuid"
)

const bucketSyncReviewWorkPrefix = ".gregale-sync-review-"

var errBucketSyncReviewConflict = errors.New("recovery conflict")

type bucketSyncReviewFileJournal struct {
	ID    string `json:"id"`
	Phase string `json:"phase"`
}

type bucketSyncReviewedReplacement struct {
	path           string
	before, after  bucketSyncFileFingerprint
	priorApplyWork string
}

type bucketSyncReviewedFile struct {
	replacement           bucketSyncReviewedReplacement
	restore, backup, work *os.Root
	name, workName        string
}

func applyBucketSyncReviewedFile(ctx context.Context, roots bucketSyncReviewApplyRoots, replacement bucketSyncReviewedReplacement, checkpoint string) error {
	parentPath, name := path.Dir(replacement.path), path.Base(replacement.path)
	restore, err := openBucketSyncPullDirectory(roots.restore, parentPath, false)
	if err != nil {
		return bucketSyncReviewPathError("restore directory", err)
	}
	defer closeBucketResource(restore)
	backup, err := openBucketSyncPullDirectory(roots.backup, parentPath, true)
	if err != nil {
		return bucketSyncReviewPathError("backup directory", err)
	}
	defer closeBucketResource(backup)
	file := bucketSyncReviewedFile{replacement: replacement, restore: restore, backup: backup, name: name}
	var journal bucketSyncReviewFileJournal
	err = readBucketSyncCheckpoint(checkpoint, &journal)
	if errors.Is(err, fs.ErrNotExist) {
		journal = bucketSyncReviewFileJournal{ID: uuid.NewString(), Phase: "preparing"}
		if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	file.workName = bucketSyncReviewWorkPrefix + journal.ID
	if !validBucketUploadID(journal.ID) || file.workName == name {
		return errors.New("invalid recovery apply journal")
	}
	switch journal.Phase {
	case "completed":
		if err := file.verifyCompleted(ctx); err != nil {
			return err
		}
		if work, err := openArtifactTaskDirectory(restore, file.workName); err == nil {
			file.work = work
			file.cleanup()
			_ = work.Close()
		}
		return nil
	case "preparing":
		if err := file.verifyOriginal(ctx); err != nil {
			return err
		}
		if _, err := backup.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				return fmt.Errorf("%w: backup path is occupied", errBucketSyncReviewConflict)
			}
			return err
		}
		if err := file.verifyDisplacedLinkCount(restore, 1); err != nil {
			return err
		}
		if err := restore.Mkdir(file.workName, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	case "prepared":
	default:
		return errors.New("invalid recovery apply journal phase")
	}
	work, err := openArtifactTaskDirectory(restore, file.workName)
	if err != nil {
		return err
	}
	defer closeBucketResource(work)
	file.work = work
	if info, err := work.Stat("."); err != nil || info.Mode().Perm()&0077 != 0 {
		return errors.New("recovery staging directory must be private")
	}
	if journal.Phase == "preparing" {
		if err := file.prepare(ctx, roots.candidates); err != nil {
			return err
		}
		journal.Phase = "prepared"
		if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
			return err
		}
	}
	installed := bucketSyncSameReviewFile(restore, name, work, "verified")
	if !installed {
		if err := file.install(ctx, roots.candidates); err != nil {
			return err
		}
	}
	if err := file.finish(ctx); err != nil {
		return err
	}
	journal.Phase = "completed"
	if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
		return err
	}
	file.cleanup()
	return nil
}

func (file bucketSyncReviewedFile) prepare(ctx context.Context, candidates *os.Root) error {
	if candidates == nil {
		return fmt.Errorf("%w: reviewed replacement source is missing", errBucketSyncReviewConflict)
	}
	for _, name := range []string{"replacement", "verified"} {
		if err := file.work.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	staged, err := file.work.OpenFile("replacement", os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	local := bucketSyncLocalFile{Path: file.replacement.path, SizeBytes: file.replacement.after.SizeBytes, SHA256: file.replacement.after.SHA256}
	_, err = copyBucketSyncSource(ctx, candidates, local, staged)
	if err != nil {
		_ = staged.Close()
		return bucketSyncReviewPathError("reviewed replacement source", err)
	}
	info, err := file.restore.Lstat(file.name)
	if err == nil && !info.Mode().IsRegular() {
		err = errBucketSyncSourceChanged
	}
	if err == nil {
		err = staged.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = staged.Sync()
	}
	if closeErr := staged.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return bucketSyncReviewPathError("reviewed local file", err)
	}
	if err := file.work.Link("replacement", "verified"); err != nil {
		return err
	}
	return file.syncWork()
}

func (file bucketSyncReviewedFile) install(ctx context.Context, candidates *os.Root) error {
	if !bucketSyncSameReviewFile(file.work, "replacement", file.work, "verified") {
		return fmt.Errorf("%w: recovery staging files differ", errBucketSyncReviewConflict)
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, file.work, "replacement", file.replacement.after, "staged replacement"); err != nil {
		return err
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, candidates, file.replacement.path, file.replacement.after, "reviewed replacement source"); err != nil {
		return err
	}
	if err := file.verifyOriginal(ctx); err != nil {
		return err
	}
	if _, err := file.backup.Lstat(file.name); errors.Is(err, fs.ErrNotExist) {
		if err := file.verifyDisplacedLinkCount(file.restore, 1); err != nil {
			return err
		}
		err = bucketSyncReviewFileOperation(file.restore, file.backup, file.name, file.name, linkBucketSyncReviewBackup)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			if errors.Is(err, syscall.EXDEV) {
				return errors.New("recovery backups must be on the same filesystem as the restored files")
			}
			return err
		}
	} else if err != nil {
		return err
	}
	if !bucketSyncSameReviewFile(file.restore, file.name, file.backup, file.name) {
		return fmt.Errorf("%w: backup path is occupied or the local file changed", errBucketSyncReviewConflict)
	}
	if err := syncBucketSyncPullDirectory(file.backup); err != nil {
		return err
	}
	if err := file.verifyOriginal(ctx); err != nil {
		return err
	}
	// The live path, backup and any journaled apply link account for this inode.
	if err := file.verifyDisplacedLinkCount(file.backup, 2); err != nil {
		return err
	}
	if !file.directoriesMatch() {
		return fmt.Errorf("%w: restore or backup directory moved during apply", errBucketSyncReviewConflict)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return file.swap()
}

func (file bucketSyncReviewedFile) finish(ctx context.Context) error {
	if !bucketSyncSameReviewFile(file.restore, file.name, file.work, "verified") {
		return fmt.Errorf("%w: destination changed during replacement. Recovery files remain in %q", errBucketSyncReviewConflict, file.work.Name())
	}
	if !bucketSyncSameReviewFile(file.work, "replacement", file.backup, file.name) {
		return file.undoSwap(ctx, "the displaced file changed during replacement")
	}
	if !file.directoriesMatch() {
		return file.undoSwap(ctx, "the restore or backup directory moved during apply")
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, file.backup, file.name, file.replacement.before, "displaced file backup"); err != nil {
		// A late edit to the old inode appears in both the backup and work
		// paths. Restore it when the newly installed candidate is intact.
		if errors.Is(err, errBucketSyncReviewConflict) {
			return file.undoSwap(ctx, "the displaced file no longer matches the review")
		}
		return err
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, file.restore, file.name, file.replacement.after, "installed replacement"); err != nil {
		return err
	}
	// After the swap, the work path takes the place of the live path.
	if err := file.verifyDisplacedLinkCount(file.backup, 2); err != nil {
		if errors.Is(err, errBucketSyncReviewConflict) {
			return file.undoSwap(ctx, "the displaced file has unexpected hard links")
		}
		return err
	}
	return file.syncWork()
}

func (file bucketSyncReviewedFile) undoSwap(ctx context.Context, reason string) error {
	if err := verifyBucketSyncReviewFingerprint(ctx, file.restore, file.name, file.replacement.after, "installed replacement"); err == nil &&
		bucketSyncSameReviewFile(file.restore, file.name, file.work, "verified") {
		if err := file.swap(); err == nil {
			return fmt.Errorf("%w: %s. The displaced path was restored", errBucketSyncReviewConflict, reason)
		}
	}
	return fmt.Errorf("%w: %s. Recovery files remain in %q", errBucketSyncReviewConflict, reason, file.work.Name())
}

func (file bucketSyncReviewedFile) verifyOriginal(ctx context.Context) error {
	return verifyBucketSyncReviewFingerprint(ctx, file.restore, file.name, file.replacement.before, "reviewed local file")
}

func (file bucketSyncReviewedFile) verifyCompleted(ctx context.Context) error {
	if err := verifyBucketSyncReviewFingerprint(ctx, file.backup, file.name, file.replacement.before, "displaced file backup"); err != nil {
		return err
	}
	return verifyBucketSyncReviewFingerprint(ctx, file.restore, file.name, file.replacement.after, "installed replacement")
}

func (file bucketSyncReviewedFile) swap() error {
	if err := bucketSyncReviewFileOperation(file.restore, file.work, file.name, "replacement", swapBucketSyncReviewFiles); err != nil {
		return err
	}
	return file.syncWork()
}

func (file bucketSyncReviewedFile) syncWork() error {
	return errors.Join(syncBucketSyncPullDirectory(file.work), syncBucketSyncPullDirectory(file.restore))
}

func (file bucketSyncReviewedFile) directoriesMatch() bool {
	for _, root := range []*os.Root{file.restore, file.backup} {
		opened, openErr := root.Stat(".")
		current, statErr := os.Lstat(root.Name())
		if openErr != nil || statErr != nil || !current.IsDir() || !os.SameFile(opened, current) {
			return false
		}
	}
	return true
}

func (file bucketSyncReviewedFile) cleanup() {
	if bucketSyncSameReviewFile(file.work, "replacement", file.backup, file.name) {
		_ = file.work.Remove("replacement")
	}
	if bucketSyncSameReviewFile(file.work, "verified", file.restore, file.name) {
		_ = file.work.Remove("verified")
	}
	_ = file.restore.Remove(file.workName)
}

func bucketSyncSameReviewFile(first *os.Root, firstName string, second *os.Root, secondName string) bool {
	a, firstErr := first.Lstat(firstName)
	b, secondErr := second.Lstat(secondName)
	return firstErr == nil && secondErr == nil && a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b)
}

func (file bucketSyncReviewedFile) verifyDisplacedLinkCount(root *os.Root, expected uint64) error {
	info, err := root.Lstat(file.name)
	if err != nil {
		return bucketSyncReviewPathError("displaced file", err)
	}
	if name := file.replacement.priorApplyWork; name != "" {
		// A completed apply can leave its verified staging link if it exits
		// before cleanup. Rollback can preserve that inode safely.
		if work, err := openArtifactTaskDirectory(file.restore, name); err == nil {
			defer closeBucketResource(work)
			dir, dirErr := work.Stat(".")
			alias, aliasErr := work.Lstat("verified")
			if dirErr == nil && dir.Mode().Perm()&0077 == 0 && aliasErr == nil && os.SameFile(info, alias) {
				expected++
			}
		}
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || uint64(stat.Nlink) != expected {
		return fmt.Errorf("%w: displaced file has unexpected hard links", errBucketSyncReviewConflict)
	}
	return nil
}

func verifyBucketSyncReviewFingerprint(ctx context.Context, root *os.Root, name string, expected bucketSyncFileFingerprint, subject string) error {
	local := bucketSyncLocalFile{Path: name, SizeBytes: expected.SizeBytes, SHA256: expected.SHA256}
	return bucketSyncReviewPathError(subject, verifyBucketSyncRestoredFile(ctx, root, local))
}

func bucketSyncReviewPathError(subject string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, errBucketSyncPullDestination), errors.Is(err, errBucketSyncSourceChanged):
		return fmt.Errorf("%w: %s differs from the review or is missing", errBucketSyncReviewConflict, subject)
	default:
		return fmt.Errorf("%s: %w", subject, err)
	}
}

func bucketSyncReviewFileOperation(from, to *os.Root, fromName, toName string, operation func(int, string, int, string) error) error {
	first, err := from.Open(".")
	if err != nil {
		return err
	}
	defer closeBucketResource(first)
	second, err := to.Open(".")
	if err != nil {
		return err
	}
	defer closeBucketResource(second)
	return operation(int(first.Fd()), fromName, int(second.Fd()), toName)
}
