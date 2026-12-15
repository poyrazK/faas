package objectnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	ReplicaPreflightFenceRequired  = "fence_required"
	ReplicaPreflightHandoffMatched = "handoff_matched"
)

type ReplicaPreflightReport struct {
	Version         int                      `json:"version"`
	ObservedAt      time.Time                `json:"observed_at"`
	Reason          string                   `json:"reason"`
	Local           *ReplicationStatus       `json:"local,omitempty"`
	Source          *ReplicationStatus       `json:"source,omitempty"`
	LagRecords      *int64                   `json:"lag_records,omitempty"`
	PendingSequence *int64                   `json:"pending_sequence,omitempty"`
	Scrub           *ReplicaPreflightScrub   `json:"scrub,omitempty"`
	Verification    *ReplicaDataVerification `json:"verification,omitempty"`
}

type ReplicaPreflightOptions struct {
	ScrubStateDir        string
	VerifyData           bool
	VerifyCheckpoint     string
	VerifyWorkers        int // Zero uses one checksum worker.
	VerifyMaxIssues      int // Zero stops at the first validation failure.
	VerifyBytesPerSecond int64
	// VerifyProgress is called synchronously while the follower is locked.
	VerifyProgress func(ReplicaVerificationProgress)
}

const (
	maxReplicaVerificationWorkers = 16
	maxReplicaVerificationIssues  = 100
)

func (o ReplicaPreflightOptions) Validate() error {
	if !o.VerifyData && o.VerifyCheckpoint != "" {
		return fmt.Errorf("--verify-checkpoint requires --verify-data: %w", ErrInvalid)
	}
	if o.VerifyWorkers < 0 || o.VerifyWorkers > maxReplicaVerificationWorkers {
		return fmt.Errorf("--verify-workers must be in 0..%d: %w", maxReplicaVerificationWorkers, ErrInvalid)
	}
	if !o.VerifyData && o.VerifyWorkers > 0 {
		return fmt.Errorf("--verify-workers requires --verify-data: %w", ErrInvalid)
	}
	if o.VerifyMaxIssues < 0 || o.VerifyMaxIssues > maxReplicaVerificationIssues {
		return fmt.Errorf("--verify-max-issues must be in 0..%d: %w", maxReplicaVerificationIssues, ErrInvalid)
	}
	if !o.VerifyData && o.VerifyMaxIssues > 0 {
		return fmt.Errorf("--verify-max-issues requires --verify-data: %w", ErrInvalid)
	}
	if o.VerifyBytesPerSecond < 0 || o.VerifyBytesPerSecond > api.ObjectNodeReplicationMaxWorkBytes {
		return fmt.Errorf("--verify-bytes-per-second must be in 0..%d: %w", api.ObjectNodeReplicationMaxWorkBytes, ErrInvalid)
	}
	if !o.VerifyData && (o.VerifyBytesPerSecond > 0 || o.VerifyProgress != nil) {
		return fmt.Errorf("verification progress and pacing require --verify-data: %w", ErrInvalid)
	}
	return nil
}

type ReplicaPreflightScrub struct {
	Coverage string       `json:"coverage"`
	Status   *ScrubStatus `json:"status,omitempty"`
	Error    string       `json:"error,omitempty"`
}

// ReplicaPreflight checks a paused follower against a live source. It takes the
// process lock without running startup recovery or changing either node's role.
func ReplicaPreflight(ctx context.Context, directory, scrubStateDir string, source ReplicationSource) (ReplicaPreflightReport, error) {
	return ReplicaPreflightWithOptions(ctx, directory, source, ReplicaPreflightOptions{ScrubStateDir: scrubStateDir})
}

// ReplicaPreflightWithOptions can also verify the paused follower's data under
// the same process lock and without executing promotion's cleanup.
func ReplicaPreflightWithOptions(ctx context.Context, directory string, source ReplicationSource, options ReplicaPreflightOptions) (ReplicaPreflightReport, error) {
	report := ReplicaPreflightReport{Version: 1, ObservedAt: time.Now().UTC(), Reason: "local_state_unavailable"}
	if options.VerifyData {
		report.Verification = &ReplicaDataVerification{State: "skipped"}
	}
	if err := options.Validate(); err != nil {
		return report, err
	}
	if source == nil {
		return report, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	root, err := backupDirectory(directory)
	if err != nil {
		return report, err
	}
	s, err := lockStore(root)
	if err != nil {
		return report, err
	}
	defer func() { _ = s.Close() }()
	visit := directoryVisitor(visitDirectory)
	if options.VerifyData {
		visit = s.publishedPromotionVisitor(ctx)
	}
	format, err := s.readReplicaPreflightState()
	if err != nil {
		return report, err
	}
	local := replicationSnapshot(s.replication.ReplicationStatus)
	report.Local = &local
	switch {
	case local.Role != "follower":
		report.Reason = "not_follower"
		return report, nil
	case local.Version < 2:
		report.Reason = "local_upgrade_required"
		return report, nil
	case local.Checkpoint != nil && local.Checkpoint.Pruning:
		report.Reason = "local_pruning_pending"
		return report, nil
	}
	through, err := s.replicaPreflightJournalEnd()
	if err != nil {
		return report, err
	}
	if err := s.validateRetainedReplicationJournal(ctx, through, visit, nil); err != nil {
		return report, err
	}
	if err := s.validateRecoveryCatalog(format); err != nil && !s.recoverableMissingBarrier() {
		return report, err
	}
	if through > local.AppliedSequence {
		report.PendingSequence = &through
	}
	report.Scrub = s.inspectReplicaPreflightScrub(ctx, options.ScrubStateDir)
	if err := s.checkReplicaPreflightSource(ctx, source, &report, visit); err != nil {
		return report, err
	}
	if options.VerifyData && report.PendingSequence == nil {
		switch report.Reason {
		case ReplicaPreflightFenceRequired, ReplicaPreflightHandoffMatched, "catch_up_required":
			check, verifyErr := s.verifyPromotionData(ctx, false, options)
			report.Verification = &check
			if verifyErr != nil {
				report.Reason = "data_verification_failed"
				if check.State == "canceled" {
					report.Reason = "data_verification_canceled"
				}
				return report, verifyErr
			}
		}
	}
	return report, nil
}

func (s *Store) readReplicaPreflightState() (int, error) {
	if err := requireScrubRepairRecord(filepath.Join(s.root, "format.json")); err != nil {
		return 0, err
	}
	format, err := nodeFormatVersion(s.root)
	if err != nil {
		return 0, err
	}
	if format < 4 {
		return 0, ErrReplicationOff
	}
	if err := checkScrubRepairDirectories(s.replicationPath(""), s.replicationPath("log")); err != nil {
		return 0, err
	}
	state, err := s.readReplicationState()
	if err != nil {
		return 0, err
	}
	s.replication = &state
	return format, nil
}

func (s *Store) replicaPreflightJournalEnd() (int64, error) {
	state := s.replication
	through := state.ReceivedSequence
	if through == state.AppliedSequence && through < api.ObjectNodeReplicationMaxSequence {
		// Replay ordinarily adopts this entry on startup. Observe it without
		// advancing the saved received checkpoint.
		_, err := os.Lstat(s.replicationPath("log/" + journalName(through+1)))
		switch {
		case err == nil:
			through++
		case !errors.Is(err, os.ErrNotExist):
			return 0, err
		}
	}
	return through, nil
}

func (s *Store) checkReplicaPreflightSource(ctx context.Context, source ReplicationSource, report *ReplicaPreflightReport, visit directoryVisitor) error {
	head, err := source.Head(ctx)
	report.ObservedAt = time.Now().UTC()
	if err == nil {
		report.Source = &head
		err = s.verifyReplicaSource(ctx, source, head)
	}
	if err == nil && report.PendingSequence != nil {
		entry, readErr := s.readJournal(*report.PendingSequence)
		if readErr != nil {
			return readErr
		}
		err = checkSourcePosition(ctx, source, head, entry.Sequence, entry.Hash)
	}
	if err == nil {
		err = ctx.Err()
	}
	switch {
	case errors.Is(err, ErrReplicaReseed):
		report.Reason = "reseed_required"
		return nil
	case errors.Is(err, ErrReplicationFork), errors.Is(err, ErrCorrupt):
		report.Reason = "source_mismatch"
		return nil
	case err != nil:
		report.Reason = "source_unavailable"
		return err
	}
	local := report.Local
	lag := head.AppliedSequence - local.AppliedSequence
	if lag == 0 && (local.AppliedHash != head.AppliedHash || local.ReceivedSequence != head.AppliedSequence || local.ReceivedHash != head.AppliedHash) {
		report.Reason = "source_mismatch"
		return nil
	}
	report.LagRecords = &lag
	switch {
	case head.Handoff != nil && head.Handoff.TargetID != local.NodeID:
		report.Reason = "handoff_target_mismatch"
	case head.Durability != nil && head.Durability.Mode == DurabilityReplica && head.Durability.ReplicaID != local.NodeID:
		report.Reason = "durability_target_mismatch"
	case head.Epoch >= api.ObjectNodeReplicationMaxEpoch:
		report.Reason = "authority_epoch_exhausted"
	case lag > 0:
		report.Reason = "catch_up_required"
	default:
		pending, err := s.hasReplicaTransfer(visit)
		if err != nil {
			return err
		}
		switch {
		case pending:
			report.Reason = "local_transfer_pending"
		case head.Handoff == nil:
			report.Reason = ReplicaPreflightFenceRequired
		default:
			report.Reason = ReplicaPreflightHandoffMatched
		}
	}
	return nil
}

func (s *Store) hasReplicaTransfer(visit directoryVisitor) (bool, error) {
	err := visit(s.replicationPath("transfer"), func(os.DirEntry) error { return fs.SkipAll })
	if errors.Is(err, fs.SkipAll) {
		return true, nil
	}
	return false, err
}

func (s *Store) inspectReplicaPreflightScrub(ctx context.Context, stateDir string) *ReplicaPreflightScrub {
	report := &ReplicaPreflightScrub{Coverage: "missing"}
	status, err := s.readReplicaPreflightScrub(ctx, stateDir)
	if err != nil {
		report.Coverage, report.Error = "unavailable", err.Error()
		return report
	}
	report.Status = status
	if status != nil && status.LastVerifiedPosition != nil {
		report.Coverage = "older_position"
		if *status.LastVerifiedPosition == replicaScrubPosition(s.replication) {
			report.Coverage = "current_position"
		}
	}
	return report
}

func (s *Store) readReplicaPreflightScrub(ctx context.Context, stateDir string) (*ScrubStatus, error) {
	path, err := replicaScrubStateDirectory(s.root, stateDir, false)
	if err != nil || path == "" {
		return nil, err
	}
	lock, err := lockStore(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	view := &Store{root: s.root, scrubRoot: path, replication: s.replication}
	report, err := view.runReplicaScrub(ctx, ReplicaScrubOptions{StatusOnly: true}, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	return &report.Status, nil
}
