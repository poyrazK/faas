package main

import (
	"context"
)

// Cleanup still checks every live manifest for references to reviewed keys.
// Only the selected backup and its payload owners need a physical inventory.
type bucketBackupCleanupScope struct {
	keys     map[string]bool
	owners   map[string]bool
	selected string
}

func (s *bucketBackupCleanupScope) includesInventoryKey(owner, key string) bool {
	return s == nil || owner == s.selected || s.keys[key]
}

func (s *bucketBackupCleanupScope) includesOwner(id string) bool {
	return s == nil || s.owners[id]
}

func (s *bucketBackupCleanupScope) filter(manifest *bucketBackupRetentionManifest) {
	if s != nil && manifest != nil {
		var selected []*bucketBackupRetentionReference
		for _, ref := range manifest.Objects {
			if ref == nil || s.keys[ref.Key] {
				selected = append(selected, ref)
			}
		}
		manifest.Objects = selected
	}
}

func readBucketBackupCleanupScope(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	name string, runIDs []string, checkpoint *bucketBackupRetentionCheckpoint, id string, versioned bool, cache *bucketBackupApplyPageCache,
) (*bucketBackupCleanupScope, *observedBucketBackupRun, error) {
	if id == "" {
		return nil, nil, nil
	}
	for _, runID := range runIDs {
		if bucketBackupPolicyID(name, runID) != id {
			continue
		}
		run, err := checkpoint.load(name, runID)
		if err != nil {
			return nil, nil, err
		}
		if run == nil {
			run, err = observeBucketBackupRun(ctx, target, policy, name, runID, versioned, cache)
			if err != nil {
				return nil, nil, err
			}
		}
		if run.State == "retired" {
			if err := loadBucketBackupRetiredRun(ctx, target, policy, name, run, versioned, true, cache); err != nil {
				return nil, nil, err
			}
		}
		if run.manifest == nil {
			return nil, run, nil
		}
		scope := &bucketBackupCleanupScope{keys: make(map[string]bool), owners: map[string]bool{id: true}, selected: id}
		for _, ref := range run.manifest.Objects {
			if !versioned && ref.OwnerID != id {
				continue
			}
			scope.keys[ref.Key] = true
			scope.owners[ref.OwnerID] = true
		}
		return scope, run, nil
	}
	return nil, nil, nil
}
