package objectnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sys/unix"
)

const (
	scrubRepairCheckpointPlanFile     = "plan.json"
	scrubRepairCheckpointProgressFile = "progress.json"
	scrubRepairCheckpointPayloads     = "payloads"
)

type scrubRepairCheckpointPlan struct {
	Version     int              `json:"version"`
	Destination string           `json:"destination"`
	Selection   string           `json:"selection"`
	Batch       ScrubRepairBatch `json:"batch"`
	Seal        string           `json:"seal"`
}

type scrubRepairCheckpointProgress struct {
	Plan         string `json:"plan"`
	Next         int    `json:"next"`
	Offset       int64  `json:"offset"`
	PrefixSHA256 string `json:"prefix_sha256"`
	Seal         string `json:"seal"`
}

type scrubRepairCheckpoint struct {
	dir      string
	lock     *os.File
	plan     scrubRepairCheckpointPlan
	progress scrubRepairCheckpointProgress
}

func openScrubRepairCheckpoint(directory, bundleDir string, selection scrubRepairBatchSelection) (*scrubRepairCheckpoint, error) {
	dir, err := resolveBackupDestination(directory)
	if err != nil {
		return nil, err
	}
	if !backupPathsDisjoint(dir, bundleDir) {
		return nil, fmt.Errorf("checkpoint and bundle directories must be disjoint: %w", ErrInvalid)
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	checkpoint := &scrubRepairCheckpoint{dir: dir, lock: os.NewFile(uintptr(fd), dir)}
	if err := checkpoint.lockDirectory(bundleDir); err != nil {
		_ = checkpoint.lock.Close()
		return nil, err
	}
	if err := checkpoint.load(bundleDir, selection); err != nil {
		_ = checkpoint.lock.Close()
		return nil, err
	}
	return checkpoint, nil
}

func (c *scrubRepairCheckpoint) lockDirectory(bundleDir string) error {
	info, err := c.lock.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode().Perm()&0o077 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("expected a checkpoint directory private to the current user: %w", ErrInvalid)
	}
	var parent unix.Stat_t
	if err := unix.Stat(filepath.Dir(bundleDir), &parent); err != nil {
		return err
	}
	if uint64(parent.Dev) != uint64(stat.Dev) {
		return fmt.Errorf("checkpoint and bundle must be on the same filesystem: %w", ErrInvalid)
	}
	// Check identity as well as path spelling on filesystems with case aliases.
	for path := bundleDir; ; path = filepath.Dir(path) {
		if candidate, err := os.Lstat(path); err == nil && os.SameFile(candidate, info) {
			return fmt.Errorf("checkpoint and bundle directories must be disjoint: %w", ErrInvalid)
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	if err := unix.Flock(int(c.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("lock checkpoint directory: %w", err)
	}
	return syncDirectory(filepath.Dir(c.dir))
}

func scrubRepairCheckpointSelection(selection scrubRepairBatchSelection) string {
	type evidence struct {
		ID       string
		Position *ScrubRepairReplicaSource
	}
	selected := make([]evidence, 0, len(selection.findings))
	for _, finding := range selection.findings {
		selected = append(selected, evidence{ID: finding.ID, Position: finding.Replica})
	}
	return scrubSeal(selected)
}

func (c *scrubRepairCheckpoint) load(bundleDir string, selection scrubRepairBatchSelection) error {
	if err := visitDirectory(c.dir, func(entry os.DirEntry) error {
		switch entry.Name() {
		case scrubRepairCheckpointPlanFile, scrubRepairCheckpointProgressFile, scrubRepairCheckpointPayloads:
			return nil
		default:
			return validateScrubRepairCheckpointTemp(entry)
		}
	}); err != nil {
		return err
	}
	planPath := filepath.Join(c.dir, scrubRepairCheckpointPlanFile)
	err := readScrubRepairCheckpointRecord(planPath, &c.plan)
	if errors.Is(err, os.ErrNotExist) {
		for _, name := range []string{scrubRepairCheckpointPayloads, scrubRepairCheckpointProgressFile} {
			if _, err := os.Lstat(filepath.Join(c.dir, name)); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("checkpoint files are missing their plan: %w", ErrCorrupt)
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	seal := c.plan.Seal
	c.plan.Seal = ""
	batch := c.plan.Batch
	if c.plan.Version != 1 || seal != scrubSeal(c.plan) || batch.Primary == nil || !batch.validSource() ||
		len(batch.Entries) == 0 || len(batch.Entries) > maxScrubRepairBatchObjects || !batch.validJournalReferences() {
		return fmt.Errorf("invalid repair checkpoint plan: %w", ErrCorrupt)
	}
	c.plan.Seal = seal
	if c.plan.Destination != bundleDir || c.plan.Selection != scrubRepairCheckpointSelection(selection) {
		return fmt.Errorf("checkpoint belongs to a different selection or bundle destination: %w", ErrPrecondition)
	}
	if len(batch.Entries) != len(selection.entries) || batch.Bytes != selection.bytes {
		return fmt.Errorf("checkpoint payload selection changed: %w", ErrCorrupt)
	}
	for i, entry := range selection.entries {
		if saved := batch.Entries[i]; saved.FindingID != entry.FindingID || saved.Target != entry.Target {
			return fmt.Errorf("checkpoint payload identity changed: %w", ErrCorrupt)
		}
	}
	return c.loadProgress()
}

func (c *scrubRepairCheckpoint) loadProgress() error {
	err := readScrubRepairCheckpointRecord(filepath.Join(c.dir, scrubRepairCheckpointProgressFile), &c.progress)
	if errors.Is(err, os.ErrNotExist) {
		c.progress.Plan = c.plan.Seal
		return nil
	}
	if err != nil {
		return err
	}
	progress := c.progress
	seal := progress.Seal
	progress.Seal = ""
	entries := c.plan.Batch.Entries
	if seal != scrubSeal(progress) || progress.Plan != c.plan.Seal || progress.Next < 0 || progress.Next > len(entries) ||
		progress.Offset < 0 || progress.Offset == 0 && progress.PrefixSHA256 != "" ||
		progress.Offset > 0 && (progress.Next == len(entries) || !validScrubFindingID(progress.PrefixSHA256) ||
			progress.Offset > entries[progress.Next].Target.Size ||
			progress.Offset != entries[progress.Next].Target.Size && progress.Offset%api.ObjectNodeReplicationChunkBytes != 0) {
		return fmt.Errorf("invalid repair checkpoint progress: %w", ErrCorrupt)
	}
	return nil
}

func readScrubRepairCheckpointRecord(path string, value any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !privateReplicaVerificationFile(info) {
		return ErrCorrupt
	}
	data, err := readScrubRepairRecord(path)
	if err != nil {
		return err
	}
	return decodeBackupRecord(data, value)
}

func validateScrubRepairCheckpointTemp(entry os.DirEntry) error {
	id, temporary := strings.CutPrefix(entry.Name(), ".tmp-")
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if !temporary || !validReceiptID(id) || !privateReplicaVerificationFile(info) {
		return fmt.Errorf("unexpected checkpoint file %q: %w", entry.Name(), ErrCorrupt)
	}
	return nil
}

func (c *scrubRepairCheckpoint) savePlan(destination string, selection scrubRepairBatchSelection, batch ScrubRepairBatch) error {
	c.plan = scrubRepairCheckpointPlan{Version: 1, Destination: destination, Selection: scrubRepairCheckpointSelection(selection), Batch: batch}
	c.plan.Seal = scrubSeal(c.plan)
	c.progress = scrubRepairCheckpointProgress{Plan: c.plan.Seal}
	_, err := writeJSON(filepath.Join(c.dir, scrubRepairCheckpointPlanFile), c.plan)
	return err
}

func (c *scrubRepairCheckpoint) saveProgress(next int, offset int64, digest string) error {
	p := scrubRepairCheckpointProgress{Plan: c.plan.Seal, Next: next, Offset: offset, PrefixSHA256: digest}
	p.Seal = scrubSeal(p)
	if _, err := writeJSON(filepath.Join(c.dir, scrubRepairCheckpointProgressFile), p); err != nil {
		return err
	}
	c.progress = p
	return nil
}

func (c *scrubRepairCheckpoint) stage() (string, error) {
	stage := filepath.Join(c.dir, scrubRepairCheckpointPayloads)
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		if c.progress.Next != 0 || c.progress.Offset != 0 {
			return "", fmt.Errorf("checkpoint payload directory is missing: %w", ErrCorrupt)
		}
		if err := os.Mkdir(stage, 0o700); err != nil {
			return "", err
		}
		if err := syncDirectory(c.dir); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	private, err := backupDirectory(stage)
	if err != nil {
		return "", err
	}
	entries := c.plan.Batch.Entries
	allowed := make(map[string]bool, len(entries)+1)
	for i, entry := range entries {
		if i <= c.progress.Next {
			allowed[entry.FindingID+".data"] = true
		}
	}
	allowed[scrubRepairBundleManifest] = c.progress.Next == len(entries)
	err = visitDirectory(private, func(entry os.DirEntry) error {
		if !allowed[entry.Name()] {
			if err := validateScrubRepairCheckpointTemp(entry); err != nil {
				return err
			}
			return os.Remove(filepath.Join(private, entry.Name()))
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !privateReplicaVerificationFile(info) {
			return ErrCorrupt
		}
		return nil
	})
	return private, err
}

func (c *scrubRepairCheckpoint) stagePayload(ctx context.Context, index int, target ScrubTarget, path string, buffer []byte, readRange scrubRepairRangeReader) error {
	if index < c.progress.Next {
		return verifyScrubRepairBlob(ctx, path, target, buffer)
	}
	if err := c.download(ctx, index, target, path, buffer, readRange); err != nil {
		return err
	}
	if err := verifyScrubRepairBlob(ctx, path, target, buffer); err != nil {
		return err
	}
	return c.saveProgress(index+1, 0, "")
}

func (c *scrubRepairCheckpoint) download(ctx context.Context, index int, target ScrubTarget, path string, buffer []byte, readRange scrubRepairRangeReader) error {
	offset := c.progress.Offset
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if offset == 0 {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(path, flags, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !privateReplicaVerificationFile(info) || info.Size() < offset ||
		info.Size()-offset > api.ObjectNodeReplicationChunkBytes+1 {
		return ErrCorrupt
	}
	digest := sha256.New()
	if offset > 0 {
		n, err := io.CopyBuffer(digest, contextReader{ctx, io.NewSectionReader(file, 0, offset)}, buffer)
		if err != nil {
			return err
		}
		if n != offset || hex.EncodeToString(digest.Sum(nil)) != c.progress.PrefixSHA256 {
			return fmt.Errorf("repair checkpoint staged prefix changed: %w", ErrDigest)
		}
	}
	if info.Size() > offset {
		if err := file.Truncate(offset); err != nil {
			return err
		}
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	if offset == 0 {
		if err := syncDirectory(filepath.Dir(path)); err != nil {
			return err
		}
	}
	writer := io.MultiWriter(file, digest)
	for offset < target.Size {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := min(api.ObjectNodeReplicationChunkBytes, target.Size-offset)
		if err := copyScrubRepairRange(ctx, writer, buffer, readRange, offset, length); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return err
		}
		offset += length
		if err := c.saveProgress(index, offset, hex.EncodeToString(digest.Sum(nil))); err != nil {
			return err
		}
	}
	return errors.Join(file.Sync(), file.Close())
}

func (c *scrubRepairCheckpoint) publishedBundle(ctx context.Context) (ScrubRepairBatch, error) {
	bundle := c.plan.Destination
	if c.plan.Version == 0 || c.progress.Next != len(c.plan.Batch.Entries) {
		return ScrubRepairBatch{}, fmt.Errorf("bundle destination already exists: %w", os.ErrExist)
	}
	if _, err := os.Lstat(filepath.Join(c.dir, scrubRepairCheckpointPayloads)); !errors.Is(err, os.ErrNotExist) {
		return ScrubRepairBatch{}, fmt.Errorf("bundle destination exists while checkpoint payloads remain: %w", os.ErrExist)
	}
	private, err := backupDirectory(bundle)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	published, err := readScrubRepairBatch(ctx, private)
	if err != nil || scrubSeal(published) != scrubSeal(c.plan.Batch) {
		return ScrubRepairBatch{}, fmt.Errorf("existing bundle does not match checkpoint: %w", errors.Join(ErrPrecondition, err))
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	for _, entry := range published.Entries {
		if err := verifyScrubRepairBlob(ctx, filepath.Join(private, entry.FindingID+".data"), entry.Target, buffer); err != nil {
			return ScrubRepairBatch{}, err
		}
	}
	return published, errors.Join(syncDirectory(filepath.Dir(bundle)), syncDirectory(c.dir))
}

func (c *scrubRepairCheckpoint) publish(ctx context.Context, stagePayloads func(string) error) (ScrubRepairBatch, error) {
	stage, err := c.stage()
	if err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: open checkpoint payloads: %w", err)
	}
	batch := c.plan.Batch
	remaining := batch.Bytes - c.progress.Offset
	for _, entry := range batch.Entries[:c.progress.Next] {
		remaining -= entry.Target.Size
	}
	if err := backupSpace(stage, remaining); err != nil {
		return ScrubRepairBatch{}, err
	}
	if err := stagePayloads(stage); err != nil {
		return ScrubRepairBatch{}, err
	}
	if _, err := publishStagedScrubRepairBatch(ctx, stage, c.plan.Destination, batch); err != nil {
		return ScrubRepairBatch{}, err
	}
	if err := syncDirectory(c.dir); err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: bundle was published but checkpoint directory sync failed: %w", err)
	}
	return batch, nil
}
