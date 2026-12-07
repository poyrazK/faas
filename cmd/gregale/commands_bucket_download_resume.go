package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"golang.org/x/sync/errgroup"
)

func resumeBucketDownloadData(ctx context.Context, client bucketTransferClient, o bucketTransferOptions, root *os.Root, destination string, existing os.FileInfo, plan bucketDownloadPlan) error {
	progress, err := openBucketDownloadStateFile(root, downloadCheckpointProgress, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return err
	}
	defer func() { _ = progress.Close() }()
	progressInfo, err := progress.Stat()
	if err != nil {
		return err
	}
	if err := checkBucketDownloadLinkCount(progressInfo); err != nil {
		return err
	}
	parts := len(plan.Manifest.Parts)
	completed, err := io.ReadAll(io.LimitReader(progress, int64(parts)+1))
	if err != nil || len(completed) > parts {
		return errors.New("invalid saved download progress")
	}
	markers := make([]byte, parts)
	copy(markers, completed)
	allMarked := !slices.ContainsFunc(markers, func(marker byte) bool { return marker != 1 })

	data, err := openBucketDownloadStateFile(root, downloadCheckpointData, os.O_RDWR)
	if errors.Is(err, os.ErrNotExist) {
		if allMarked && existing != nil {
			// A forced rename can publish the file before checkpoint cleanup.
			if published, err := verifyPublishedBucketDownload(ctx, destination, existing, plan); err != nil || published {
				return err
			}
		}
		if existing != nil && !o.force {
			return errBucketDownloadDestinationExists
		}
		data, err = openBucketDownloadStateFile(root, downloadCheckpointData, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	}
	if err != nil {
		return err
	}
	defer func() { _ = data.Close() }()
	info, err := data.Stat()
	if err != nil {
		return err
	}
	if existing != nil && os.SameFile(info, existing) {
		// A successful non-forced publication can leave both names after a crash.
		if allMarked {
			if published, err := verifyPublishedBucketDownload(ctx, destination, existing, plan); err != nil || published {
				return err
			}
		}
		return errors.New("staged download is already linked to the destination")
	}
	if existing != nil && !o.force {
		return errBucketDownloadDestinationExists
	}
	if err := checkBucketDownloadLinkCount(info); err != nil {
		return err
	}
	// Persist the stage entry before any completed part can be checkpointed.
	if err := syncPrivateReceiptDirectory(root); err != nil {
		return err
	}
	workers := min(o.parallel, parts)
	var checkpoint *bucketDownloadCheckpointWriter
	if plan.partRangeRetries {
		checkpoint, err = openBucketDownloadPartialCheckpoint(root, data, workers)
		if err != nil {
			return err
		}
		plan.partial = checkpoint
	} else {
		checkpoint = newBucketDownloadCheckpointWriter(data, workers)
	}
	checkpoint.writeCompleted = func(numbers []int32) error {
		return writeBucketDownloadCompletedParts(progress, numbers)
	}
	if err := transferResumedBucketParts(ctx, client, o, data, data, plan, markers, checkpoint.complete); err != nil {
		return err
	}
	if err := data.Truncate(plan.Size); err != nil {
		return err
	}
	if err := data.Sync(); err != nil {
		return err
	}
	stage := filepath.Join(root.Name(), downloadCheckpointData)
	current, err := os.Lstat(stage)
	if err != nil || !os.SameFile(info, current) {
		return errors.New("staged download file changed before publication")
	}
	if err := data.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishBucketDownload(stage, destination, o.force)
}

func transferResumedBucketParts(ctx context.Context, client bucketTransferClient, o bucketTransferOptions, data *os.File, savedData io.ReaderAt, plan bucketDownloadPlan, markers []byte, markComplete func(int32) error) error {
	var queue bucketDownloadQueue
	var saved []bucketDownloadWorkPart
	for i, work := range bucketDownloadWorkParts(plan) {
		if markers[i] == 1 {
			saved = append(saved, work)
		} else {
			queue.add(work)
		}
	}
	if len(saved) == 0 {
		return transferBucketDownloadQueue(ctx, client, o, data, plan, &queue, markComplete)
	}

	group, resumeCtx := errgroup.WithContext(ctx)
	repairs := make(chan bucketDownloadWorkPart, o.parallel)
	queue.repairs = repairs
	group.Go(func() error {
		defer close(repairs)
		for _, work := range saved {
			verified, err := verifyBucketDownloadPart(resumeCtx, savedData, work, nil)
			if err != nil {
				return err
			}
			if !verified {
				select {
				case repairs <- work:
				case <-resumeCtx.Done():
					return resumeCtx.Err()
				}
			}
		}
		return nil
	})
	group.Go(func() error {
		return transferBucketDownloadQueue(resumeCtx, client, o, data, plan, &queue, markComplete)
	})
	return group.Wait()
}

func writeBucketDownloadCompletedParts(progress interface {
	io.WriterAt
	Sync() error
}, numbers []int32) error {
	for _, number := range numbers {
		if _, err := progress.WriteAt([]byte{1}, int64(number-1)); err != nil {
			return err
		}
	}
	return progress.Sync()
}

func checkBucketDownloadLinkCount(info os.FileInfo) error {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink != 1 {
		return errors.New("staged download checkpoint has another hard link")
	}
	return nil
}

func verifyPublishedBucketDownload(ctx context.Context, destination string, expected os.FileInfo, plan bucketDownloadPlan) (bool, error) {
	if !expected.Mode().IsRegular() || expected.Size() != plan.Size {
		return false, nil
	}
	file, err := openCustomerFile(destination)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !os.SameFile(expected, info) || info.Size() != plan.Size {
		return false, errors.New("download destination changed during recovery")
	}
	allVerified := true
	for _, work := range bucketDownloadWorkParts(plan) {
		verified, err := verifyBucketDownloadPart(ctx, file, work, nil)
		if err != nil {
			return false, err
		}
		allVerified = allVerified && verified
	}
	return allVerified, nil
}

func verifyBucketDownloadPart(ctx context.Context, file io.ReaderAt, work bucketDownloadWorkPart, whole io.Writer) (bool, error) {
	digest := sha256.New()
	reader := bucketContextReader{ctx, io.NewSectionReader(file, work.offset, work.part.SizeBytes)}
	output := io.Writer(digest)
	if whole != nil {
		output = io.MultiWriter(digest, whole)
	}
	n, err := io.Copy(output, reader)
	if err != nil {
		return false, fmt.Errorf("verify saved part %d: %w", work.part.PartNumber, err)
	}
	return n == work.part.SizeBytes && base64.StdEncoding.EncodeToString(digest.Sum(nil)) == work.part.ChecksumSHA256, nil
}
