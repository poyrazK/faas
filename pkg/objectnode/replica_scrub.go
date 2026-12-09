package objectnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type ReplicaScrubOptions struct {
	StateDir         string
	FromPreflight    string
	FromRepairReport string
	MaxBytes         int64
	NewScan          bool
	IncludeParts     bool
	StatusOnly       bool
	Findings         bool
	ExportFindings   string
	Cursor           string
	MaxFindings      int32
}

type ReplicaScrubReport struct {
	Current  ScrubRepairReplicaSource `json:"current"`
	Status   ScrubStatus              `json:"status"`
	Findings *ScrubFindingsPage       `json:"findings,omitempty"`
	Export   *ReplicaScrubExport      `json:"export,omitempty"`
}

// ReplicaScrubber steps through the same checkpoint used by ReplicaScrub while
// its follower owns the node's process lock.
type ReplicaScrubber struct {
	follower *Store
	state    *Store
	checked  scrubWorklistIdentity
}

type scrubWorklistIdentity struct {
	runID, digest string
}

// OpenScrubber locks the external evidence directory. Close the scrubber after
// the final step to let another worker or a paused-follower command resume it.
func (f *ReplicaFollower) OpenScrubber(stateDir string) (*ReplicaScrubber, error) {
	f.store.life.RLock()
	defer f.store.life.RUnlock()
	if f.store.closed {
		return nil, ErrClosed
	}
	path, err := replicaScrubStateDirectory(f.store.root, stateDir, true)
	if err != nil {
		return nil, fmt.Errorf("object replica scrub: open state directory: %w", err)
	}
	state, err := lockStore(path)
	if err != nil {
		return nil, fmt.Errorf("object replica scrub: lock state directory: %w", err)
	}
	return &ReplicaScrubber{follower: f.store, state: state}, nil
}

// Close releases the scrub state lock after any active step ends.
func (w *ReplicaScrubber) Close() error { return w.state.Close() }

// Step resumes an unfinished scan or begins a new one when the previous scan
// has aged out. The caller determines when replication can spare a step.
func (w *ReplicaScrubber) Step(ctx context.Context, maxBytes int64) (ReplicaScrubReport, error) {
	if maxBytes < 1 || maxBytes > api.ObjectNodeScrubMaxBytesPerStep {
		return ReplicaScrubReport{}, ErrInvalid
	}
	w.state.life.RLock()
	defer w.state.life.RUnlock()
	if w.state.closed {
		return ReplicaScrubReport{}, ErrClosed
	}
	if !w.state.scrubMu.TryLock() {
		return ReplicaScrubReport{}, ErrScrubBusy
	}
	defer w.state.scrubMu.Unlock()

	follower := w.follower
	follower.life.RLock()
	defer follower.life.RUnlock()
	follower.mu.RLock()
	defer follower.mu.RUnlock()
	if follower.closed {
		return ReplicaScrubReport{}, ErrClosed
	}
	// Hold the live catalog and journal stable against replay and compaction
	// for this step. The scrub engine uses its own locks and writes evidence
	// only to the separately locked state directory.
	view := &Store{
		root: follower.root, scrubRoot: w.state.root, scrubPersist: w.state.scrubPersist,
		replication: follower.replication, retentionIndex: follower.retentionIndex,
		inventoryBoot: follower.inventoryBoot, inventoryEpoch: follower.inventoryEpoch,
		pending: follower.pending, replicationDirty: follower.replicationDirty, authorityDirty: follower.authorityDirty,
	}
	if err := view.scrubRoleError(); err != nil {
		return ReplicaScrubReport{}, err
	}
	return view.runReplicaScrub(ctx, ReplicaScrubOptions{MaxBytes: maxBytes}, nil, api.ObjectNodeScrubInterval, &w.checked)
}

// ReplicaScrub advances one bounded step or reads the evidence for a paused
// follower. Its local evidence lives outside the replication data directory.
func ReplicaScrub(ctx context.Context, directory string, o ReplicaScrubOptions) (ReplicaScrubReport, error) {
	if err := ctx.Err(); err != nil {
		return ReplicaScrubReport{}, err
	}
	if o.Findings && (o.MaxFindings < 1 || o.MaxFindings > api.MaxObjectS3ListItems || o.Cursor != "" && !validScrubFindingID(o.Cursor)) {
		return ReplicaScrubReport{}, ErrInvalid
	}
	exporting := o.ExportFindings != ""
	readOnly := o.StatusOnly || o.Findings || exporting
	fromReport := o.FromPreflight != "" || o.FromRepairReport != ""
	if o.StatusOnly && o.Findings || exporting && (o.StatusOnly || o.Findings || o.Cursor != "") ||
		readOnly && (o.NewScan || o.IncludeParts || fromReport) ||
		!readOnly && (o.MaxBytes < 1 || o.MaxBytes > api.ObjectNodeScrubMaxBytesPerStep) {
		return ReplicaScrubReport{}, ErrInvalid
	}
	if o.FromPreflight != "" && o.IncludeParts {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: --from-preflight and --include-parts select different worklists: %w", ErrInvalid)
	}
	if o.FromRepairReport != "" && (o.FromPreflight != "" || o.IncludeParts) {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: --from-repair-report requires a single worklist selector: %w", ErrInvalid)
	}
	directory, err := backupDirectory(directory)
	if err != nil {
		return ReplicaScrubReport{}, err
	}
	follower, err := lockStore(directory)
	if err != nil {
		return ReplicaScrubReport{}, err
	}
	defer func() { _ = follower.Close() }()
	if err := follower.inspectReplicaScrubCatalog(ctx); err != nil {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: inspect paused follower: %w", err)
	}
	var targets []ScrubTarget
	switch {
	case o.FromPreflight != "":
		targets, err = follower.preflightScrubTargets(ctx, o.FromPreflight)
	case o.FromRepairReport != "":
		targets, err = follower.repairReportScrubTargets(ctx, o.FromRepairReport)
	}
	if err != nil {
		return ReplicaScrubReport{}, err
	}
	path, err := replicaScrubStateDirectory(directory, o.StateDir, !readOnly)
	if err != nil {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: open state directory: %w", err)
	}
	if path == "" {
		if exporting {
			return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: findings export requires a completed targeted scan: %w", ErrPrecondition)
		}
		return follower.emptyReplicaScrubReport(o.Findings), nil
	}
	stateLock, err := lockStore(path)
	if err != nil {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: lock state directory: %w", err)
	}
	defer func() { _ = stateLock.Close() }()
	follower.scrubRoot = path
	return follower.runReplicaScrub(ctx, o, targets, 0, nil)
}

func (s *Store) emptyReplicaScrubReport(findings bool) ReplicaScrubReport {
	report := ReplicaScrubReport{
		Current: replicaScrubPosition(s.replication),
		Status:  ScrubStatus{Version: 1, State: "idle"},
	}
	if findings {
		report.Findings = &ScrubFindingsPage{Version: 1, Items: []ScrubFindingView{}}
	}
	return report
}

func (s *Store) runReplicaScrub(ctx context.Context, o ReplicaScrubOptions, targets []ScrubTarget, interval time.Duration, checked *scrubWorklistIdentity) (ReplicaScrubReport, error) {
	if err := ctx.Err(); err != nil {
		return ReplicaScrubReport{}, err
	}
	report := s.emptyReplicaScrubReport(o.Findings)
	p, err := s.readScrubState()
	if err != nil {
		return ReplicaScrubReport{}, fmt.Errorf("object replica scrub: read checkpoint: %w", err)
	}
	report.Status = p.ScrubStatus
	if err := checkScrubRepairDirectories(s.scrubPath("findings")); err != nil &&
		(p.State != "idle" || !errors.Is(err, os.ErrNotExist)) {
		return ReplicaScrubReport{}, err
	}
	switch {
	case o.ExportFindings != "":
		export, err := s.exportReplicaScrubFindings(ctx, p, o.ExportFindings)
		report.Export = export
		return report, err
	case o.Findings && p.State != "idle":
		page, err := s.ScrubFindings(ctx, o.Cursor, o.MaxFindings)
		if err != nil {
			return ReplicaScrubReport{}, err
		}
		report.Findings = &page
		return report, nil
	case o.StatusOnly || o.Findings:
		return report, nil
	case p.State == "complete" && targets == nil && !o.NewScan && (interval == 0 || time.Since(p.LastCompletedAt) < interval):
		if o.IncludeParts && !p.IncludesParts {
			return report, fmt.Errorf("object replica scrub: use --new-scan --include-parts to start a worklist with multipart parts: %w", ErrInvalid)
		}
		return report, nil
	case p.State == "running":
		if targets != nil {
			return report, fmt.Errorf("object replica scrub: finish the running scan before importing another report: %w", ErrScrubBusy)
		}
		if o.NewScan {
			return report, ErrScrubBusy
		}
		if o.IncludeParts && !p.IncludesParts {
			return report, fmt.Errorf("object replica scrub: finish the running scan before starting a worklist with multipart parts: %w", ErrScrubBusy)
		}
		identity := scrubWorklistIdentity{runID: p.RunID, digest: p.ManifestSHA256}
		if checked == nil || *checked != identity {
			if err := s.verifyRunningScrubWorklist(ctx, p); err != nil {
				return report, err
			}
			if checked != nil {
				*checked = identity
			}
		}
	default:
		if err := s.recoverScrubContext(ctx); err != nil {
			return report, err
		}
		status, err := s.startScrub(ctx, o.IncludeParts, targets)
		if err != nil {
			return report, err
		}
		report.Status = status
	}
	status, err := s.ScrubStep(ctx, o.MaxBytes)
	if err != nil {
		return report, err
	}
	report.Status = status
	return report, nil
}

func (s *Store) inspectReplicaScrubCatalog(ctx context.Context) error {
	if err := requireScrubRepairRecord(filepath.Join(s.root, "format.json")); err != nil {
		return err
	}
	version, err := nodeFormatVersion(s.root)
	if err != nil {
		return err
	}
	if version < 4 {
		return ErrReplicationOff
	}
	if err := checkScrubRepairDirectories(s.replicationPath(""), filepath.Join(s.root, "buckets")); err != nil {
		return err
	}
	if err := s.validateSettledReplicationJournal(ctx, true, visitDirectory, func(entry JournalEntry) error {
		s.trackRetentionEntry(entry)
		return nil
	}); err != nil {
		return err
	}
	if s.replication.Role != "follower" {
		return ErrReplica
	}
	position := replicaScrubPosition(s.replication)
	if !position.valid() {
		return ErrCorrupt
	}
	if s.retentionIndex == nil {
		s.initRetentionIndex()
	}
	_, err = s.scrubJournalIndex()
	return err
}

func replicaScrubPosition(s *replicationState) ScrubRepairReplicaSource {
	return ScrubRepairReplicaSource{
		StreamID: s.StreamID, NodeID: s.NodeID,
		AppliedSequence: s.AppliedSequence, AppliedHash: s.AppliedHash,
	}
}

func (s *Store) scrubPositionMatches(position *ScrubRepairReplicaSource) bool {
	if s.scrubRoot == "" {
		return position == nil
	}
	state := s.replication
	if !position.valid() || position.NodeID != state.NodeID || position.StreamID != state.StreamID || position.AppliedSequence > state.AppliedSequence {
		return false
	}
	if position.AppliedSequence == state.AppliedSequence {
		return position.AppliedHash == state.AppliedHash
	}
	if position.AppliedSequence == state.BaseSequence {
		return position.AppliedHash == state.BaseHash
	}
	if position.AppliedSequence > state.BaseSequence {
		entry, err := s.readJournal(position.AppliedSequence)
		return err == nil && entry.Hash == position.AppliedHash
	}
	// Compaction may have removed the recorded position. Each captured target
	// still has to match the follower's present catalog before it is checked.
	return true
}

func (s *Store) scrubRoleError() error {
	if s.scrubRoot == "" {
		return s.servingError()
	}
	if s.replication == nil || s.replication.Role != "follower" {
		return ErrReplica
	}
	_, err := s.scrubJournalIndex()
	return err
}

func replicaScrubStateDirectory(node, path string, create bool) (string, error) {
	if path == "" {
		path = node + ".replica-scrub"
	}
	_, statErr := os.Lstat(path)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	exists := statErr == nil
	var err error
	if exists {
		path, err = backupDirectory(path)
	} else {
		path, err = backupDestination(path)
	}
	if err != nil {
		return "", err
	}
	if !backupPathsDisjoint(node, path) {
		return "", fmt.Errorf("node and scrub state directories must be disjoint: %w", ErrInvalid)
	}
	if exists {
		return path, nil
	}
	if !create {
		return "", nil
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return "", err
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return "", err
	}
	return path, nil
}
