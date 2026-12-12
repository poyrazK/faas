package objectnode

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

var errReplicaVerificationIssueLimit = errors.New("replica verification reached its payload issue limit")

type replicaVerificationFile struct {
	path string
	info os.FileInfo
}

type replicaFileVerification struct {
	path     string
	proof    replicaVerificationProof
	reused   bool
	mismatch bool
}

func (s *Store) verifyPromotionFiles(ctx context.Context, skipTemporary bool, report *ReplicaDataVerification, scan *replicaVerificationScan, checkpoint *replicaVerificationCheckpoint, damaged map[string]int64, workers, maxIssues int) error {
	var err error
	if maxIssues > 0 && len(report.Issues) == maxIssues {
		err = errReplicaVerificationIssueLimit
	} else if workers > 1 {
		err = s.verifyPromotionFilesParallel(ctx, skipTemporary, report, scan, checkpoint, damaged, workers, maxIssues)
	} else {
		err = s.verifyPromotionFilesSerial(ctx, skipTemporary, report, scan, checkpoint, damaged, maxIssues)
	}
	limitReached := errors.Is(err, errReplicaVerificationIssueLimit)
	if err != nil && !limitReached {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if maxIssues > 0 {
		report.ScanStatus = "complete"
		if limitReached {
			report.ScanStatus = "issue_limit_reached"
		}
	}
	if len(report.Issues) != 0 {
		issue := report.Issues[0]
		if issue.Reason == replicaVerificationChecksumMismatch {
			return &os.PathError{Op: "verify data", Path: issue.Path, Err: ErrDigest}
		}
		return &os.PathError{Op: "verify data (" + issue.Reason + ")", Path: issue.Path, Err: ErrCorrupt}
	}
	return nil
}

func (s *Store) verifyPromotionFilesSerial(ctx context.Context, skipTemporary bool, report *ReplicaDataVerification, scan *replicaVerificationScan, checkpoint *replicaVerificationCheckpoint, damaged map[string]int64, maxIssues int) error {
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	wrap := scan.wrapReader(ctx, report)
	return s.walkReplicaVerificationFiles(ctx, skipTemporary, damaged, func(file replicaVerificationFile) error {
		result, err := s.verifyReplicaFile(ctx, file, buffer, wrap, checkpoint, maxIssues > 0)
		if err != nil {
			return err
		}
		err = result.record(report, checkpoint, maxIssues)
		if result.reused {
			scan.emit(report, false)
		}
		return err
	})
}

func (s *Store) verifyPromotionFilesParallel(ctx context.Context, skipTemporary bool, report *ReplicaDataVerification, scan *replicaVerificationScan, checkpoint *replicaVerificationCheckpoint, damaged map[string]int64, workers, maxIssues int) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	group, workerCtx := errgroup.WithContext(ctx)
	files := make(chan replicaVerificationFile)
	results := make(chan replicaFileVerification)
	group.Go(func() error {
		defer close(files)
		return s.walkReplicaVerificationFiles(workerCtx, skipTemporary, damaged, func(file replicaVerificationFile) error {
			select {
			case files <- file:
				return nil
			case <-workerCtx.Done():
				return workerCtx.Err()
			}
		})
	})
	for range workers {
		group.Go(func() error {
			buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
			wrap := scan.wrapReader(workerCtx, nil)
			for file := range files {
				if err := workerCtx.Err(); err != nil {
					return err
				}
				result, err := s.verifyReplicaFile(workerCtx, file, buffer, wrap, checkpoint, maxIssues > 0)
				if err != nil {
					return err
				}
				// The coordinator drains results after cancellation so all
				// completed checks can reach the checkpoint.
				results <- result
			}
			return nil
		})
	}
	done := make(chan error, 1)
	go func() {
		done <- group.Wait()
		close(results)
	}()

	var ticks <-chan time.Time
	if scan != nil && scan.observe != nil {
		ticker := time.NewTicker(replicaVerificationProgressInterval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	var saveErr error
	writeCheckpoint := checkpoint
	for {
		select {
		case <-ticks:
			scan.emit(report, false)
		case result, ok := <-results:
			if !ok {
				err := <-done
				if saveErr != nil {
					return saveErr
				}
				// Hitting the limit cancels peer workers. Keep other scan
				// errors, such as a path walk failure, if one was reported.
				if maxIssues > 0 && len(report.Issues) == maxIssues && (err == nil || errors.Is(err, context.Canceled)) {
					return errReplicaVerificationIssueLimit
				}
				return err
			}
			if err := result.record(report, writeCheckpoint, maxIssues); err != nil {
				if !errors.Is(err, errReplicaVerificationIssueLimit) {
					saveErr = err
					writeCheckpoint = nil // Keep counting completed checks while draining.
				}
				cancel()
			}
		}
	}
}

func (s *Store) walkReplicaVerificationFiles(ctx context.Context, skipTemporary bool, damaged map[string]int64, visit func(replicaVerificationFile) error) error {
	count := 0
	return walkBackupTree(ctx, s.root, "", 0, func(path string, info os.FileInfo) error {
		count++
		if count > api.ObjectNodeBackupMaxEntries+3 {
			return ErrCapacity
		}
		if skipTemporary && promotionTemporaryFile(path, info.Mode()) || path == ".lock" || localPromotionIndex(path, info) {
			return nil
		}
		if err := validatePromotionPath(path, info); err != nil || info.IsDir() {
			return err
		}
		if _, alreadyReported := damaged[path]; alreadyReported {
			return nil
		}
		return visit(replicaVerificationFile{path: path, info: info})
	})
}

func (s *Store) verifyReplicaFile(ctx context.Context, file replicaVerificationFile, buffer []byte, wrap func(io.Reader) io.Reader, checkpoint *replicaVerificationCheckpoint, collectIssues bool) (replicaFileVerification, error) {
	path, info := file.path, file.info
	source := filepath.Join(s.root, path)
	if checkpoint != nil {
		proof, err := checkpoint.find(path)
		if err != nil {
			return replicaFileVerification{}, err
		}
		if proof.Digest != "" && proof.Fingerprint == scrubFileFingerprint(info) &&
			s.verifyBackupDigest(path, info.Size(), proof.Digest) == nil &&
			matchesReplicaVerificationFile(source, proof.Fingerprint) {
			return replicaFileVerification{path: path, proof: proof, reused: true}, nil
		}
	}
	digest, fingerprint, err := copyBackupFileWithReader(ctx, source, "", info.Size(), buffer, wrap)
	if err == nil {
		err = s.verifyBackupDigest(path, info.Size(), digest)
	}
	if collectIssues && errors.Is(err, ErrDigest) {
		return replicaFileVerification{path: path, mismatch: true}, nil
	}
	if err != nil {
		return replicaFileVerification{}, &os.PathError{Op: "verify data", Path: path, Err: err}
	}
	return replicaFileVerification{path: path, proof: replicaVerificationProof{Digest: digest, Fingerprint: fingerprint}}, nil
}

func (f replicaFileVerification) record(report *ReplicaDataVerification, checkpoint *replicaVerificationCheckpoint, maxIssues int) error {
	if f.mismatch {
		if len(report.Issues) < maxIssues {
			report.Issues = append(report.Issues, ReplicaVerificationIssue{Path: f.path, Reason: replicaVerificationChecksumMismatch})
			if len(report.Issues) == maxIssues {
				return errReplicaVerificationIssueLimit
			}
		}
		return nil
	}
	size := f.proof.Fingerprint.Size
	report.FilesVerified++
	report.BytesVerified += size
	if f.reused {
		report.FilesReused++
		report.BytesReused += size
		return nil
	}
	if checkpoint != nil {
		return checkpoint.record(f.path, f.proof.Fingerprint, f.proof.Digest)
	}
	return nil
}
