package objectnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	scrubRepairBatchVersion           = 1
	scrubRepairReplicaBatchVersion    = 2
	scrubRepairPrimaryBatchVersion    = 3
	scrubRepairMixedBatchVersion      = 4
	scrubRepairDonorBatchVersion      = 5
	maxScrubRepairBatchObjects        = 100
	maxScrubRepairBatchBytes          = maxScrubRepairBatchObjects * api.MaxObjectUploadBytes
	DefaultScrubRepairBatchMaxObjects = 32
	DefaultScrubRepairBatchMaxBytes   = 16 << 30
)

type ScrubRepairBatchLimits struct {
	MaxObjects int
	MaxBytes   int64
}

type ScrubRepairBatchEntry struct {
	FindingID        string                       `json:"finding_id"`
	Target           ScrubTarget                  `json:"target"`
	JournalReference *ScrubRepairJournalReference `json:"journal_reference,omitempty"`
}

// ScrubRepairJournalReference identifies the retained source record that
// attested to a journal payload's size and digest.
type ScrubRepairJournalReference struct {
	Sequence int64  `json:"sequence"`
	Hash     string `json:"hash"`
}

type ScrubRepairBatch struct {
	Version              int                       `json:"version"`
	BackupID             string                    `json:"backup_id,omitempty"`
	BackupManifestSHA256 string                    `json:"backup_manifest_sha256,omitempty"`
	Replica              *ScrubRepairReplicaSource `json:"replica,omitempty"`
	Primary              *ScrubRepairPrimarySource `json:"primary,omitempty"`
	FollowerID           string                    `json:"follower_id,omitempty"`
	JournalBaseSequence  int64                     `json:"journal_base_sequence,omitempty"`
	Bytes                int64                     `json:"bytes"`
	Entries              []ScrubRepairBatchEntry   `json:"entries"`
}

// ScrubRepairReplicaSource records the settled follower position from which the
// selected blobs were copied.
type ScrubRepairReplicaSource struct {
	StreamID        string `json:"stream_id"`
	NodeID          string `json:"node_id"`
	AppliedSequence int64  `json:"applied_sequence"`
	AppliedHash     string `json:"applied_hash"`
}

type scrubRepairBatchRecord struct {
	ScrubRepairBatch
	Seal string `json:"seal"`
}

type ScrubRepairBatchResult struct {
	ScrubRepairBatchEntry
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type ScrubRepairBatchReport struct {
	Version              int                       `json:"version"`
	BackupID             string                    `json:"backup_id,omitempty"`
	BackupManifestSHA256 string                    `json:"backup_manifest_sha256,omitempty"`
	Replica              *ScrubRepairReplicaSource `json:"replica,omitempty"`
	Primary              *ScrubRepairPrimarySource `json:"primary,omitempty"`
	JournalBaseSequence  int64                     `json:"journal_base_sequence,omitempty"`
	Destination          *ScrubRepairReplicaSource `json:"destination,omitempty"`
	Apply                bool                      `json:"apply"`
	Passed               bool                      `json:"passed"`
	Entries              []ScrubRepairBatchResult  `json:"entries"`
}

// PrepareScrubRepairBatch verifies one trusted backup and packages the exact
// blobs for the selected findings. It does not access the destination node.
func PrepareScrubRepairBatch(ctx context.Context, backupDir, findingsPath, bundleDir string, limits ScrubRepairBatchLimits) (ScrubRepairBatch, error) {
	return prepareScrubRepairBatch(ctx, backupDir, findingsPath, bundleDir, limits, false)
}

// PrepareScrubRepairBatchFromReplica locks a paused follower with a settled
// journal and packages its exact copies of the selected blobs.
func PrepareScrubRepairBatchFromReplica(ctx context.Context, replicaDir, findingsPath, bundleDir string, limits ScrubRepairBatchLimits) (ScrubRepairBatch, error) {
	return prepareScrubRepairBatch(ctx, replicaDir, findingsPath, bundleDir, limits, true)
}

func prepareScrubRepairBatch(ctx context.Context, sourceDir, findingsPath, bundleDir string, limits ScrubRepairBatchLimits, fromReplica bool) (ScrubRepairBatch, error) {
	var batch ScrubRepairBatch
	if err := ctx.Err(); err != nil {
		return batch, err
	}
	selection, err := readScrubRepairBatchFindings(findingsPath, limits, fromReplica)
	if err != nil {
		return batch, err
	}
	return prepareLocalScrubRepairBatch(ctx, sourceDir, bundleDir, selection, fromReplica, nil)
}

func prepareLocalScrubRepairBatch(ctx context.Context, sourceDir, bundleDir string, selection scrubRepairBatchSelection, fromReplica bool, expected *ScrubRepairReplicaSource) (ScrubRepairBatch, error) {
	var batch ScrubRepairBatch
	sourceDir, err := backupDirectory(sourceDir)
	if err != nil {
		return batch, err
	}
	bundleDir, err = backupDestination(bundleDir)
	if err != nil {
		return batch, err
	}
	if !backupPathsDisjoint(sourceDir, bundleDir) {
		return batch, fmt.Errorf("object scrub repair batch: source and bundle directories must be disjoint: %w", ErrInvalid)
	}
	var source *Store
	var journal map[string]scrubRepairRetainedBlob
	prepared := ScrubRepairBatch{Bytes: selection.bytes, Entries: selection.entries}
	if fromReplica {
		journal = selectedScrubRepairJournal(prepared.Entries)
		source, err = openScrubRepairReplica(ctx, sourceDir, journal)
		if err != nil {
			return batch, fmt.Errorf("object scrub repair batch: inspect paused follower: %w", err)
		}
		defer func() { _ = source.Close() }()
		prepared.Version = scrubRepairReplicaBatchVersion
		position := replicaScrubPosition(source.replication)
		prepared.Replica = &position
		if expected != nil && !scrubRepairSourceMatches(expected, &position) {
			return batch, fmt.Errorf("object scrub repair batch: donor identity or position changed: %w", ErrReplicationFork)
		}
		if len(journal) != 0 {
			if err := source.prepareDonorJournalBatch(ctx, &prepared, selection.findings, journal); err != nil {
				return batch, err
			}
		} else if expected != nil {
			if _, err := source.verifyScrubRepairDonor(ctx, selection.findings); err != nil {
				return batch, err
			}
		}
	} else {
		backup, err := VerifyBackup(ctx, sourceDir)
		if err != nil {
			return batch, fmt.Errorf("object scrub repair batch: verify backup: %w", err)
		}
		source = &Store{root: filepath.Join(sourceDir, "data")}
		prepared.Version, prepared.BackupID, prepared.BackupManifestSHA256 = scrubRepairBatchVersion, backup.ID, backup.ManifestSHA256
	}
	return publishScrubRepairBatch(ctx, bundleDir, prepared, func(stage string) error {
		buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
		for _, entry := range prepared.Entries {
			var path string
			var err error
			if entry.Target.Kind == scrubJournalBlob {
				path, err = source.scrubRepairJournalPath(entry.Target, journal)
			} else {
				path, err = source.scrubRepairBlobPath(entry.Target, time.Time{})
			}
			if err != nil {
				return fmt.Errorf("object scrub repair batch: find exact source blob for %s: %w", entry.FindingID, err)
			}
			stagedBlob := filepath.Join(stage, entry.FindingID+".data")
			if err := copyVerifiedScrubRepairBlob(ctx, path, stagedBlob, entry.Target, buffer); err != nil {
				return fmt.Errorf("object scrub repair batch: copy source blob for %s: %w", entry.FindingID, err)
			}
		}
		return nil
	})
}

func publishScrubRepairBatch(ctx context.Context, bundleDir string, prepared ScrubRepairBatch, stagePayloads func(string) error) (ScrubRepairBatch, error) {
	stage, err := os.MkdirTemp(filepath.Dir(bundleDir), ".object-scrub-repair-batch-")
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := stagePayloads(stage); err != nil {
		return ScrubRepairBatch{}, err
	}
	return publishStagedScrubRepairBatch(ctx, stage, bundleDir, prepared)
}

func publishStagedScrubRepairBatch(ctx context.Context, stage, bundleDir string, prepared ScrubRepairBatch) (ScrubRepairBatch, error) {
	record := scrubRepairBatchRecord{ScrubRepairBatch: prepared}
	record.Seal = scrubSeal(record)
	if _, err := writeJSON(filepath.Join(stage, scrubRepairBundleManifest), record); err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: write manifest: %w", err)
	}
	if err := publishBackupDirectory(ctx, stage, bundleDir, nil); err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: publish bundle: %w", err)
	}
	return prepared, nil
}

func openScrubRepairReplica(ctx context.Context, directory string, journal map[string]scrubRepairRetainedBlob) (*Store, error) {
	replica, err := lockStore(directory)
	if err != nil {
		return nil, err
	}
	// Check the settled catalog. Only the selected payloads are needed as
	// evidence or copied into a bundle.
	if err := replica.checkScrubRepairCatalog(ctx, journal, false, nil); err != nil {
		_ = replica.Close()
		return nil, err
	}
	if replica.replication == nil || replica.replication.Role != "follower" || !validReceiptID(replica.replication.NodeID) {
		_ = replica.Close()
		return nil, fmt.Errorf("repair source must be a follower with a recorded node identity: %w", ErrInvalid)
	}
	return replica, nil
}

func selectedScrubRepairJournal(entries []ScrubRepairBatchEntry) map[string]scrubRepairRetainedBlob {
	selected := make(map[string]scrubRepairRetainedBlob)
	for _, entry := range entries {
		if entry.Target.Kind == scrubJournalBlob {
			selected[entry.Target.SHA256] = scrubRepairRetainedBlob{}
		}
	}
	return selected
}

func (s *Store) prepareDonorJournalBatch(ctx context.Context, batch *ScrubRepairBatch, findings []ScrubFindingView, journal map[string]scrubRepairRetainedBlob) error {
	followerID, err := s.verifyScrubRepairDonor(ctx, findings)
	if err != nil {
		return err
	}
	batch.Version, batch.FollowerID, batch.JournalBaseSequence = scrubRepairDonorBatchVersion, followerID, s.replication.BaseSequence
	for i, entry := range batch.Entries {
		if entry.Target.Kind != scrubJournalBlob {
			continue
		}
		if _, err := s.scrubRepairJournalPath(entry.Target, journal); err != nil {
			return fmt.Errorf("object scrub repair batch: find retained donor reference for %s: %w", entry.FindingID, err)
		}
		ref := journal[entry.Target.SHA256].ref
		batch.Entries[i].JournalReference = &ref
	}
	return nil
}

func (s *Store) verifyScrubRepairDonor(ctx context.Context, findings []ScrubFindingView) (string, error) {
	head := s.replication.ReplicationStatus
	return verifyScrubRepairFindings(head, findings, func(sequence int64, hash string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if sequence < head.BaseSequence {
			return ErrReplicaReseed
		}
		if sequence > head.AppliedSequence {
			return ErrReplicationFork
		}
		if sequence == head.BaseSequence {
			if hash != head.BaseHash {
				return ErrReplicationFork
			}
			return nil
		}
		entry, err := s.readJournal(sequence)
		if err != nil {
			return err
		}
		if hash != entry.Hash {
			return ErrReplicationFork
		}
		return nil
	})
}

type scrubRepairBatchSelection struct {
	findings []ScrubFindingView
	entries  []ScrubRepairBatchEntry
	bytes    int64
}

func readScrubRepairBatchFindings(path string, limits ScrubRepairBatchLimits, allowJournal bool) (scrubRepairBatchSelection, error) {
	if limits.MaxObjects < 1 || limits.MaxObjects > maxScrubRepairBatchObjects || limits.MaxBytes < 1 || limits.MaxBytes > maxScrubRepairBatchBytes {
		return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: object limit must be in 1..%d and byte limit in 1..%d: %w",
			maxScrubRepairBatchObjects, maxScrubRepairBatchBytes, ErrInvalid)
	}
	body, err := readScrubRepairRecord(path)
	if err != nil {
		return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: read exported findings: %w", err)
	}
	var findings []ScrubFindingView
	if !utf8.Valid(body) || json.Unmarshal(body, &findings) != nil {
		return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: expected a JSON array of exported findings: %w", ErrInvalid)
	}
	if len(findings) == 0 || len(findings) > limits.MaxObjects {
		return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: select between 1 and %d findings: %w", limits.MaxObjects, ErrInvalid)
	}
	entries := make([]ScrubRepairBatchEntry, 0, len(findings))
	for i, finding := range findings {
		kind := finding.Target.Kind
		if !finding.CurrentKnown || !finding.Current || !validScrubFinding(finding.ScrubFinding) || kind != "object" && finding.Replica == nil {
			return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: finding %d must describe a current payload: %w", i+1, ErrInvalid)
		}
		if kind == scrubJournalBlob && !allowJournal {
			return scrubRepairBatchSelection{}, fmt.Errorf("object scrub repair batch: journal findings require --source or --replica-dir: %w", ErrInvalid)
		}
		entries = append(entries, ScrubRepairBatchEntry{FindingID: finding.ID, Target: finding.Target})
	}
	total, err := validateScrubRepairBatchEntries(entries, limits.MaxBytes)
	return scrubRepairBatchSelection{findings: findings, entries: entries, bytes: total}, err
}

func validateScrubRepairBatchEntries(entries []ScrubRepairBatchEntry, maxBytes int64) (int64, error) {
	type targetKey struct {
		bucket, key, upload, digest string
		part                        int32
	}
	seen := make(map[targetKey]bool, len(entries))
	var total int64
	for _, entry := range entries {
		target := entry.Target
		if !validScrubTarget(target) || entry.FindingID != scrubSeal(target) {
			return 0, fmt.Errorf("object scrub repair batch: invalid finding identity: %w", ErrCorrupt)
		}
		key := targetKey{bucket: target.Bucket, key: target.Key, upload: target.UploadID, part: target.PartNumber}
		if target.Kind == scrubJournalBlob {
			key.digest = target.SHA256
		}
		if seen[key] {
			return 0, fmt.Errorf("object scrub repair batch: duplicate target in finding %s: %w", entry.FindingID, ErrInvalid)
		}
		seen[key] = true
		if target.Size > maxBytes-total {
			return 0, fmt.Errorf("object scrub repair batch: selection exceeds byte limit %d: %w", maxBytes, ErrCapacity)
		}
		total += target.Size
	}
	return total, nil
}

func validScrubRepairCatalogTarget(target ScrubTarget) bool {
	return (target.Kind == "object" || target.Kind == "part") && validScrubTarget(target)
}

func readScrubRepairBatch(ctx context.Context, directory string) (ScrubRepairBatch, error) {
	var record scrubRepairBatchRecord
	body, err := readScrubRepairRecord(filepath.Join(directory, scrubRepairBundleManifest))
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	if decodeBackupRecord(body, &record) != nil {
		return ScrubRepairBatch{}, ErrCorrupt
	}
	seal := record.Seal
	record.Seal = ""
	batch := record.ScrubRepairBatch
	if seal != scrubSeal(record) || !batch.validSource() ||
		len(batch.Entries) == 0 || len(batch.Entries) > maxScrubRepairBatchObjects {
		return ScrubRepairBatch{}, ErrCorrupt
	}
	total, err := validateScrubRepairBatchEntries(batch.Entries, maxScrubRepairBatchBytes)
	if err != nil || batch.Bytes != total || !batch.validJournalReferences() {
		return ScrubRepairBatch{}, ErrCorrupt
	}
	files := make(map[string]bool, len(batch.Entries)+1)
	files[scrubRepairBundleManifest] = true
	for _, entry := range batch.Entries {
		files[entry.FindingID+".data"] = true
	}
	if err := visitDirectory(directory, func(e os.DirEntry) error {
		if !files[e.Name()] {
			return fmt.Errorf("unexpected bundle entry: %w", ErrCorrupt)
		}
		return ctx.Err()
	}); err != nil {
		return ScrubRepairBatch{}, err
	}
	// Each expected blob is checked independently so a missing or damaged
	// payload can be reported alongside the other objects.
	return batch, nil
}

func (batch ScrubRepairBatch) validSource() bool {
	if batch.Version < scrubRepairPrimaryBatchVersion && (batch.Primary != nil || batch.FollowerID != "") {
		return false
	}
	switch batch.Version {
	case scrubRepairBatchVersion:
		return batch.Replica == nil && validReceiptID(batch.BackupID) && validScrubFindingID(batch.BackupManifestSHA256)
	case scrubRepairReplicaBatchVersion:
		return batch.BackupID == "" && batch.BackupManifestSHA256 == "" && batch.Replica.valid()
	case scrubRepairPrimaryBatchVersion, scrubRepairMixedBatchVersion:
		return batch.BackupID == "" && batch.BackupManifestSHA256 == "" && batch.Replica == nil &&
			batch.Primary.valid() && validReceiptID(batch.FollowerID) && batch.FollowerID != batch.Primary.NodeID
	case scrubRepairDonorBatchVersion:
		return batch.BackupID == "" && batch.BackupManifestSHA256 == "" && batch.Primary == nil &&
			batch.Replica.valid() && validReceiptID(batch.FollowerID) && batch.FollowerID != batch.Replica.NodeID
	default:
		return false
	}
}

func (batch ScrubRepairBatch) validJournalReferences() bool {
	var source *ScrubRepairReplicaSource
	switch batch.Version {
	case scrubRepairMixedBatchVersion:
		if batch.Primary != nil {
			source = &batch.Primary.ScrubRepairReplicaSource
		}
	case scrubRepairDonorBatchVersion:
		source = batch.Replica
	}
	hasJournal := false
	for _, entry := range batch.Entries {
		ref := entry.JournalReference
		if entry.Target.Kind != scrubJournalBlob {
			if ref != nil {
				return false
			}
			continue
		}
		hasJournal = true
		if source == nil || entry.Target.StreamID != source.StreamID ||
			batch.JournalBaseSequence < 0 || ref == nil || ref.Sequence <= batch.JournalBaseSequence ||
			ref.Sequence > source.AppliedSequence || !validScrubFindingID(ref.Hash) ||
			ref.Sequence == source.AppliedSequence && ref.Hash != source.AppliedHash {
			return false
		}
	}
	return hasJournal || source == nil && batch.JournalBaseSequence == 0
}

func (r *ScrubRepairReplicaSource) valid() bool {
	return r != nil && validReceiptID(r.StreamID) && validReceiptID(r.NodeID) &&
		r.AppliedSequence >= 0 && r.AppliedSequence <= api.ObjectNodeReplicationMaxSequence &&
		validScrubFindingID(r.AppliedHash) && (r.AppliedSequence != 0 || r.AppliedHash == replicationGenesis(r.StreamID))
}

// ScrubRepairBatchFromBundle previews or applies a batch with one offline node
// lock. The report includes successful entries even if another entry fails.
func ScrubRepairBatchFromBundle(ctx context.Context, dataDir, bundleDir string, apply bool) (ScrubRepairBatchReport, error) {
	return scrubRepairBatchFromBundle(ctx, dataDir, bundleDir, nil, apply, nil)
}

// ReplicaScrubRepairBatchFromBundle uses a paused follower's external scrub
// findings. An empty scrubStateDir selects the default replica-scrub sibling.
func ReplicaScrubRepairBatchFromBundle(ctx context.Context, dataDir, bundleDir, scrubStateDir string, apply bool) (ScrubRepairBatchReport, error) {
	return scrubRepairBatchFromBundle(ctx, dataDir, bundleDir, &scrubStateDir, apply, nil)
}

func scrubRepairBatchFromBundle(ctx context.Context, dataDir, bundleDir string, replicaStateDir *string, apply bool, checkpoint func(string) error) (ScrubRepairBatchReport, error) {
	bundleDir, err := backupDirectory(bundleDir)
	if err != nil {
		return ScrubRepairBatchReport{}, err
	}
	batch, err := readScrubRepairBatch(ctx, bundleDir)
	if err != nil {
		return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: read bundle: %w", err)
	}
	if replicaStateDir == nil {
		if batch.FollowerID != "" {
			return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: follower-bound bundles require replica-scrub-repair-batch: %w", ErrInvalid)
		}
		for _, entry := range batch.Entries {
			if entry.Target.Kind == "part" {
				return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: multipart parts require replica-scrub-repair-batch: %w", ErrInvalid)
			}
		}
	}
	node, err := lockRepairStore(ctx, dataDir, bundleDir)
	if err != nil {
		return ScrubRepairBatchReport{}, err
	}
	defer func() { _ = node.Close() }()
	if replicaStateDir != nil {
		state, err := node.lockReplicaRepairEvidence(bundleDir, *replicaStateDir)
		if err != nil {
			return ScrubRepairBatchReport{}, err
		}
		defer func() { _ = state.Close() }()
	}
	journal := selectedScrubRepairJournal(batch.Entries)
	// A paused follower can receive separate bundles for damaged payloads.
	// Validate its whole journal chain and check each selected file in repair.
	if err := node.checkScrubRepairCatalog(ctx, journal, replicaStateDir == nil, nil); err != nil {
		return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair: inspect stopped node: %w", err)
	}
	var destination *ScrubRepairReplicaSource
	if replicaStateDir != nil {
		if node.replication == nil || node.replication.Role != "follower" {
			return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: destination must be a paused follower: %w", ErrInvalid)
		}
		position := replicaScrubPosition(node.replication)
		if !position.valid() {
			return ScrubRepairBatchReport{}, ErrCorrupt
		}
		destination = &position
		if batch.FollowerID != "" && position.NodeID != batch.FollowerID ||
			batch.Primary != nil && position.StreamID != batch.Primary.StreamID {
			return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: bundle belongs to a different follower: %w", ErrReplicationFork)
		}
	}
	if batch.Replica != nil && (node.replication == nil || node.replication.StreamID != batch.Replica.StreamID) {
		return ScrubRepairBatchReport{}, fmt.Errorf("object scrub repair batch: replica belongs to a different replication stream: %w", ErrReplicationFork)
	}
	report := ScrubRepairBatchReport{
		Version: batch.Version, BackupID: batch.BackupID, BackupManifestSHA256: batch.BackupManifestSHA256, Replica: batch.Replica,
		Primary: batch.Primary, JournalBaseSequence: batch.JournalBaseSequence, Destination: destination, Apply: apply,
		Entries: make([]ScrubRepairBatchResult, len(batch.Entries)),
	}
	for i, entry := range batch.Entries {
		report.Entries[i] = ScrubRepairBatchResult{ScrubRepairBatchEntry: entry, Status: "not_processed"}
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	var unsuccessful int
	for i, entry := range batch.Entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		result := &report.Entries[i]
		source := filepath.Join(bundleDir, entry.FindingID+".data")
		if err := node.repairScrubBatchResult(ctx, result, journal, source, apply, buffer, checkpoint); err != nil {
			unsuccessful++
		}
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report.Passed = unsuccessful == 0
	if !report.Passed {
		return report, fmt.Errorf("object scrub repair batch: %d of %d entries require attention", unsuccessful, len(batch.Entries))
	}
	return report, nil
}

func (s *Store) repairScrubBatchResult(ctx context.Context, result *ScrubRepairBatchResult, journal map[string]scrubRepairRetainedBlob, source string, apply bool, buffer []byte, checkpoint func(string) error) error {
	status, err := s.repairScrubBatchEntry(ctx, result.ScrubRepairBatchEntry, journal, source, apply, buffer, checkpoint)
	if err == nil {
		result.Status = status
	} else {
		result.Status, result.Detail = "failed", err.Error()
		if errors.Is(err, ErrPrecondition) {
			result.Status = "superseded"
		}
	}
	return err
}

func (s *Store) repairScrubBatchEntry(ctx context.Context, entry ScrubRepairBatchEntry, journal map[string]scrubRepairRetainedBlob, source string, apply bool, buffer []byte, checkpoint func(string) error) (string, error) {
	finding, destination, err := s.currentScrubRepairFinding(entry.FindingID, entry.Target.Kind, journal)
	if err != nil {
		return "", err
	}
	if finding.Target != entry.Target {
		return "", fmt.Errorf("object scrub repair batch: bundle and on-node finding disagree: %w", ErrCorrupt)
	}
	return s.repairScrubFinding(ctx, finding, source, destination, apply, buffer, checkpoint)
}
