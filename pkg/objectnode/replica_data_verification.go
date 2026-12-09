package objectnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type ReplicaDataVerification struct {
	State          string                     `json:"state"`
	Phase          string                     `json:"phase,omitempty"`
	FailedPath     string                     `json:"failed_path,omitempty"`
	Error          string                     `json:"error,omitempty"`
	ElapsedMS      float64                    `json:"elapsed_ms"`
	FilesVerified  int                        `json:"files_verified"`
	BytesVerified  int64                      `json:"bytes_verified"`
	FilesReused    int                        `json:"files_reused,omitempty"`
	BytesReused    int64                      `json:"bytes_reused,omitempty"`
	TemporaryFiles int                        `json:"temporary_files"`
	ScanStatus     string                     `json:"scan_status,omitempty"`
	Issues         []ReplicaVerificationIssue `json:"issues,omitempty"`
}

type ReplicaVerificationIssue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

const (
	replicaVerificationChecksumMismatch = "checksum_mismatch"
	replicaVerificationMissingBlob      = "missing_blob"
	replicaVerificationSizeMismatch     = "size_mismatch"
)

func (s *Store) verifyPromotionData(ctx context.Context, cleanTemporary bool, options ReplicaPreflightOptions) (report ReplicaDataVerification, err error) {
	started := time.Now()
	scan := newReplicaVerificationScan(started, options)
	workers, maxIssues := 1, 0
	if !cleanTemporary {
		workers, maxIssues = max(workers, options.VerifyWorkers), options.VerifyMaxIssues
	}
	if maxIssues > 0 {
		report.ScanStatus = "incomplete"
	}
	defer func() {
		scan.emit(&report, true)
		report.ElapsedMS = float64(time.Since(started)) / float64(time.Millisecond)
		if err == nil {
			report.State, report.Phase = "verified", ""
			return
		}
		report.State, report.Error = "failed", err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			report.State = "canceled"
		}
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			path := pathErr.Path
			if filepath.IsAbs(path) {
				path, _ = filepath.Rel(s.root, path)
			}
			if filepath.IsLocal(path) {
				report.FailedPath = filepath.ToSlash(path)
			}
		}
	}()

	// Vet types and paths before a catalog lookup can follow a nested path.
	report.Phase = "paths"
	scan.emit(&report, true)
	count := 0
	if err := walkBackupTree(ctx, s.root, "", 0, func(path string, info os.FileInfo) error {
		scan.emit(&report, false)
		count++
		if count > api.ObjectNodeBackupMaxEntries+3 { // Process lock and both local derived indexes.
			return ErrCapacity
		}
		if promotionTemporaryFile(path, info.Mode()) {
			report.TemporaryFiles++
			if cleanTemporary {
				if err := os.Remove(filepath.Join(s.root, path)); err != nil {
					return err
				}
				return syncDirectory(filepath.Join(s.root, filepath.Dir(path)))
			}
			return nil
		}
		return validatePromotionPath(path, info)
	}); err != nil {
		return report, err
	}

	report.Phase = "catalog"
	scan.emit(&report, true)
	visit := directoryVisitor(visitDirectory)
	if !cleanTemporary {
		visit = s.publishedPromotionVisitor(ctx)
	}
	var checkPayload catalogPayloadCheck
	var damaged map[string]int64
	if maxIssues > 0 {
		damaged = make(map[string]int64, maxIssues)
		checkPayload = s.collectReplicaCatalogDamage(&report, damaged, maxIssues)
	}
	if err := s.validateCatalog(ctx, true, scan.observeCatalog(visit, &report), checkPayload); err != nil {
		report.Issues = nil
		return report, err
	}
	report.Phase = "payloads"
	scan.emit(&report, true)
	if err := ctx.Err(); err != nil {
		return report, err
	}
	var checkpoint *replicaVerificationCheckpoint
	if !cleanTemporary && options.VerifyCheckpoint != "" {
		checkpoint, err = s.openReplicaVerificationCheckpoint(options.VerifyCheckpoint)
		if err != nil {
			return report, err
		}
		defer func() {
			err = errors.Join(err, checkpoint.flush(), checkpoint.db.Close())
		}()
	}
	err = s.verifyPromotionFiles(ctx, !cleanTemporary, &report, scan, checkpoint, damaged, workers, maxIssues)
	return report, err
}

func (s *Store) collectReplicaCatalogDamage(report *ReplicaDataVerification, damaged map[string]int64, maxIssues int) catalogPayloadCheck {
	return func(path string, size int64) error {
		if expected, exists := damaged[path]; exists {
			if expected != size {
				return &os.PathError{Op: "validate payload reference", Path: path, Err: ErrCorrupt}
			}
			return nil
		}
		info, err := os.Lstat(filepath.Join(s.root, path))
		var reason string
		switch {
		case errors.Is(err, os.ErrNotExist):
			reason = replicaVerificationMissingBlob
		case err != nil:
			return &os.PathError{Op: "inspect payload", Path: path, Err: err}
		default:
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !info.Mode().IsRegular() || !ok || stat.Nlink != 1 {
				return &os.PathError{Op: "validate payload type", Path: path, Err: ErrCorrupt}
			}
			if info.Size() != size {
				reason = replicaVerificationSizeMismatch
			}
		}
		if reason != "" && len(report.Issues) < maxIssues {
			damaged[path] = size
			report.Issues = append(report.Issues, ReplicaVerificationIssue{Path: path, Reason: reason})
		}
		return nil
	}
}

func validatePromotionPath(path string, info os.FileInfo) error {
	if path == ".lock" || localPromotionIndex(path, info) || validBackupPath(path, info.IsDir()) {
		return nil
	}
	return &os.PathError{Op: "validate follower path", Path: path, Err: ErrCorrupt}
}

func localPromotionIndex(path string, info os.FileInfo) bool {
	return (path == recoveryIndexName || path == catalogIndexName) && info.Mode().IsRegular()
}

func promotionTemporaryFile(path string, mode os.FileMode) bool {
	name := filepath.Base(path)
	return mode.IsRegular() && strings.HasPrefix(name, ".tmp-") &&
		validReceiptID(strings.TrimPrefix(name, ".tmp-")) && validBackupPath(filepath.ToSlash(filepath.Dir(path)), true)
}

// Use the catalog view that promotion sees after removing unpublished files.
// The ordinary audit and backup paths still list every entry.
func (s *Store) publishedPromotionVisitor(ctx context.Context) directoryVisitor {
	return func(path string, visit func(os.DirEntry) error) error {
		relative, err := filepath.Rel(s.root, path)
		if err != nil {
			return err
		}
		return visitDirectory(path, func(e os.DirEntry) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if promotionTemporaryFile(filepath.Join(relative, e.Name()), e.Type()) {
				info, err := e.Info()
				if err != nil {
					return err
				}
				stat, ok := info.Sys().(*syscall.Stat_t)
				if ok && stat.Nlink == 1 && info.Mode().IsRegular() {
					return nil
				}
			}
			return visit(e)
		})
	}
}
