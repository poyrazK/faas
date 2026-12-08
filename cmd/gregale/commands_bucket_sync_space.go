package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
)

type bucketSyncSpaceProbe func(*os.Root) (device, available uint64, err error)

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
	probe    bucketSyncSpaceProbe
	floor    uint64
	index    map[bucketSyncFilesystemKey]int
	groups   []bucketSyncSpaceGroup
	credited map[[2]uint64]bool
}

func (check *bucketSyncSpaceCheck) add(parent *os.Root, bytes int64, reclaim bucketSyncReclaimableStage, entryIndex int) {
	device, available, err := check.probe(parent)
	directory := filepath.Clean(parent.Name())
	key := bucketSyncFilesystemKey{device: device}
	if err != nil {
		key = bucketSyncFilesystemKey{unverifiedPath: directory}
	}
	i, exists := check.index[key]
	if !exists {
		i = len(check.groups)
		check.index[key] = i
		group := bucketSyncSpaceGroup{
			bucketSyncFilesystemReport: bucketSyncFilesystemReport{Directory: directory, MinFreeBytes: check.floor},
			device:                     device,
		}
		if err == nil {
			group.AvailableBytes = &available
		} else {
			group.Detail = redactErrorText(err.Error())
		}
		check.groups = append(check.groups, group)
	}
	group := &check.groups[i]
	// Other writers can change free space while we inspect the plan.
	if group.AvailableBytes != nil && available < *group.AvailableBytes {
		*group.AvailableBytes = available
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

func (group *bucketSyncSpaceGroup) measureReclaimable(probe bucketSyncSpaceProbe) {
	stages := group.stages
	if len(group.entries) > 1 && len(stages) != 0 {
		// A later probe may already include space freed by deleting an
		// earlier entry's stage. Check all candidates around one shared
		// sample, while keeping the lowest raw free-space measurement.
		stages = stages[:0]
		for _, stage := range group.stages {
			if current := stage.recheck(); current.bytes != 0 {
				stages = append(stages, current)
			}
		}
		if len(stages) == 0 {
			return
		}
		parent, err := os.OpenRoot(group.Directory)
		if err != nil {
			return
		}
		device, available, err := probe(parent)
		_ = parent.Close()
		if err != nil || device != group.device {
			return
		}
		*group.AvailableBytes = min(*group.AvailableBytes, available)
		for i, stage := range stages {
			stages[i] = stage.recheck()
		}
	}
	for _, stage := range stages {
		group.ReclaimableBytes += min(stage.bytes, math.MaxUint64-group.ReclaimableBytes)
	}
}

func (check *bucketSyncSpaceCheck) finish(report *bucketSyncPreflightReport) {
	for i := range check.groups {
		group := &check.groups[i]
		var capacity uint64
		if group.AvailableBytes != nil {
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
