package objectnode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	journalRepairBundleVersion  = 1
	journalRepairPrimaryVersion = 2
	journalRepairBundleBlob     = "journal.data"
)

type JournalRepairBundle struct {
	Version   int                         `json:"version"`
	FindingID string                      `json:"finding_id"`
	Target    ScrubTarget                 `json:"target"`
	Replica   ScrubRepairReplicaSource    `json:"replica,omitzero"`
	Primary   *JournalRepairPrimarySource `json:"primary,omitempty"`
}

type journalRepairBundleRecord struct {
	JournalRepairBundle
	Seal string `json:"seal"`
}

type JournalRepairReport struct {
	JournalRepairBundle
	Status      string                    `json:"status"`
	Destination *ScrubRepairReplicaSource `json:"destination,omitempty"`
}

// PrepareJournalRepair copies one verified journal payload from a paused
// follower. The primary need not be stopped to prepare the bundle.
func PrepareJournalRepair(ctx context.Context, replicaDir, findingPath, bundleDir string) (JournalRepairBundle, error) {
	if err := ctx.Err(); err != nil {
		return JournalRepairBundle{}, err
	}
	replicaDir, err := backupDirectory(replicaDir)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	bundleDir, err = backupDestination(bundleDir)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	if !backupPathsDisjoint(replicaDir, bundleDir) {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: follower and bundle directories must be disjoint: %w", ErrInvalid)
	}
	finding, err := readExportedRepairFinding(findingPath)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	if finding.Target.Kind != scrubJournalBlob {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: finding must describe a retained journal blob: %w", ErrInvalid)
	}
	replica, err := lockStore(replicaDir)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	defer func() { _ = replica.Close() }()
	source, err := replica.retainedJournalRepairPath(ctx, finding.Target, true)
	if err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: find payload on paused follower: %w", err)
	}
	state := replica.replication
	bundle := JournalRepairBundle{
		Version: journalRepairBundleVersion, FindingID: finding.ID, Target: finding.Target,
		Replica: ScrubRepairReplicaSource{
			StreamID: state.StreamID, NodeID: state.NodeID,
			AppliedSequence: state.AppliedSequence, AppliedHash: state.AppliedHash,
		},
	}
	return publishJournalRepairBundle(ctx, bundleDir, bundle, func(path string) error {
		buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
		return copyVerifiedScrubRepairBlob(ctx, source, path, bundle.Target, buffer)
	})
}

func publishJournalRepairBundle(ctx context.Context, bundleDir string, bundle JournalRepairBundle, stagePayload func(string) error) (JournalRepairBundle, error) {
	stage, err := os.MkdirTemp(filepath.Dir(bundleDir), ".object-journal-repair-")
	if err != nil {
		return JournalRepairBundle{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := stagePayload(filepath.Join(stage, journalRepairBundleBlob)); err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: verify donor payload: %w", err)
	}
	record := journalRepairBundleRecord{JournalRepairBundle: bundle}
	record.Seal = scrubSeal(record)
	if _, err := writeJSON(filepath.Join(stage, scrubRepairBundleManifest), record); err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: write manifest: %w", err)
	}
	if err := publishBackupDirectory(ctx, stage, bundleDir, nil); err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: publish bundle: %w", err)
	}
	return bundle, nil
}

// JournalRepairFromBundle verifies and optionally replaces one retained payload
// under the stopped primary's process lock. It bypasses startup recovery.
func JournalRepairFromBundle(ctx context.Context, dataDir, bundleDir string, apply bool) (JournalRepairReport, error) {
	return journalRepairFromBundle(ctx, dataDir, bundleDir, "", false, apply)
}

// ReplicaJournalRepairFromBundle repairs a paused follower using its sealed
// finding in the external replica scrub state. An empty scrubStateDir uses
// the same default sibling directory as ReplicaScrub.
func ReplicaJournalRepairFromBundle(ctx context.Context, dataDir, bundleDir, scrubStateDir string, apply bool) (JournalRepairReport, error) {
	return journalRepairFromBundle(ctx, dataDir, bundleDir, scrubStateDir, true, apply)
}

func journalRepairFromBundle(ctx context.Context, dataDir, bundleDir, scrubStateDir string, follower, apply bool) (JournalRepairReport, error) {
	if err := ctx.Err(); err != nil {
		return JournalRepairReport{}, err
	}
	dataDir, err := backupDirectory(dataDir)
	if err != nil {
		return JournalRepairReport{}, err
	}
	bundleDir, err = backupDirectory(bundleDir)
	if err != nil {
		return JournalRepairReport{}, err
	}
	if err := checkDisjointRepairDirectories(dataDir, bundleDir); err != nil {
		return JournalRepairReport{}, err
	}
	bundle, err := readJournalRepairBundle(ctx, bundleDir)
	if err != nil {
		return JournalRepairReport{}, fmt.Errorf("object journal repair: read bundle: %w", err)
	}
	if bundle.Primary != nil && !follower {
		return JournalRepairReport{}, fmt.Errorf("object journal repair: primary-sourced bundles require replica-journal-repair: %w", ErrInvalid)
	}
	node, err := lockStore(dataDir)
	if err != nil {
		return JournalRepairReport{}, err
	}
	defer func() { _ = node.Close() }()
	destination, err := node.retainedJournalRepairPath(ctx, bundle.Target, follower)
	if err != nil {
		return JournalRepairReport{}, fmt.Errorf("object journal repair: verify destination journal: %w", err)
	}
	var position *ScrubRepairReplicaSource
	if follower {
		stateLock, err := node.lockReplicaRepairEvidence(bundleDir, scrubStateDir)
		if err != nil {
			return JournalRepairReport{}, err
		}
		defer func() { _ = stateLock.Close() }()
		current := replicaScrubPosition(node.replication)
		position = &current
	}
	if err := checkScrubRepairDirectories(node.scrubPath(""), node.scrubPath("findings"), filepath.Join(dataDir, "staging")); err != nil {
		return JournalRepairReport{}, err
	}
	finding, err := node.readScrubFinding(bundle.FindingID)
	if err != nil {
		return JournalRepairReport{}, fmt.Errorf("object journal repair: read on-node finding: %w", err)
	}
	if finding.Target != bundle.Target {
		return JournalRepairReport{}, fmt.Errorf("object journal repair: bundle and on-node finding disagree: %w", ErrPrecondition)
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	status, err := node.repairScrubFinding(ctx, finding, filepath.Join(bundleDir, journalRepairBundleBlob), destination, apply, buffer, nil)
	if err != nil {
		return JournalRepairReport{}, err
	}
	return JournalRepairReport{JournalRepairBundle: bundle, Status: status, Destination: position}, nil
}

// Called under the process lock. The metadata proves the digest and size even
// when the payload is absent. The caller verifies the replacement separately.
func (s *Store) retainedJournalRepairPath(ctx context.Context, target ScrubTarget, expectFollower bool) (string, error) {
	if err := requireScrubRepairRecord(filepath.Join(s.root, "format.json")); err != nil {
		return "", err
	}
	format, err := nodeFormatVersion(s.root)
	if err != nil {
		return "", err
	}
	if format < 4 {
		return "", ErrReplicationOff
	}
	if err := checkScrubRepairDirectories(s.replicationPath("")); err != nil {
		return "", err
	}
	referenced := false
	if err := s.validateSettledReplicationJournal(ctx, expectFollower, visitDirectory, func(entry JournalEntry) error {
		if blob := entry.Blob; blob != nil && blob.SHA256 == target.SHA256 {
			if blob.Size != target.Size {
				return ErrCorrupt
			}
			referenced = true
		}
		return nil
	}); err != nil {
		return "", err
	}
	if s.replication.StreamID != target.StreamID {
		return "", ErrReplicationFork
	}
	if expectFollower && (s.replication.Role != "follower" || !validReceiptID(s.replication.NodeID)) {
		return "", fmt.Errorf("object journal repair: expected a follower with a recorded node identity: %w", ErrInvalid)
	}
	if !referenced {
		return "", fmt.Errorf("object journal repair: payload has no retained journal reference: %w", ErrPrecondition)
	}
	return s.replicationPath("blobs/" + target.SHA256 + ".data"), nil
}

func readJournalRepairBundle(ctx context.Context, directory string) (JournalRepairBundle, error) {
	if err := validateSingleRepairBundleFiles(ctx, directory, journalRepairBundleBlob); err != nil {
		return JournalRepairBundle{}, err
	}
	body, err := readScrubRepairRecord(filepath.Join(directory, scrubRepairBundleManifest))
	if err != nil {
		return JournalRepairBundle{}, err
	}
	var record journalRepairBundleRecord
	if decodeBackupRecord(body, &record) != nil {
		return JournalRepairBundle{}, ErrCorrupt
	}
	seal := record.Seal
	record.Seal = ""
	bundle := record.JournalRepairBundle
	if seal != scrubSeal(record) || !validScrubTarget(bundle.Target) || bundle.Target.Kind != scrubJournalBlob ||
		bundle.FindingID != scrubSeal(bundle.Target) || !bundle.validSource() {
		return JournalRepairBundle{}, ErrCorrupt
	}
	return bundle, nil
}

func (b JournalRepairBundle) validSource() bool {
	switch b.Version {
	case journalRepairBundleVersion:
		return b.Primary == nil && b.Replica.valid() && b.Replica.StreamID == b.Target.StreamID
	case journalRepairPrimaryVersion:
		return b.Replica == (ScrubRepairReplicaSource{}) && b.Primary.valid() && b.Primary.StreamID == b.Target.StreamID
	default:
		return false
	}
}
