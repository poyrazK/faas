package objectnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type ScrubRepairReport struct {
	Version              int         `json:"version"`
	FindingID            string      `json:"finding_id"`
	Target               ScrubTarget `json:"target"`
	BackupID             string      `json:"backup_id"`
	BackupManifestSHA256 string      `json:"backup_manifest_sha256"`
	Status               string      `json:"status"`
}

// ScrubRepair previews or repairs one committed blob while the node is stopped.
// Both paths verify the backup and match the exact catalog identity.
func ScrubRepair(ctx context.Context, dataDir, backupDir, findingID string, apply bool) (ScrubRepairReport, error) {
	return scrubRepair(ctx, dataDir, backupDir, findingID, apply, nil)
}

func scrubRepair(ctx context.Context, dataDir, backupDir, findingID string, apply bool, checkpoint func(string) error) (ScrubRepairReport, error) {
	return scrubRepairUsing(ctx, dataDir, scrubRepairSource{directory: backupDir}, findingID, apply, checkpoint)
}

type scrubRepairSource struct {
	directory string
	bundle    *ScrubRepairBundle
}

type scrubRepairPayload struct {
	path                 string
	backupID             string
	backupManifestSHA256 string
}

func scrubRepairUsing(ctx context.Context, dataDir string, source scrubRepairSource, findingID string, apply bool, checkpoint func(string) error) (ScrubRepairReport, error) {
	var report ScrubRepairReport
	if !validScrubFindingID(findingID) {
		return report, fmt.Errorf("object scrub repair: invalid finding ID: %w", ErrInvalid)
	}
	directory, err := backupDirectory(source.directory)
	if err != nil {
		return report, err
	}
	source.directory = directory
	node, err := lockScrubRepairNode(ctx, dataDir, directory)
	if err != nil {
		return report, err
	}
	defer func() { _ = node.Close() }()

	finding, destination, err := node.currentScrubRepairFinding(findingID, "object", nil)
	if err != nil {
		return report, err
	}
	payload, err := source.payload(ctx, finding.Target)
	if err != nil {
		return report, err
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	status, err := node.repairScrubFinding(ctx, finding, payload.path, destination, apply, buffer, checkpoint)
	if err != nil {
		return report, err
	}
	return ScrubRepairReport{
		Version: 1, FindingID: findingID, Target: finding.Target,
		BackupID: payload.backupID, BackupManifestSHA256: payload.backupManifestSHA256, Status: status,
	}, nil
}

func lockScrubRepairNode(ctx context.Context, dataDir, sourceDir string) (*Store, error) {
	node, err := lockRepairStore(ctx, dataDir, sourceDir)
	if err != nil {
		return nil, err
	}
	if err := node.checkScrubRepairCatalog(ctx, nil, true, nil); err != nil {
		_ = node.Close()
		return nil, fmt.Errorf("object scrub repair: inspect stopped node: %w", err)
	}
	return node, nil
}

func lockRepairStore(ctx context.Context, dataDir, sourceDir string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dataDir, err := backupDirectory(dataDir)
	if err != nil {
		return nil, err
	}
	if err := checkDisjointRepairDirectories(dataDir, sourceDir); err != nil {
		return nil, err
	}
	// Startup recovery requires the current blob to exist at its catalog size.
	// Inspect the stopped node under its lock even when it cannot start.
	return lockStore(dataDir)
}

// The repair already holds the follower's lock. Acquire the external lock in
// the same order as replica-scrub and use only that directory for findings.
func (s *Store) lockReplicaRepairEvidence(bundleDir, scrubStateDir string, otherSources ...string) (*Store, error) {
	stateDir, err := replicaScrubStateDirectory(s.root, scrubStateDir, false)
	if err != nil {
		return nil, fmt.Errorf("object replica repair: open scrub state: %w", err)
	}
	if stateDir == "" {
		return nil, fmt.Errorf("object replica repair: scrub state directory: %w", os.ErrNotExist)
	}
	for _, directory := range append([]string{s.root, bundleDir}, otherSources...) {
		if err := checkDisjointRepairDirectories(directory, stateDir); err != nil {
			return nil, err
		}
	}
	if err := checkScrubRepairDirectories(stateDir, filepath.Join(stateDir, "findings")); err != nil {
		return nil, fmt.Errorf("object replica repair: inspect scrub state: %w", err)
	}
	state, err := lockStore(stateDir)
	if err != nil {
		return nil, fmt.Errorf("object replica repair: lock scrub state: %w", err)
	}
	s.scrubRoot = stateDir
	return state, nil
}

func checkDisjointRepairDirectories(a, b string) error {
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		contains, err := directoryContainsDirectory(pair[0], pair[1])
		if err != nil {
			return err
		}
		if contains {
			return fmt.Errorf("object repair: directories %q and %q must be disjoint: %w", a, b, ErrInvalid)
		}
	}
	return nil
}

func (s *Store) currentScrubRepairFinding(findingID, kind string, journal map[string]scrubRepairRetainedBlob) (scrubFindingRecord, string, error) {
	finding, err := s.readScrubFinding(findingID)
	if err != nil {
		return finding, "", fmt.Errorf("object scrub repair: read finding: %w", err)
	}
	if finding.Target.Kind != kind {
		return finding, "", fmt.Errorf("object scrub repair: finding must refer to a target of kind %q: %w", kind, ErrInvalid)
	}
	var destination string
	if kind == scrubJournalBlob {
		destination, err = s.scrubRepairJournalPath(finding.Target, journal)
	} else {
		destination, err = s.scrubRepairBlobPath(finding.Target, time.Now())
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = fmt.Errorf("%w: %w", ErrPrecondition, err)
		}
		return finding, "", fmt.Errorf("object scrub repair: inspect finding's catalog entry: %w", err)
	}
	return finding, destination, nil
}

type scrubRepairReplacementError struct{ error }

func (err scrubRepairReplacementError) Unwrap() error { return err.error }

func (s *Store) repairScrubFinding(ctx context.Context, finding scrubFindingRecord, source, destination string, apply bool, buffer []byte, checkpoint func(string) error) (string, error) {
	target := finding.Target
	if err := verifyScrubRepairBlob(ctx, source, target, buffer); err != nil {
		return "", scrubRepairReplacementError{fmt.Errorf("object scrub repair: check replacement bytes: %w", err)}
	}
	healthy, err := scrubRepairBlobMatches(ctx, destination, target, buffer)
	if err != nil {
		return "", fmt.Errorf("object scrub repair: check current blob bytes: %w", err)
	}
	status := "ready"
	if healthy {
		status = "already_healthy"
	}
	if !apply {
		return status, nil
	}
	stagingDir := filepath.Join(s.root, "staging")
	if !healthy {
		if err := publishScrubRepairBlob(ctx, target, source, destination, stagingDir, buffer, checkpoint); err != nil {
			return "", fmt.Errorf("object scrub repair: publish replacement: %w", err)
		}
		status = "repaired"
	}
	// A retry may follow a rename whose directory sync or verification did not
	// finish. Establish durability before recording the finding as verified.
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		return "", fmt.Errorf("object scrub repair: sync blob directory: %w", err)
	}
	if err := syncDirectory(stagingDir); err != nil {
		return "", fmt.Errorf("object scrub repair: sync staging directory: %w", err)
	}
	if err := verifyScrubRepairBlob(ctx, destination, target, buffer); err != nil {
		return "", fmt.Errorf("object scrub repair: read back blob: %w", err)
	}
	if err := s.saveScrubFinding(scrubState{ScrubStatus: ScrubStatus{RunID: finding.RunID, Replica: finding.Replica}}, target, "", ""); err != nil {
		return "", fmt.Errorf("object scrub repair: record verification: %w", err)
	}
	return status, nil
}

func (source scrubRepairSource) payload(ctx context.Context, target ScrubTarget) (scrubRepairPayload, error) {
	if source.bundle == nil {
		return scrubRepairBackupPayload(ctx, source.directory, target)
	}
	if source.bundle.Target != target {
		return scrubRepairPayload{}, fmt.Errorf("object scrub repair: bundle and on-node finding disagree: %w", ErrPrecondition)
	}
	return scrubRepairPayload{
		path:                 filepath.Join(source.directory, scrubRepairBundleBlob),
		backupID:             source.bundle.BackupID,
		backupManifestSHA256: source.bundle.BackupManifestSHA256,
	}, nil
}

func scrubRepairBackupPayload(ctx context.Context, backupDir string, target ScrubTarget) (scrubRepairPayload, error) {
	backup, err := VerifyBackup(ctx, backupDir)
	if err != nil {
		return scrubRepairPayload{}, fmt.Errorf("object scrub repair: verify backup: %w", err)
	}
	sourceNode := &Store{root: filepath.Join(backupDir, "data")}
	path, err := sourceNode.scrubRepairBlobPath(target, time.Time{})
	if err != nil {
		return scrubRepairPayload{}, fmt.Errorf("object scrub repair: backup must contain the exact bucket generation and object blob: %w", err)
	}
	return scrubRepairPayload{
		path: path, backupID: backup.ID, backupManifestSHA256: backup.ManifestSHA256,
	}, nil
}

type scrubRepairRetainedBlob struct {
	size int64
	ref  ScrubRepairJournalReference
}

func (s *Store) checkScrubRepairCatalog(ctx context.Context, journal map[string]scrubRepairRetainedBlob, checkUnselectedPayloads bool, observeEntry func(JournalEntry)) error {
	if err := checkScrubRepairDirectories(s.scrubPath(""), s.scrubPath("findings"), filepath.Join(s.root, "receipts"), filepath.Join(s.root, "staging")); err != nil {
		return err
	}
	if err := requireScrubRepairRecord(filepath.Join(s.root, "format.json")); err != nil {
		return err
	}
	version, err := nodeFormatVersion(s.root)
	if err != nil {
		return err
	}
	if err := requireScrubRepairRecord(filepath.Join(s.root, "recovery.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := s.validateRecoveryCatalog(version); err != nil {
		return err
	}
	if version >= 4 {
		if err := checkScrubRepairDirectories(s.replicationPath("")); err != nil {
			return err
		}
		if err := s.validateSettledReplicationJournal(ctx, true, visitDirectory, func(entry JournalEntry) error {
			if observeEntry != nil {
				observeEntry(entry)
			}
			if blob := entry.Blob; blob != nil {
				if previous, selected := journal[blob.SHA256]; selected {
					if previous.ref.Sequence != 0 && previous.size != blob.Size {
						return ErrCorrupt
					}
					journal[blob.SHA256] = scrubRepairRetainedBlob{
						size: blob.Size,
						ref:  ScrubRepairJournalReference{Sequence: entry.Sequence, Hash: entry.Hash},
					}
					return nil
				}
			}
			if checkUnselectedPayloads {
				return s.validateReplicationPayload(entry, nil)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("validate settled replication catalog: %w", err)
		}
	} else if _, err := os.Lstat(s.replicationPath("")); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("object scrub repair: node format and replication state disagree: %w", ErrCorrupt)
	}
	return visitDirectory(filepath.Join(s.root, "receipts"), func(e os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		if !e.Type().IsRegular() {
			return ErrCorrupt
		}
		if strings.HasPrefix(name, ".tmp-") && validReceiptID(strings.TrimPrefix(name, ".tmp-")) {
			return nil // Startup may clean abandoned pre-publication files.
		}
		id := strings.TrimSuffix(name, ".json")
		if name != id+".json" || !validReceiptID(id) {
			return ErrCorrupt
		}
		receipt, err := s.readReceipt(id)
		if err != nil {
			return err
		}
		if receipt.Status == receiptCommitting {
			return fmt.Errorf("unsettled write receipt: %w", ErrRecoveryBusy)
		}
		return nil
	})
}

// The settled journal established these references under the process lock.
// A selected payload may be missing or damaged and is checked during repair.
func (s *Store) scrubRepairJournalPath(target ScrubTarget, journal map[string]scrubRepairRetainedBlob) (string, error) {
	if s.replication == nil || s.replication.StreamID != target.StreamID {
		return "", ErrReplicationFork
	}
	blob := journal[target.SHA256]
	if blob.ref.Sequence == 0 {
		return "", fmt.Errorf("payload has no retained follower journal reference: %w", ErrPrecondition)
	}
	if blob.size != target.Size {
		return "", ErrCorrupt
	}
	return s.replicationPath("blobs/" + target.SHA256 + ".data"), nil
}

func (s *Store) scrubRepairBlobPath(target ScrubTarget, at time.Time) (string, error) {
	path, err := s.scrubRepairCatalogPath(target)
	if err != nil {
		return "", err
	}
	current, err := s.checkScrubTargetCurrent(target, false, at)
	if err != nil {
		return "", err
	}
	if !current {
		return "", ErrPrecondition
	}
	return path, nil
}

func (s *Store) scrubRepairCatalogPath(target ScrubTarget) (string, error) {
	bucketDir := s.bucketPath(target.Bucket)
	if err := checkScrubRepairDirectories(filepath.Join(s.root, "buckets"), bucketDir); err != nil {
		return "", err
	}
	if err := requireScrubRepairRecord(filepath.Join(bucketDir, "bucket.json")); err != nil {
		return "", err
	}
	var directory string
	switch target.Kind {
	case "object":
		directory = s.objectPath(target.Bucket, target.Key)
		if err := checkScrubRepairDirectories(filepath.Dir(directory), directory); err != nil {
			return "", err
		}
		if err := requireScrubRepairRecord(filepath.Join(directory, "current.json")); err != nil {
			return "", err
		}
	case "part":
		directory = s.partPath(target.UploadID, target.PartNumber)
	default:
		return "", ErrInvalid
	}
	return filepath.Join(directory, target.BlobID+".data"), nil
}

func checkScrubRepairDirectories(directories ...string) error {
	for _, directory := range directories {
		info, err := os.Lstat(directory)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return ErrCorrupt
		}
	}
	return nil
}

func requireScrubRepairRecord(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrCorrupt
	}
	return nil
}

func scrubRepairBlobMatches(ctx context.Context, path string, target ScrubTarget, buffer []byte) (bool, error) {
	reason, _, err := scrubRepairPayloadDamage(ctx, path, target, buffer)
	return reason == "" && err == nil, err
}

func scrubRepairPayloadDamage(ctx context.Context, path string, target ScrubTarget, buffer []byte) (reason, digest string, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing_blob", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !info.Mode().IsRegular() || !ok || stat.Nlink != 1 {
		return "", "", fmt.Errorf("blob must be a regular file without aliases: %w", ErrCorrupt)
	}
	if info.Size() != target.Size {
		return "size_mismatch", "", nil
	}
	digest, err = copyBackupFile(ctx, path, "", target.Size, buffer)
	if err != nil {
		return "", "", err
	}
	if digest != target.SHA256 {
		return "checksum_mismatch", digest, nil
	}
	return "", digest, nil
}

func downloadScrubRepairPayload(ctx context.Context, target ScrubTarget, path string, buffer []byte, readRange scrubRepairRangeReader) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	for offset := int64(0); offset < target.Size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := min(api.ObjectNodeReplicationChunkBytes, target.Size-offset)
		if err := copyScrubRepairRange(ctx, file, buffer, readRange, offset, length); err != nil {
			return err
		}
		offset += length
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	return verifyScrubRepairBlob(ctx, path, target, buffer)
}

type scrubRepairRangeReader func(context.Context, int64, int64) (io.ReadCloser, error)

func copyScrubRepairRange(ctx context.Context, dest io.Writer, buffer []byte, readRange scrubRepairRangeReader, offset, length int64) error {
	body, err := readRange(ctx, offset, length)
	if err != nil {
		return err
	}
	n, err := io.CopyBuffer(dest, io.LimitReader(contextReader{ctx, body}, length+1), buffer)
	if err := errors.Join(err, body.Close()); err != nil {
		return err
	}
	if n < length {
		return io.ErrUnexpectedEOF
	}
	if n > length {
		return ErrCorrupt
	}
	return nil
}

func verifyScrubRepairBlob(ctx context.Context, path string, target ScrubTarget, buffer []byte) error {
	matches, err := scrubRepairBlobMatches(ctx, path, target, buffer)
	if err != nil {
		return err
	}
	if !matches {
		return ErrDigest
	}
	return nil
}

func publishScrubRepairBlob(ctx context.Context, target ScrubTarget, source, destination, stagingDir string, buffer []byte, checkpoint func(string) error) error {
	stage := filepath.Join(stagingDir, ".tmp-"+uuid.NewString())
	defer func() { _ = os.Remove(stage) }()
	if err := copyVerifiedScrubRepairBlob(ctx, source, stage, target, buffer); err != nil {
		return err
	}
	if err := backupCheckpoint(ctx, checkpoint, "ready"); err != nil {
		return err
	}
	if err := os.Rename(stage, destination); err != nil {
		return err
	}
	return backupCheckpoint(ctx, checkpoint, "published")
}

func copyVerifiedScrubRepairBlob(ctx context.Context, source, destination string, target ScrubTarget, buffer []byte) error {
	digest, err := copyBackupFile(ctx, source, destination, target.Size, buffer)
	if err != nil {
		return err
	}
	if digest != target.SHA256 {
		return ErrDigest
	}
	return verifyScrubRepairBlob(ctx, destination, target, buffer)
}
