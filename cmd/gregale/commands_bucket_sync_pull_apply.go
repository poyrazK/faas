package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	bucketSyncPullStagePrefix       = ".gregale-sync-pull-"
	bucketSyncPullReplacementPrefix = ".gregale-sync-pull-replacement-"
	bucketSyncProtectedStageDetail  = "restore stage is protected from removal"
)

type bucketSyncPullStage interface {
	bucketDownloadPartFile
	io.Writer
	Stat() (os.FileInfo, error)
	Sync() error
	Truncate(int64) error
	Close() error
}

var (
	errBucketSyncPullRemote         = errors.New("remote object changed since the pull plan was saved")
	errBucketSyncPullRepairMismatch = errors.New("download differs from the original restore SHA-256")
)

func validateBucketSyncPullCheckpoint(saved bucketSyncEntryCheckpoint, entry bucketSyncEntry) error {
	if saved.Transfer != "" || saved.Result.Path != entry.Path || saved.Result.UploadID != "" || saved.Result.Version != entry.Remote.VersionID {
		return errors.New("invalid pull checkpoint identity")
	}
	id, staged := strings.CutPrefix(saved.PullStage, bucketSyncPullStagePrefix)
	hasStage := staged && validBucketUploadID(id) && saved.PullStage != path.Base(entry.Path)
	if saved.PullRepairSHA256 != "" && (!validBucketFileHash(saved.PullRepairSHA256) || saved.Result.Status == "completed" ||
		saved.PullSHA256 != "" && saved.PullSHA256 != saved.PullRepairSHA256) {
		return errors.New("invalid pull repair fingerprint")
	}
	if saved.PullParts != nil && (saved.Result.Status != "pending" || saved.PullSHA256 != "" || !saved.PullParts.valid()) {
		return errors.New("invalid multipart pull checkpoint")
	}
	if saved.PullReplacement != "" {
		id, replacement := strings.CutPrefix(saved.PullReplacement, bucketSyncPullReplacementPrefix)
		if !replacement || !validBucketUploadID(id) || saved.PullReplacement == path.Base(entry.Path) || saved.PullParts == nil {
			return errors.New("invalid pull replacement stage")
		}
	}
	switch saved.Result.Status {
	case "pending":
		if hasStage && (saved.PullSHA256 == "" || validBucketFileHash(saved.PullSHA256)) && saved.Result.ETag == "" {
			return nil
		}
	case "completed":
		if hasStage && validBucketFileHash(saved.PullSHA256) && saved.Result.ETag == entry.Remote.ETag {
			return nil
		}
	case "conflict", "failed", bucketSyncStagingBudgetExceeded:
		if saved.PullStage == "" && saved.PullSHA256 == "" && saved.Result.ETag == "" {
			return nil
		}
	}
	return errors.New("invalid pull checkpoint outcome")
}

func applyBucketSyncReceiptRepairEntry(ctx context.Context, c bucketTransferClient, root *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, checksum string, budget *bucketSyncStagingBudget, prepared *bucketSyncPullPreparation, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Version: entry.Remote.VersionID}
	if err := ctx.Err(); err != nil {
		result.Status, result.Detail = "not_attempted", err.Error()
		return result, nil
	}
	if !saved.matchesRestoreReceipt(checksum) {
		return result, errors.New("pull checkpoint does not match the restore receipt SHA-256")
	}
	progress.update("verifying", 0)
	err := verifyBucketSyncRestoredFile(ctx, root, bucketSyncLocalFile{
		Path: entry.Path, SizeBytes: entry.Remote.SizeBytes, SHA256: checksum,
	})
	switch {
	case err == nil:
		if saved.PullStage != "" {
			if parent, err := openBucketSyncPullDirectory(root, path.Dir(entry.Path), false); err == nil {
				defer closeBucketResource(parent)
				if err := removeBucketSyncPullReplacement(parent, saved.PullReplacement); err != nil {
					return bucketSyncPullOutcome(result, err), nil
				}
				removePublishedBucketSyncStage(parent, saved.PullStage, path.Base(entry.Path))
			}
		}
		result.Status, result.Detail = "skipped", "local file matches its restore receipt"
		return result, nil
	case errors.Is(err, fs.ErrNotExist):
		saved.prepareReceiptDownload(checksum)
		return applyBucketSyncPullEntry(ctx, c, root, plan, entry, checkpoint, saved, bucketSyncApplyOptions{}, budget, prepared, progress)
	case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
		result.Status, result.Detail = "conflict", "local path differs from its restore receipt"
		return result, nil
	default:
		return bucketSyncPullOutcome(result, err), nil
	}
}

func (saved bucketSyncEntryCheckpoint) matchesRestoreReceipt(checksum string) bool {
	return validBucketFileHash(checksum) && (saved.PullRepairSHA256 == "" || saved.PullRepairSHA256 == checksum) &&
		(saved.PullSHA256 == "" || saved.PullSHA256 == checksum)
}

func (saved *bucketSyncEntryCheckpoint) prepareReceiptDownload(checksum string) {
	saved.PullRepairSHA256 = checksum
	switch saved.Result.Status {
	case "completed":
		saved.Result.Status, saved.Result.ETag, saved.Result.Detail, saved.Result.Resumable = "pending", "", "", true
	case "conflict":
		// An explicit resume can recheck the pinned source after a conflict.
		saved.Result = bucketSyncApplyResult{}
	}
}

func applyBucketSyncPullEntry(ctx context.Context, c bucketTransferClient, root *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, options bucketSyncApplyOptions, budget *bucketSyncStagingBudget, prepared *bucketSyncPullPreparation, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Version: entry.Remote.VersionID}
	relativeParent, name := path.Dir(entry.Path), path.Base(entry.Path)
	if saved.Result.Status == "completed" {
		err := fs.ErrNotExist
		if root != nil {
			var parent *os.Root
			parent, err = openBucketSyncPullDirectory(root, relativeParent, false)
			if err == nil {
				removePublishedBucketSyncStage(parent, saved.PullStage, name)
				if options.repairMissing {
					_, err = parent.Lstat(name)
				}
				_ = parent.Close()
			}
		}
		if !options.repairMissing || err == nil {
			return saved.Result, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return bucketSyncPullOutcome(result, err), nil
		}
		// Keep the original digest across retries. A surviving completed
		// stage can still supply those verified bytes after a crash.
		saved.PullRepairSHA256 = saved.PullSHA256
		saved.Result.Status, saved.Result.ETag, saved.Result.Resumable = "pending", "", true
	}
	if saved.Result.Status == "conflict" {
		return saved.Result, nil
	}
	if err := ctx.Err(); err != nil {
		if saved.Result.Status != "" {
			return saved.Result, nil
		}
		result.Status, result.Detail = "not_attempted", err.Error()
		return result, nil
	}
	if options.publishOnly && (root == nil || saved.PullSHA256 == "") {
		return deferBucketSyncPullDownload(result), nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectTransferTimeout)
	defer cancel()
	progress.update("waiting_for_staging", 0)
	release, err := budget.reserveBytes(ctx, entry.Remote.SizeBytes)
	if err != nil && saved.PullStage != "" {
		// Retain the staging receipt so another resume can still recover it.
		return bucketSyncPullOutcome(saved.Result, err), nil
	}
	if err != nil {
		if ctx.Err() != nil {
			result.Status, result.Detail = "not_attempted", ctx.Err().Error()
			return result, nil
		}
		return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
	}
	defer release()
	parent, err := openBucketSyncPullDirectory(root, relativeParent, !options.publishOnly)
	if options.publishOnly && errors.Is(err, fs.ErrNotExist) {
		return deferBucketSyncPullDownload(result), nil
	}
	if err != nil {
		if saved.PullStage != "" {
			return bucketSyncPullOutcome(saved.Result, err), nil
		}
		return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
	}
	defer closeBucketResource(parent)

	if err := removeBucketSyncPullReplacement(parent, saved.PullReplacement); err != nil {
		return bucketSyncPullOutcome(saved.Result, err), nil
	}
	saved.PullReplacement = ""

	var retained os.FileInfo
	var removeUnverifiedStage bool
	if saved.PullStage != "" {
		info, err := inspectBucketSyncPullStage(parent, saved.PullStage)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// The staging file never existed or was removed. A fresh read is
			// safe if the planned destination is still unoccupied.
		case err != nil:
			return bucketSyncPullOutcome(saved.Result, err), nil
		case saved.PullSHA256 != "":
			progress.update("verifying", 0)
			staged := bucketSyncLocalFile{Path: saved.PullStage, SizeBytes: entry.Remote.SizeBytes, SHA256: saved.PullSHA256}
			_, err := copyBucketSyncSource(ctx, parent, staged, io.Discard)
			if err == nil {
				return publishBucketSyncPull(ctx, root, parent, entry, checkpoint, saved, info, options.publishOnly, progress)
			}
			if !errors.Is(err, errBucketSyncSourceChanged) {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			// The receipt cannot establish that these local bytes belong to
			// this plan. Preserve both names for review.
			return bucketSyncPullOutcome(saved.Result, errBucketSyncPullDestination), nil
		case saved.PullParts != nil:
			retained = info
		default:
			if err := checkBucketSyncStageRemoval(parent, saved.PullStage, info); err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			removeUnverifiedStage = true
		}
	}
	if options.publishOnly {
		return deferBucketSyncPullDownload(result), nil
	}
	var releaseSpace func()
	var spaceErr error
	defer func() {
		if releaseSpace != nil {
			releaseSpace()
		}
	}()
	_, destinationErr := parent.Lstat(name)
	if retained == nil && errors.Is(destinationErr, fs.ErrNotExist) {
		var deferred bucketSyncApplyResult
		releaseSpace, deferred, spaceErr = reserveBucketSyncPullSpace(ctx, budget, parent, entry.Remote.SizeBytes, result, saved.Result)
		if releaseSpace == nil && (!removeUnverifiedStage || spaceErr == nil && deferred.Status != "insufficient_space") {
			return deferred, spaceErr
		}
	}
	if removeUnverifiedStage {
		if err := parent.Remove(saved.PullStage); err != nil {
			return bucketSyncPullOutcome(saved.Result, err), nil
		}
		// Whole-object retries cannot reuse these bytes. Recheck the actual
		// free space after removing the old stage.
		if releaseSpace == nil && errors.Is(destinationErr, fs.ErrNotExist) {
			var deferred bucketSyncApplyResult
			releaseSpace, deferred, spaceErr = reserveBucketSyncPullSpace(ctx, budget, parent, entry.Remote.SizeBytes, result, saved.Result)
			if releaseSpace == nil {
				return deferred, spaceErr
			}
		}
	}
	if err := destinationErr; !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = errBucketSyncPullDestination
			if retained != nil {
				return discardBucketSyncPullParts(parent, checkpoint, saved, err)
			}
		} else if retained != nil {
			return bucketSyncPullOutcome(saved.Result, err), nil
		}
		return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
	}

	o := bucketTransferOptions{app: plan.App, bucket: plan.Bucket, key: entry.Key, versionID: entry.Remote.VersionID, parallel: 1}
	var download bucketDownloadPlan
	var layout string
	reusedPlan := retained != nil && prepared != nil && prepared.stage == saved.PullStage && saved.PullParts.matches(prepared.layout, prepared.plan)
	if reusedPlan {
		download, layout = prepared.plan, prepared.layout
	} else {
		prepared = nil
		download, layout, err = planBucketSyncPullParts(ctx, c, o, entry, progress)
	}
	if err != nil {
		if retained == nil {
			return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
		}
		if errors.Is(err, errBucketSyncPullRemote) {
			return discardBucketSyncPullParts(parent, checkpoint, saved, err)
		}
		result = saved.Result
		result.Detail = redactErrorText(err.Error())
		return result, nil
	}
	var file *os.File
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()
	var confirmed int64
	if retained != nil {
		var verifyErr error
		var partial int64
		if layout == "" {
			if !slices.Contains(saved.PullParts.Completed, 0) {
				file, err = openBucketSyncRetainedStage(parent, saved.PullStage, retained, os.O_RDONLY)
				if err != nil {
					return bucketSyncPullOutcome(saved.Result, err), nil
				}
				return recoverBucketSyncPullStage(ctx, c, root, parent, plan, entry, checkpoint, saved, file, budget, progress)
			}
			// The guarded whole-object read starts over. Reclaim the old
			// stage before measuring the space available for its replacement.
			if err := checkBucketSyncStageRemoval(parent, saved.PullStage, retained); err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			if err := parent.Remove(saved.PullStage); err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
		} else {
			if !saved.PullParts.matches(layout, download) {
				return discardBucketSyncPullParts(parent, checkpoint, saved, errBucketSyncPullRemote)
			}
			file, err = openBucketSyncRetainedStage(parent, saved.PullStage, retained, os.O_RDWR)
			if err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			// Only verified data in the open stage can reduce its reservation.
			if budget != nil && budget.restoreSpace != nil {
				prepared, verifyErr = prepareBucketSyncPullStage(ctx, file, saved, download, layout, prepared, progress)
				if verifyErr == nil {
					confirmed, partial = prepared.confirmed, prepared.partial
				}
			} else {
				confirmed, partial, verifyErr = verifyBucketSyncPullParts(ctx, file, download, saved.PullParts.Completed, nil, progress)
			}
		}
		if verifyErr != nil {
			if isBucketSyncPullSpaceError(verifyErr) {
				return bucketSyncPullOutcome(saved.Result, verifyErr), nil
			}
			result = saved.Result
			result.Detail = redactErrorText(verifyErr.Error())
			return result, nil
		}
		var deferred bucketSyncApplyResult
		releaseSpace, deferred, spaceErr = reserveBucketSyncPullSpace(ctx, budget, parent, entry.Remote.SizeBytes-confirmed-partial, result, saved.Result)
		if releaseSpace == nil {
			var wait bucketSyncRestoreSpaceWait
			if errors.As(spaceErr, &wait) {
				wait.prepared = prepared
				spaceErr = wait
			}
			return deferred, spaceErr
		}
	}

	result.Status, result.Resumable = "pending", true
	if file == nil {
		saved = bucketSyncEntryCheckpoint{
			Result: result, PullStage: bucketSyncPullStagePrefix + uuid.NewString(), PullRepairSHA256: saved.PullRepairSHA256,
		}
		if layout != "" {
			saved.PullParts = &bucketSyncPullParts{LayoutSHA256: layout, Completed: make([]byte, len(download.Manifest.Parts))}
		}
		if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
			return bucketSyncPullCheckpointError(result, err)
		}
		file, err = parent.OpenFile(saved.PullStage, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
		}
	}

	var stage bucketSyncPullStage = file
	if options.wrapPullStage != nil {
		stage = options.wrapPullStage(file)
	}
	progress.update("downloading", confirmed)
	var hash string
	if saved.PullParts == nil {
		hash, err = downloadBucketSyncPull(ctx, c, plan, entry, stage, progress)
	} else if err = syncBucketSyncPullDirectory(parent); err == nil {
		if reusedPlan && confirmed == download.Size {
			// A fully verified stage skips all guarded part reads. Check the
			// pinned revision again after waiting for disk before publishing it.
			err = recheckBucketSyncPullPlan(ctx, o, download, progress)
			if bucketSyncPullPartsUnavailable(err) {
				return recoverBucketSyncPullStage(ctx, c, root, parent, plan, entry, checkpoint, saved, file, budget, progress)
			}
		}
		if err == nil {
			hash, err = downloadBucketSyncPullParts(ctx, c, o, stage, download, checkpoint, saved, confirmed, progress)
		}
		if bucketSyncPullPartsUnavailable(err) {
			// The plan and sign requests can reach different API hosts.
			// Reset the stage before making the whole-object checkpoint
			// durable. An earlier interruption can recheck the part markers.
			if err := stage.Truncate(0); err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			if err := stage.Sync(); err != nil {
				return bucketSyncPullOutcome(saved.Result, err), nil
			}
			saved.PullParts = nil
			if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
				return bucketSyncPullCheckpointError(result, err)
			}
			releaseSpace()
			var deferred bucketSyncApplyResult
			releaseSpace, deferred, spaceErr = reserveBucketSyncPullSpace(ctx, budget, parent, entry.Remote.SizeBytes, result, saved.Result)
			if releaseSpace == nil {
				return deferred, spaceErr
			}
			hash, err = downloadBucketSyncPull(ctx, c, plan, entry, stage, progress)
		}
	}
	if err == nil && saved.PullRepairSHA256 != "" && hash != saved.PullRepairSHA256 {
		err = errBucketSyncPullRepairMismatch
	}
	if err == nil {
		err = stage.Sync()
	}
	var stagedInfo os.FileInfo
	if err == nil {
		stagedInfo, err = stage.Stat()
	}
	closeErr := stage.Close()
	file = nil
	if err == nil {
		err = closeErr
	}
	if err != nil {
		if saved.PullParts != nil && !errors.Is(err, errBucketSyncPullRemote) && !errors.Is(err, errBucketSyncPullRepairMismatch) {
			if isBucketSyncPullSpaceError(err) {
				return bucketSyncPullOutcome(result, err), nil
			}
			result.Detail = redactErrorText(err.Error())
			return result, nil
		}
		if removeErr := parent.Remove(saved.PullStage); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return bucketSyncPullOutcome(saved.Result, errors.Join(err, removeErr)), nil
		}
		return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, err)
	}
	if err := syncBucketSyncPullDirectory(parent); err != nil {
		return bucketSyncPullOutcome(saved.Result, err), nil
	}
	saved.PullSHA256 = hash
	saved.PullParts = nil
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		return bucketSyncPullCheckpointError(result, err)
	}
	return publishBucketSyncPull(ctx, root, parent, entry, checkpoint, saved, stagedInfo, false, progress)
}

func recoverBucketSyncPullStage(ctx context.Context, c bucketTransferClient, root, parent *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, stage *os.File, budget *bucketSyncStagingBudget, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := saved.Result
	before, err := stage.Stat()
	if err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	size := entry.Remote.SizeBytes
	if before.Size() != size {
		return replaceBucketSyncPullStage(ctx, c, root, parent, plan, entry, checkpoint, saved, stage, before, saved.PullRepairSHA256, budget, progress)
	}
	// A guarded GET can attest to a complete stage without replacing it or
	// allocating a second file when the multipart planner is unavailable.
	progress.update("downloading", 0)
	remoteHash, err := downloadBucketSyncPull(ctx, c, plan, entry, io.Discard, progress)
	if errors.Is(err, errBucketSyncPullRemote) {
		return bucketSyncPullOutcome(result, err), nil
	}
	if err != nil {
		result.Detail = redactErrorText(err.Error())
		return result, nil
	}
	if saved.PullRepairSHA256 != "" && remoteHash != saved.PullRepairSHA256 {
		return bucketSyncPullOutcome(result, errBucketSyncPullRepairMismatch), nil
	}

	progress.update("verifying", 0)
	local := bucketSyncLocalFile{Path: saved.PullStage, SizeBytes: size}
	localHash, err := copyBucketSyncSource(ctx, parent, local, io.Discard)
	if err != nil {
		if errors.Is(err, errBucketSyncSourceChanged) {
			return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
		}
		result.Detail = redactErrorText(err.Error())
		return result, nil
	}
	after, err := inspectUnchangedBucketSyncPullStage(parent, saved.PullStage, before)
	if err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	if localHash != remoteHash {
		return replaceBucketSyncPullStage(ctx, c, root, parent, plan, entry, checkpoint, saved, stage, after, remoteHash, budget, progress)
	}
	if err := stage.Sync(); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	return publishRecoveredBucketSyncPull(ctx, root, parent, entry, checkpoint, saved, after, remoteHash, progress)
}

func inspectUnchangedBucketSyncPullStage(parent *os.Root, name string, before os.FileInfo) (os.FileInfo, error) {
	after, err := inspectBucketSyncPullStage(parent, name)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() ||
		before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) ||
		checkBucketDownloadLinkCount(after) != nil ||
		(runtime.GOOS == "darwin" || runtime.GOOS == "linux") && !sameBucketSyncStage(before, after) {
		return nil, errBucketSyncPullDestination
	}
	return after, nil
}

func replaceBucketSyncPullStage(ctx context.Context, c bucketTransferClient, root, parent *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, stage *os.File, before os.FileInfo, expectedHash string, budget *bucketSyncStagingBudget, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := saved.Result
	if err := checkBucketSyncStageRemoval(parent, saved.PullStage, before); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	release, deferred, err := reserveBucketSyncPullSpace(ctx, budget, parent, entry.Remote.SizeBytes, result, result)
	if release == nil {
		return deferred, err
	}
	defer release()

	temporary := bucketSyncPullReplacementPrefix + uuid.NewString()
	saved.PullReplacement = temporary
	// Make the replacement discoverable before it can consume disk space.
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		return bucketSyncPullCheckpointError(result, err)
	}
	file, err := parent.OpenFile(temporary, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	defer func() {
		_ = file.Close()
		if temporary != "" {
			_ = removeBucketSyncPullReplacement(parent, temporary)
		}
	}()
	progress.update("downloading", 0)
	hash, err := downloadBucketSyncPull(ctx, c, plan, entry, file, progress)
	if err != nil {
		if isBucketSyncPullSpaceError(err) || errors.Is(err, errBucketSyncPullRemote) {
			return bucketSyncPullOutcome(result, err), nil
		}
		result.Detail = redactErrorText(err.Error())
		return result, nil
	}
	if expectedHash != "" && hash != expectedHash {
		return bucketSyncPullOutcome(result, errBucketSyncPullRemote), nil
	}
	if err := file.Sync(); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	info, err := file.Stat()
	if err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	if err := file.Close(); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	if ctx.Err() != nil {
		return result, nil
	}
	if _, err := inspectUnchangedBucketSyncPullStage(parent, saved.PullStage, before); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	// Keep the checkpoint's staging name valid across interruptions,
	// including a crash before the replacement's fingerprint is saved.
	if err := parent.Rename(temporary, saved.PullStage); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	temporary = ""
	_ = stage.Close()
	return publishRecoveredBucketSyncPull(ctx, root, parent, entry, checkpoint, saved, info, hash, progress)
}

func publishRecoveredBucketSyncPull(ctx context.Context, root, parent *os.Root, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, stage os.FileInfo, hash string, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := saved.Result
	if err := syncBucketSyncPullDirectory(parent); err != nil {
		return bucketSyncPullOutcome(result, err), nil
	}
	saved.PullSHA256, saved.PullParts, saved.PullReplacement = hash, nil, ""
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		return bucketSyncPullCheckpointError(result, err)
	}
	return publishBucketSyncPull(ctx, root, parent, entry, checkpoint, saved, stage, true, progress)
}

func deferBucketSyncPullDownload(result bucketSyncApplyResult) bucketSyncApplyResult {
	result.Status, result.Resumable = "deferred", true
	result.Detail = "restore still needs a download. Rerun with --resume when S3 is available."
	return result
}

func reserveBucketSyncPullSpace(ctx context.Context, budget *bucketSyncStagingBudget, parent *os.Root, required int64, result, saved bucketSyncApplyResult) (func(), bucketSyncApplyResult, error) {
	release, err := budget.reserveRestoreSpace(ctx, parent, required)
	if err == nil {
		return release, result, nil
	}
	if ctx.Err() != nil {
		if saved.Status != "" {
			return nil, saved, nil
		}
		result.Status, result.Detail = "not_attempted", ctx.Err().Error()
		return nil, result, nil
	}
	var wait bucketSyncRestoreSpaceWait
	if errors.As(err, &wait) {
		return nil, result, err
	}
	result.Status, result.Detail, result.Resumable = "space_unverified", redactErrorText(err.Error()), true
	var insufficient bucketSyncRestoreSpaceError
	if errors.As(err, &insufficient) {
		result.Status = "insufficient_space"
	}
	// Keep any staged data and its durable checkpoint available for resume.
	return nil, result, nil
}

func inspectBucketSyncPullStage(parent *os.Root, stage string) (os.FileInfo, error) {
	info, err := parent.Lstat(stage)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errBucketSyncPullDestination
	}
	return info, nil
}

func reclaimBucketSyncPullReplacements(ctx context.Context, root *os.Root, checkpointDir string, entries []bucketSyncEntry, receiptChecksums map[string]string) {
	// An earlier download can need the space held by a later entry's
	// replacement. Reclaim it before any restore workers take reservations.
	// Workers still handle checkpoint and cleanup errors for individual entries.
	for i, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if entry.Action != "would_download" {
			continue
		}
		saved, err := loadBucketSyncEntryCheckpoint(bucketSyncEntryCheckpointPath(checkpointDir, i), entry)
		if err != nil || saved.PullReplacement == "" ||
			receiptChecksums != nil && !saved.matchesRestoreReceipt(receiptChecksums[entry.Path]) {
			continue
		}
		parent, err := openBucketSyncPullDirectory(root, path.Dir(entry.Path), false)
		if err == nil {
			_ = removeBucketSyncPullReplacement(parent, saved.PullReplacement)
			_ = parent.Close()
		}
	}
}

func checkBucketSyncStageRemoval(parent *os.Root, name string, info os.FileInfo) error {
	if detail := bucketSyncStageRemovalBlocker(parent, name, info); detail != "" {
		return fmt.Errorf("%w: %s", errBucketSyncPullDestination, detail)
	}
	return nil
}

func bucketSyncStageRemovalBlocker(parent *os.Root, name string, info os.FileInfo) string {
	if bucketSyncStageRemovalBlocked(parent, name, info) {
		return bucketSyncProtectedStageDetail
	}
	if bucketSyncStageUnlinkBlocked(parent, name) {
		return "restore filesystem does not permit removing the stage"
	}
	return ""
}

func bucketSyncStagePublicationBlocker(parent *os.Root, name string, info os.FileInfo) string {
	if bucketSyncStageLinkBlocked(parent, name, info) {
		return "restore stage has file flags that prevent publication"
	}
	if bucketSyncCreateFileBlocked(parent) {
		return "restore directory does not permit publishing the stage"
	}
	return ""
}

func inspectBucketSyncPullReplacement(parent *os.Root, name string) (os.FileInfo, error) {
	info, err := inspectBucketSyncPullStage(parent, name)
	if err != nil {
		return nil, err
	}
	stat, owned := info.Sys().(*syscall.Stat_t)
	if checkBucketDownloadLinkCount(info) != nil || !owned || stat.Uid != uint32(os.Geteuid()) {
		return nil, errBucketSyncPullDestination
	}
	if err := checkBucketSyncStageRemoval(parent, name, info); err != nil {
		return nil, err
	}
	return info, nil
}

func removeBucketSyncPullReplacement(parent *os.Root, name string) error {
	if name == "" {
		return nil
	}
	_, err := inspectBucketSyncPullReplacement(parent, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncBucketSyncPullDirectory(parent)
}

func openBucketSyncRetainedStage(parent *os.Root, stage string, expected os.FileInfo, mode int) (*os.File, error) {
	file, err := openBucketDownloadStateFile(parent, stage, mode)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(expected, info) || checkBucketDownloadLinkCount(info) != nil {
		_ = file.Close()
		return nil, errBucketSyncPullDestination
	}
	return file, nil
}

func discardBucketSyncPullParts(parent *os.Root, checkpoint string, saved bucketSyncEntryCheckpoint, reason error) (bucketSyncApplyResult, error) {
	if err := parent.Remove(saved.PullStage); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return bucketSyncPullOutcome(saved.Result, errors.Join(reason, err)), nil
	}
	return saveBucketSyncPullOutcome(checkpoint, saved.Result, saved.PullRepairSHA256, reason)
}

type bucketSyncPullWriter struct {
	writer   io.Writer
	progress *bucketSyncFileProgress
	received int64
}

func (w *bucketSyncPullWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	w.received += int64(n)
	w.progress.update("downloading", w.received)
	return n, err
}

func downloadBucketSyncPull(ctx context.Context, c bucketTransferClient, plan bucketSyncPlan, entry bucketSyncEntry, file io.Writer, progress *bucketSyncFileProgress) (string, error) {
	return downloadBucketSyncPullRequest(ctx, c, plan, entry, bucketSyncPullRequest(entry), file, progress)
}

func downloadBucketSyncPullRequest(ctx context.Context, c bucketTransferClient, plan bucketSyncPlan, entry bucketSyncEntry,
	request api.ObjectSignRequest, file io.Writer, progress *bucketSyncFileProgress,
) (string, error) {
	o := bucketTransferOptions{app: plan.App, bucket: plan.Bucket}
	signed, err := signBucketDownload(ctx, c, o, request)
	if objectStorageUnsupported(err) && request.VersionID == "" && request.ChecksumMode != "" {
		// Not every storage service serves checksummed reads (prod hunt
		// r165). The planned ETag still selects the bytes, and the ETag and
		// size of the response are checked below.
		request.ChecksumMode = ""
		signed, err = signBucketDownload(ctx, c, o, request)
	}
	if err != nil {
		return "", bucketSyncPullReadError(err)
	}
	if request.VersionID == "" {
		headers := make(http.Header)
		for name, value := range signed.Headers {
			headers.Add(name, value)
		}
		if values := headers.Values("If-Match"); len(values) != 1 || values[0] != request.IfMatch {
			return "", errors.New("download capability does not bind the planned ETag")
		}
	}
	response, err := sendBucketCapability(ctx, signed, http.MethodGet, nil, 0, "identity")
	if err != nil {
		return "", err
	}
	defer closeBucketResource(response.Body)
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusPreconditionFailed ||
		request.VersionID != "" && response.StatusCode == http.StatusMethodNotAllowed {
		return "", errBucketSyncPullRemote
	}
	if err := checkBucketCapabilityResponse(response, http.MethodGet); err != nil {
		return "", err
	}
	if request.VersionID != "" && !bucketDownloadVersionMatches(response, request.VersionID) {
		return "", errBucketSyncPullRemote
	}
	size := entry.Remote.SizeBytes
	if etags := response.Header.Values("ETag"); len(etags) != 1 || etags[0] != entry.Remote.ETag ||
		response.ContentLength >= 0 && response.ContentLength != size {
		return "", errBucketSyncPullRemote
	}
	hash := sha256.New()
	dest := io.MultiWriter(file, hash)
	if progress.run != nil {
		dest = &bucketSyncPullWriter{writer: dest, progress: progress}
	}
	body := io.LimitReader(response.Body, size)
	n, err := io.Copy(dest, body)
	if isBucketSyncPullSpaceError(err) {
		return "", err
	}
	if err != nil || n != size {
		return "", errors.New("download interrupted before receiving the planned bytes")
	}
	extra, err := io.Copy(io.Discard, io.LimitReader(response.Body, 1))
	if err != nil {
		return "", err
	}
	if extra != 0 {
		return "", errBucketSyncPullRemote
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if values := response.Header.Values("X-Amz-Checksum-Sha256"); len(values) != 0 {
		kind := response.Header.Values("X-Amz-Checksum-Type")
		if len(values) != 1 || len(kind) > 1 {
			return "", errors.New("download response has ambiguous SHA-256 metadata")
		}
		// A composite checksum covers the part digests. Only a full-object
		// checksum can be compared directly with the streamed bytes.
		switch response.Header.Get("X-Amz-Checksum-Type") {
		case "", objectchecksum.FullObject:
			if values[0] != bucketSyncDigestBase64(digest) {
				return "", errors.New("download SHA-256 does not match the advertised full-object checksum")
			}
		case objectchecksum.Composite:
		default:
			return "", errors.New("download response has an unknown checksum type")
		}
	}
	return digest, nil
}

func publishBucketSyncPull(ctx context.Context, root, parent *os.Root, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, staged os.FileInfo, keepStageOnConflict bool, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := saved.Result
	progress.update("publishing", entry.Remote.SizeBytes)
	if ctx.Err() != nil {
		return result, nil
	}
	// Recheck the directory through the destination root before publishing.
	current, err := openBucketSyncPullDirectory(root, path.Dir(entry.Path), false)
	if err != nil {
		return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
	}
	defer closeBucketResource(current)
	before, beforeErr := parent.Stat(".")
	after, afterErr := current.Stat(".")
	if beforeErr != nil || afterErr != nil || !os.SameFile(before, after) {
		return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
	}
	info, err := parent.Lstat(saved.PullStage)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(staged, info) ||
		info.Size() != entry.Remote.SizeBytes || !info.ModTime().Equal(staged.ModTime()) {
		return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
	}
	name := path.Base(entry.Path)
	if err := parent.Link(saved.PullStage, name); err != nil && !publishedBucketSyncStage(parent, saved.PullStage, name) {
		if errors.Is(err, fs.ErrExist) {
			if keepStageOnConflict {
				return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
			}
			if err := parent.Remove(saved.PullStage); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
			}
			return saveBucketSyncPullOutcome(checkpoint, result, saved.PullRepairSHA256, errBucketSyncPullDestination)
		}
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
			if detail := bucketSyncStagePublicationBlocker(parent, saved.PullStage, info); detail != "" {
				err = fmt.Errorf("%w: %s", errBucketSyncPullDestination, detail)
			}
		}
		return bucketSyncPullOutcome(result, err), nil
	}
	if err := syncBucketSyncPullDirectory(parent); err != nil {
		// The completed link may exist. Resume can recognize it by identity.
		if isBucketSyncPullSpaceError(err) {
			return bucketSyncPullOutcome(result, err), nil
		}
		result.Detail = redactErrorText(err.Error())
		return result, nil
	}
	result.Status, result.Resumable, result.ETag = "completed", false, entry.Remote.ETag
	saved.Result = result
	saved.PullRepairSHA256 = ""
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		return bucketSyncPullCheckpointError(result, err)
	}
	removePublishedBucketSyncStage(parent, saved.PullStage, name)
	return result, nil
}

func publishedBucketSyncStage(root *os.Root, stage, name string) bool {
	source, sourceErr := root.Lstat(stage)
	destination, destinationErr := root.Lstat(name)
	return sourceErr == nil && destinationErr == nil && source.Mode().IsRegular() && destination.Mode().IsRegular() &&
		os.SameFile(source, destination)
}

func removePublishedBucketSyncStage(root *os.Root, stage, name string) {
	if publishedBucketSyncStage(root, stage, name) {
		_ = root.Remove(stage)
	}
}

func syncBucketSyncPullDirectory(root *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return syncPrivateReceiptDirectory(root)
}

func isBucketSyncPullSpaceError(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

func bucketSyncPullOutcome(result bucketSyncApplyResult, err error) bucketSyncApplyResult {
	var stagingErr bucketStagingLimitError
	result.Status, result.Detail = "failed", redactErrorText(err.Error())
	switch {
	case isBucketSyncPullSpaceError(err):
		result.Status, result.ETag, result.Resumable = "insufficient_space", "", true
	case errors.Is(err, errBucketSyncPullDestination), errors.Is(err, errBucketSyncPullRemote), errors.Is(err, errBucketSyncPullRepairMismatch):
		result.Status = "conflict"
	case errors.As(err, &stagingErr):
		result.Status = bucketSyncStagingBudgetExceeded
	}
	return result
}

func saveBucketSyncPullOutcome(checkpoint string, result bucketSyncApplyResult, repairSHA256 string, err error) (bucketSyncApplyResult, error) {
	result = bucketSyncPullOutcome(result, err)
	if result.Status == "insufficient_space" {
		// Report the deferral without replacing any durable restore state.
		return result, nil
	}
	result.Resumable = false
	if err := writeBucketSyncCheckpoint(checkpoint, bucketSyncEntryCheckpoint{Result: result, PullRepairSHA256: repairSHA256}); err != nil {
		return bucketSyncPullCheckpointError(result, err)
	}
	return result, nil
}

func bucketSyncPullCheckpointError(result bucketSyncApplyResult, err error) (bucketSyncApplyResult, error) {
	if isBucketSyncPullSpaceError(err) {
		return bucketSyncPullOutcome(result, err), nil
	}
	return result, err
}
