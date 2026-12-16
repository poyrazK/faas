package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

type bucketBackupRetentionScanOptions struct {
	Destination bucketBackupDestination
	StateDir    string
	BatchRuns   int
	Versioned   bool
	guardOwner  string
	applyPages  *bucketBackupApplyPageCache
}

func (o *bucketBackupRetentionScanOptions) bind(flags *flag.FlagSet) {
	flags.StringVar(&o.StateDir, "state", "", "private directory for resuming a guarded policy scan")
	flags.IntVar(&o.BatchRuns, "batch-runs", 0, "maximum new runs to inspect before saving progress")
}

func (o bucketBackupRetentionScanOptions) valid() bool {
	return o.BatchRuns >= 0 && o.BatchRuns <= bucketBackupRetentionMaxRuns && (o.BatchRuns == 0 || o.StateDir != "")
}

type bucketBackupRetentionCheckpoint struct {
	directory string
	epoch     string
}

// A new guard revision invalidates checkpoints when a backup or cleanup runs.
// Apply never uses these local observations when it verifies a deletion plan.
type bucketBackupRetentionCheckpointScope struct {
	Version     int                     `json:"version"`
	Destination bucketBackupDestination `json:"destination"`
	Policy      string                  `json:"policy"`
	Versioned   bool                    `json:"versioned,omitempty"`
}

type bucketBackupRetentionCheckpointEntry struct {
	Epoch       string          `json:"epoch"`
	SHA256      string          `json:"sha256"`
	Observation json.RawMessage `json:"observation"`
}

type bucketBackupRetentionObservation struct {
	Run      bucketBackupRetentionRun       `json:"run"`
	Receipt  *bucketBackupVerifiedRun       `json:"receipt,omitempty"`
	Manifest *bucketBackupRetentionManifest `json:"manifest,omitempty"`
	Snapshot *bucketBackupSnapshot          `json:"snapshot,omitempty"`
}

const bucketBackupRetentionCheckpointMax = 2*bucketBackupManifestMax + bucketBackupPolicyRecordMax

func readBucketBackupRetentionGuardRevision(ctx context.Context, target bucketBackupRecordReader, name, owner string) (string, error) {
	guard, _, err := readBucketBackupRecord[bucketBackupGuard](ctx, target, bucketBackupGuardKey(name), bucketBackupPolicyRecordMax)
	if err != nil {
		return "", fmt.Errorf("read guarded backup scan revision: %w", err)
	}
	if !validBucketBackupGuard(guard) || guard.Owner != owner || owner != "" && guard.Action != "cleanup" {
		if owner != "" {
			return "", errors.New("backup cleanup guard owner changed")
		}
		return "", errors.New("retention scans require an idle backup policy guard")
	}
	return guard.Revision, nil
}

func openBucketBackupRetentionCheckpoint(options bucketBackupRetentionScanOptions, policy bucketBackupPolicy,
	name, guardRevision string, latest *bucketBackupVerifiedRun, runIDs []string,
) (*bucketBackupRetentionCheckpoint, func(), error) {
	dir, err := filepath.Abs(options.StateDir)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	if err := checkBucketSyncCheckpointDirectory(dir); err != nil {
		return nil, nil, err
	}
	scopePath := filepath.Join(dir, "retention-scan.json")
	lock, err := lockBucketCheckpoint(scopePath, "backup retention")
	if err != nil {
		return nil, nil, err
	}
	closeLock := func() { _ = lock.Close() }
	scope := bucketBackupRetentionCheckpointScope{Version: 1, Destination: options.Destination, Policy: name, Versioned: options.Versioned}
	var saved bucketBackupRetentionCheckpointScope
	if err := readBucketSyncCheckpoint(scopePath, &saved); errors.Is(err, os.ErrNotExist) {
		if err := writeBucketSyncCheckpoint(scopePath, scope); err != nil {
			closeLock()
			return nil, nil, err
		}
	} else if err != nil || saved != scope {
		closeLock()
		return nil, nil, errors.Join(errors.New("retention scan state belongs to a different policy, destination or inventory mode"), err)
	}
	raw, err := json.Marshal(struct {
		Scope              bucketBackupRetentionCheckpointScope
		Source             bucketBackupPolicy
		Revision           string
		Latest             *bucketBackupVerifiedRun
		RunIDs             []string
		ObservationVersion int
	}{scope, policy, guardRevision, latest, runIDs, 5})
	if err != nil {
		closeLock()
		return nil, nil, err
	}
	return &bucketBackupRetentionCheckpoint{directory: dir, epoch: bucketBackupDigest(raw)}, closeLock, nil
}

func (c *bucketBackupRetentionCheckpoint) entryPath(runID string) string {
	return filepath.Join(c.directory, "retention-"+runID+".json")
}

func (c *bucketBackupRetentionCheckpoint) load(name, runID string) (*observedBucketBackupRun, error) {
	if c == nil {
		return nil, nil
	}
	file, err := openCustomerFile(c.entryPath(runID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer closeBucketResource(file)
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > bucketBackupRetentionCheckpointMax || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("retention checkpoint must be private and bounded")
	}
	var entry bucketBackupRetentionCheckpointEntry
	decoder := json.NewDecoder(io.LimitReader(file, bucketBackupRetentionCheckpointMax+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("retention checkpoint contains trailing data")
	}
	if entry.Epoch != c.epoch {
		return nil, nil
	}
	if entry.SHA256 != bucketBackupDigest(entry.Observation) {
		return nil, errors.New("retention checkpoint digest differs from its observation")
	}
	var observation bucketBackupRetentionObservation
	if err := json.Unmarshal(entry.Observation, &observation); err != nil {
		return nil, err
	}
	if observation.Run.RunID != runID || observation.Run.BackupID != bucketBackupPolicyID(name, runID) {
		return nil, errors.New("retention checkpoint observation belongs to a different run")
	}
	return &observedBucketBackupRun{
		bucketBackupRetentionRun: observation.Run, receipt: observation.Receipt,
		manifest: observation.Manifest, snapshot: observation.Snapshot,
	}, nil
}

func (c *bucketBackupRetentionCheckpoint) save(run *observedBucketBackupRun) error {
	if c == nil {
		return nil
	}
	observation := bucketBackupRetentionObservation{run.bucketBackupRetentionRun, run.receipt, run.manifest, run.snapshot}
	raw, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	entry := bucketBackupRetentionCheckpointEntry{c.epoch, bucketBackupDigest(raw), json.RawMessage(raw)}
	var contents bytes.Buffer
	if err := json.NewEncoder(&contents).Encode(entry); err != nil {
		return err
	}
	if contents.Len() > bucketBackupRetentionCheckpointMax {
		return errors.New("retention checkpoint exceeds its size limit")
	}
	return persistBucketCheckpoint(c.entryPath(run.RunID), "backup retention", contents.Bytes())
}

const bucketBackupRetentionParallelism = 12

func readBucketBackupRetentionBatch[T, R any](items []T, read func(T) R) []R {
	if len(items) == 1 {
		return []R{read(items[0])}
	}
	results := make([]R, len(items))
	var group sync.WaitGroup
	for i, item := range items {
		group.Go(func() { results[i] = read(item) })
	}
	group.Wait()
	return results
}

func scanBucketBackupRetentionRuns(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	runIDs []string, checkpoint *bucketBackupRetentionCheckpoint, batchRuns int,
	evidence bucketBackupRetentionEvidence, scope *bucketBackupCleanupScope, selected *observedBucketBackupRun,
	report *bucketBackupRetentionReport, cache *bucketBackupApplyPageCache,
) []*observedBucketBackupRun {
	type observation struct {
		run   *observedBucketBackupRun
		err   error
		fresh bool
	}
	runs := make([]*observedBucketBackupRun, 0, len(runIDs))
	visited, activeRuns := 0, 0
	parallelism := bucketBackupRetentionParallelism
	if checkpoint != nil {
		parallelism = 1
	}
	read := func(runID string) observation {
		if selected != nil && runID == selected.RunID {
			return observation{run: selected}
		}
		if saved, ok := report.archiveIndex.runs[runID]; ok {
			return observation{run: &observedBucketBackupRun{bucketBackupRetentionRun: saved, reclaimed: true}}
		}
		run, err := checkpoint.load(report.Policy, runID)
		if run != nil || err != nil {
			return observation{run: run, err: err}
		}
		if batchRuns > 0 && visited == batchRuns {
			return observation{err: errors.New("batch finished; resume the scan with the same state directory")}
		}
		run, err = observeBucketBackupRun(ctx, target, policy, report.Policy, runID, report.Versioned, cache)
		return observation{run: run, err: err, fresh: true}
	}
scan:
	for batch := range slices.Chunk(runIDs, parallelism) {
		if ctx.Err() != nil {
			break
		}
		for i, item := range readBucketBackupRetentionBatch(batch, read) {
			run := item.run
			report.observe("run "+batch[i], item.err)
			if run == nil {
				break scan
			}
			// A whole-policy preview has a run budget. For selected cleanup,
			// inspect every live run after filtering to the reviewed keys.
			if scope == nil && run.State != "retired" && run.State != "abandoned" {
				activeRuns++
				if activeRuns > bucketBackupRetentionMaxRuns {
					report.observe("backup run inventory", fmt.Errorf("inventory exceeds the limit of %d active runs", bucketBackupRetentionMaxRuns))
					break scan
				}
			}
			if item.fresh {
				visited++
				if item.err == nil {
					if err := checkpoint.save(run); err != nil {
						report.observe("checkpoint for run "+run.RunID, err)
						break scan
					}
				}
			}
			scope.filter(run.manifest)
			if err := evidence.intern(run.manifest); err != nil {
				report.observe("backup run scan", err)
				break scan
			}
			runs = append(runs, run)
		}
	}
	report.observe("backup run scan deadline", ctx.Err())
	if checkpoint != nil && len(runs) != len(runIDs) {
		report.Progress = &bucketBackupRetentionProgress{ObservedRuns: len(runs), TotalRuns: len(runIDs)}
	}
	return runs
}
