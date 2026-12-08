package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

type bucketSyncSpaceProbe func(*os.Root) (scope, available uint64, err error)
type bucketSyncPreflightSpaceProbe func(*os.Root) (bucketSyncFilesystemSample, error)
type bucketSyncPoolSpaceProbe func(context.Context, uint64) (uint64, error)

type bucketSyncFilesystemSample struct {
	device    uint64
	pool      uint64
	available uint64
}

type bucketSyncFilesystemReport struct {
	Directory        string  `json:"directory"`
	RequiredBytes    uint64  `json:"required_bytes"`
	AvailableBytes   *uint64 `json:"available_bytes,omitempty"`
	ReclaimableBytes uint64  `json:"reclaimable_bytes,omitempty"`
	MinFreeBytes     uint64  `json:"min_free_bytes,omitempty"`
	Status           string  `json:"status"`
	Detail           string  `json:"detail,omitempty"`
}

type bucketSyncFilesystemKey struct {
	device         uint64
	unverifiedPath string
}

type bucketSyncSpaceGroup struct {
	bucketSyncFilesystemReport
	device   uint64
	pool     uint64
	stages   []bucketSyncReclaimableStage
	entries  []int
	overflow bool
}

type bucketSyncReclaimableStage struct {
	directory string
	name      string
	info      os.FileInfo
	identity  [2]uint64
	bytes     uint64
}

type bucketSyncSpaceCheck struct {
	probe     bucketSyncPreflightSpaceProbe
	poolProbe bucketSyncPoolSpaceProbe
	floor     uint64
	index     map[bucketSyncFilesystemKey]int
	groups    []bucketSyncSpaceGroup
	credited  map[[2]uint64]bool
}

func (check *bucketSyncSpaceCheck) add(parent *os.Root, bytes int64, reclaim bucketSyncReclaimableStage, entryIndex int) {
	sample, err := check.probe(parent)
	directory := filepath.Clean(parent.Name())
	key := bucketSyncFilesystemKey{device: sample.device}
	if err != nil {
		key = bucketSyncFilesystemKey{unverifiedPath: directory}
	}
	i, exists := check.index[key]
	if !exists {
		i = len(check.groups)
		check.index[key] = i
		group := bucketSyncSpaceGroup{
			bucketSyncFilesystemReport: bucketSyncFilesystemReport{Directory: directory, MinFreeBytes: check.floor},
			device:                     sample.device,
			pool:                       sample.pool,
		}
		if err == nil {
			group.AvailableBytes = &sample.available
		} else {
			group.Detail = redactErrorText(err.Error())
		}
		check.groups = append(check.groups, group)
	}
	group := &check.groups[i]
	// Other writers can change free space while we inspect the plan.
	if group.AvailableBytes != nil && sample.available < *group.AvailableBytes {
		*group.AvailableBytes = sample.available
	}
	if err == nil && reclaim.bytes != 0 && !check.credited[reclaim.identity] {
		// The free-space sample may already include a stage removed since
		// the initial inspection. Credit only a stable stage across both.
		current := estimateBucketSyncReclaimableStage(parent, reclaim.name)
		if sameBucketSyncStage(reclaim.info, current.info) {
			check.credited[reclaim.identity] = true
			current.directory = directory
			current.bytes = min(reclaim.bytes, current.bytes)
			group.stages = append(group.stages, current)
		}
	}
	required := uint64(bytes)
	if required > math.MaxUint64-group.RequiredBytes {
		group.RequiredBytes, group.overflow = math.MaxUint64, true
	} else {
		group.RequiredBytes += required
	}
	group.entries = append(group.entries, entryIndex)
}

func (stage bucketSyncReclaimableStage) recheck() bucketSyncReclaimableStage {
	parent, err := os.OpenRoot(stage.directory)
	if err != nil {
		return bucketSyncReclaimableStage{}
	}
	defer parent.Close()
	current := estimateBucketSyncReclaimableStage(parent, stage.name)
	if !sameBucketSyncStage(stage.info, current.info) {
		return bucketSyncReclaimableStage{}
	}
	stage.bytes = min(stage.bytes, current.bytes)
	return stage
}

func recheckBucketSyncStages(stages []bucketSyncReclaimableStage) []bucketSyncReclaimableStage {
	var checked []bucketSyncReclaimableStage
	for _, stage := range stages {
		if current := stage.recheck(); current.bytes != 0 {
			checked = append(checked, current)
		}
	}
	return checked
}

func bucketSyncReclaimableBytes(stages []bucketSyncReclaimableStage) uint64 {
	var total uint64
	for _, stage := range stages {
		total += min(stage.bytes, math.MaxUint64-total)
	}
	return total
}

func (group *bucketSyncSpaceGroup) sampleAvailable(probe bucketSyncPreflightSpaceProbe) (uint64, error) {
	parent, err := os.OpenRoot(group.Directory)
	if err != nil {
		return 0, err
	}
	defer parent.Close()
	sample, err := probe(parent)
	if err != nil {
		return 0, err
	}
	if sample.device != group.device || sample.pool != group.pool {
		return 0, errors.New("destination filesystem changed during preflight")
	}
	return min(*group.AvailableBytes, sample.available), nil
}

func (group *bucketSyncSpaceGroup) measureReclaimable(probe bucketSyncPreflightSpaceProbe) {
	stages := group.stages
	if len(group.entries) > 1 && len(stages) != 0 {
		// A later probe may already include space freed by deleting an
		// earlier entry's stage. Check all candidates around one shared
		// sample, while keeping the lowest raw free-space measurement.
		stages = recheckBucketSyncStages(stages)
		if len(stages) == 0 {
			return
		}
		available, err := group.sampleAvailable(probe)
		if err != nil {
			return
		}
		*group.AvailableBytes = available
		stages = recheckBucketSyncStages(stages)
	}
	group.ReclaimableBytes = bucketSyncReclaimableBytes(stages)
}

func (check *bucketSyncSpaceCheck) checkSharedPool(ctx context.Context, groups []*bucketSyncSpaceGroup) (status, detail string) {
	representative := groups[0]
	var required uint64
	var stages []bucketSyncReclaimableStage
	for _, group := range groups {
		if group.overflow || group.RequiredBytes > math.MaxUint64-required {
			return "space_unverified", "planned download bytes exceed the supported range for the shared capacity pool"
		}
		required += group.RequiredBytes
		if *group.AvailableBytes > *representative.AvailableBytes {
			representative = group
		}
		stages = append(stages, group.stages...)
	}
	// Quota-limited volumes can all report less than the container's free
	// space. Measure the pool directly, bracketed by stage checks.
	stages = recheckBucketSyncStages(stages)
	volumeAvailable, err := representative.sampleAvailable(check.probe)
	if err != nil {
		return "space_unverified", fmt.Sprintf("could not recheck the destination filesystem at %q: %s",
			representative.Directory, redactErrorText(err.Error()))
	}
	poolProbe := check.poolProbe
	if poolProbe == nil {
		poolProbe = probeBucketSyncPoolAvailable
	}
	available, poolErr := poolProbe(ctx, representative.pool)
	if poolErr != nil {
		available = volumeAvailable
	}
	reclaimable := bucketSyncReclaimableBytes(recheckBucketSyncStages(stages))
	capacity := available + min(reclaimable, math.MaxUint64-available)
	if capacity < check.floor || required > capacity-check.floor {
		if poolErr != nil {
			return "space_unverified", fmt.Sprintf("could not measure the shared capacity pool at %q: %s",
				representative.Directory, redactErrorText(poolErr.Error()))
		}
		detail := fmt.Sprintf("shared capacity pool for %d filesystems has %d bytes available for %d required bytes",
			len(groups), available, required)
		if reclaimable != 0 {
			detail += fmt.Sprintf(" and an estimated %d reclaimable bytes", reclaimable)
		}
		if check.floor != 0 {
			detail += fmt.Sprintf(" with a %d-byte free-space floor", check.floor)
		}
		return "insufficient_space", detail
	}
	return "", ""
}

func (check *bucketSyncSpaceCheck) finish(ctx context.Context, report *bucketSyncPreflightReport) {
	pools := make(map[uint64][]*bucketSyncSpaceGroup)
	for i := range check.groups {
		group := &check.groups[i]
		var capacity uint64
		if group.AvailableBytes != nil {
			pools[group.pool] = append(pools[group.pool], group)
			group.measureReclaimable(check.probe)
			available := *group.AvailableBytes
			capacity = available + min(group.ReclaimableBytes, math.MaxUint64-available)
		}
		switch {
		case group.overflow:
			group.Status, group.Detail = "space_unverified", "planned download bytes exceed the supported range"
		case group.AvailableBytes == nil:
			group.Status = "space_unverified"
		case capacity < group.MinFreeBytes || group.RequiredBytes > capacity-group.MinFreeBytes:
			group.Status = "insufficient_space"
			group.Detail = fmt.Sprintf("filesystem at %q has %d bytes available for %d required bytes",
				group.Directory, *group.AvailableBytes, group.RequiredBytes)
			if group.ReclaimableBytes != 0 {
				group.Detail += fmt.Sprintf(" and an estimated %d reclaimable bytes", group.ReclaimableBytes)
			}
			if group.MinFreeBytes != 0 {
				group.Detail += fmt.Sprintf(" with a %d-byte free-space floor", group.MinFreeBytes)
			}
		default:
			group.Status = "sufficient"
		}
	}
	for _, groups := range pools {
		if len(groups) < 2 {
			continue
		}
		status, detail := check.checkSharedPool(ctx, groups)
		if status != "" {
			for _, group := range groups {
				if group.Status == "sufficient" {
					group.Status, group.Detail = status, detail
				}
			}
		}
	}
	for i := range check.groups {
		group := &check.groups[i]
		report.Filesystems = append(report.Filesystems, group.bucketSyncFilesystemReport)
		for _, index := range group.entries {
			row := &report.Entries[index]
			row.Filesystem = group.Directory
			if group.Status != "sufficient" {
				row.Status, row.Detail = group.Status, group.Detail
			}
		}
	}
}
