package objectnode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type ReplicaScrubExport struct {
	File  string `json:"file"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

// The paused follower and its evidence directory both remain locked through
// publication. A completed run's sealed findings identify the failed targets.
func (s *Store) exportReplicaScrubFindings(ctx context.Context, p scrubState, path string) (*ReplicaScrubExport, error) {
	if p.State == "running" {
		return nil, fmt.Errorf("object replica scrub: finish the running scan before exporting findings: %w", ErrScrubBusy)
	}
	if p.State != "complete" || !p.Targeted {
		return nil, fmt.Errorf("object replica scrub: findings export requires a completed targeted scan: %w", ErrPrecondition)
	}
	if p.Replica == nil || *p.Replica != replicaScrubPosition(s.replication) {
		return nil, fmt.Errorf("object replica scrub: targeted scan does not match the follower's current journal position: %w", ErrPrecondition)
	}
	if p.Targets > maxReplicaVerificationIssues {
		return nil, ErrCorrupt
	}
	destination, err := resolveReplicaScrubExport(path, s.root, s.scrubRoot)
	if err != nil {
		return nil, err
	}
	results, bytes, err := s.targetedScrubFindings(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("object replica scrub: collect findings for export: %w", err)
	}
	if err := publishScrubFindingsExport(ctx, destination, results); err != nil {
		return nil, fmt.Errorf("object replica scrub: publish findings export: %w", err)
	}
	return &ReplicaScrubExport{File: destination, Count: len(results), Bytes: bytes}, nil
}

func resolveReplicaScrubExport(path string, protectedDirs ...string) (string, error) {
	destination, err := backupDestination(path)
	if err != nil {
		return "", fmt.Errorf("object replica scrub: resolve findings export: %w", err)
	}
	for _, directory := range protectedDirs {
		inside, err := directoryContainsDirectory(directory, filepath.Dir(destination))
		if err != nil {
			return "", err
		}
		if inside {
			return "", fmt.Errorf("object replica scrub: findings export must be outside %q: %w", directory, ErrInvalid)
		}
	}
	return destination, nil
}

func publishScrubFindingsExport(ctx context.Context, destination string, results []ScrubFindingView) error {
	published, err := writeJSONWithRename(destination, results, maxRecordBytes, func(temporary, final string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return renameNoReplace(temporary, final)
	})
	if err != nil && published {
		return fmt.Errorf("export published at %q but directory sync failed: %w", destination, err)
	}
	return err
}

func (s *Store) targetedScrubFindings(ctx context.Context, p scrubState) ([]ScrubFindingView, int64, error) {
	results := make([]ScrubFindingView, 0, p.Failures)
	if p.Failures == 0 {
		return results, 0, nil
	}
	var bytes int64
	at := time.Now()
	err := visitDirectory(s.scrubPath("findings"), func(entry os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if id, temporary := strings.CutPrefix(name, ".tmp-"); temporary && validReceiptID(id) {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !privateReplicaVerificationFile(info) {
				return ErrCorrupt
			}
			return nil
		}
		id, committed := strings.CutSuffix(name, ".json")
		if !committed {
			return ErrCorrupt
		}
		finding, err := s.readScrubFinding(id)
		if err != nil {
			return err
		}
		if finding.RunID != p.RunID || finding.State != "detected" {
			return nil
		}
		if finding.Replica == nil || *finding.Replica != *p.Replica {
			return ErrCorrupt
		}
		current, err := s.checkScrubTargetCurrent(finding.Target, false, at)
		if err != nil || !current {
			return err
		}
		if int64(len(results)) >= p.Failures {
			return ErrCorrupt
		}
		results = append(results, ScrubFindingView{ScrubFinding: finding.ScrubFinding, Current: true, CurrentKnown: true})
		bytes += finding.Target.Size
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	slices.SortFunc(results, func(a, b ScrubFindingView) int { return strings.Compare(a.ID, b.ID) })
	return results, bytes, nil
}
