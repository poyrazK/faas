package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
)

type bucketSyncSpaceProbe func(*os.Root) (scope, available uint64, err error)
type bucketSyncPreflightSpaceProbe func(*os.Root) (bucketSyncFilesystemSample, error)
type bucketSyncPoolSpaceProbe func(context.Context, uint64) (uint64, error)

type bucketSyncFilesystemSample struct {
	device         uint64
	pool           uint64
	available      uint64
	reserve        uint64
	used           uint64
	reserveUnknown bool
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
	entries  []bucketSyncSpaceEntry
	overflow bool
}

type bucketSyncSpaceEntry struct {
	index    int
	required uint64
}

type bucketSyncReclaimableStage struct {
	directory       string
	name            string
	info            os.FileInfo
	identity        [2]uint64
	bytes           uint64
	beforeDownloads bool
}

type bucketSyncPoolReclaim struct {
	total           uint64
	beforeDownloads uint64
}

type bucketSyncPoolDemand struct {
	bytes uint64
	floor uint64
}

func (demand *bucketSyncPoolDemand) add(required, private, floor uint64) bool {
	fromReserve := min(required, private)
	required -= fromReserve
	if required > math.MaxUint64-demand.bytes {
		return false
	}
	demand.bytes += required
	demand.floor = max(demand.floor, floor-min(floor, private-fromReserve))
	return true
}

func (demand bucketSyncPoolDemand) fits(capacity uint64) bool {
	return capacity >= demand.floor && demand.bytes <= capacity-demand.floor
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
	group := check.recordSample(parent, reclaim)
	if len(group.entries) == 0 {
		group.Directory = filepath.Clean(parent.Name())
	}
	required := uint64(bytes)
	if required > math.MaxUint64-group.RequiredBytes {
		group.RequiredBytes, group.overflow = math.MaxUint64, true
	} else {
		group.RequiredBytes += required
	}
	group.entries = append(group.entries, bucketSyncSpaceEntry{index: entryIndex, required: required})
}

func (check *bucketSyncSpaceCheck) addStartupReclaim(parent *os.Root, reclaim bucketSyncReclaimableStage) {
	if reclaim.bytes == 0 {
		return
	}
	reclaim.beforeDownloads = true
	check.recordSample(parent, reclaim)
}

func (check *bucketSyncSpaceCheck) recordSample(parent *os.Root, reclaim bucketSyncReclaimableStage) *bucketSyncSpaceGroup {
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
			current.beforeDownloads = reclaim.beforeDownloads
			group.stages = append(group.stages, current)
		}
	}
	return group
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

func (group *bucketSyncSpaceGroup) sampleSpace(probe bucketSyncPreflightSpaceProbe) (bucketSyncFilesystemSample, error) {
	parent, err := os.OpenRoot(group.Directory)
	if err != nil {
		return bucketSyncFilesystemSample{}, err
	}
	defer parent.Close()
	sample, err := probe(parent)
	if err != nil {
		return bucketSyncFilesystemSample{}, err
	}
	if sample.device != group.device || sample.pool != group.pool {
		return bucketSyncFilesystemSample{}, errors.New("destination filesystem changed during preflight")
	}
	sample.available = min(*group.AvailableBytes, sample.available)
	return sample, nil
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
		sample, err := group.sampleSpace(probe)
		if err != nil {
			return
		}
		*group.AvailableBytes = sample.available
		stages = recheckBucketSyncStages(stages)
	}
	group.ReclaimableBytes = bucketSyncReclaimableBytes(stages)
}

func (group *bucketSyncSpaceGroup) updateStatus() {
	if group.overflow {
		group.Status, group.Detail = "space_unverified", "planned download bytes exceed the supported range"
		return
	}
	if group.AvailableBytes == nil {
		group.Status = "space_unverified"
		return
	}
	capacity := group.localCapacity()
	if capacity >= group.MinFreeBytes && group.RequiredBytes <= capacity-group.MinFreeBytes {
		group.Status, group.Detail = "sufficient", ""
		return
	}
	group.Status = "insufficient_space"
	group.Detail = fmt.Sprintf("filesystem at %q has %d bytes available for %d required bytes",
		group.Directory, *group.AvailableBytes, group.RequiredBytes)
	if group.ReclaimableBytes != 0 {
		group.Detail += fmt.Sprintf(" and an estimated %d reclaimable bytes", group.ReclaimableBytes)
	}
	if group.MinFreeBytes != 0 {
		group.Detail += fmt.Sprintf(" with a %d-byte free-space floor", group.MinFreeBytes)
	}
}

func (group *bucketSyncSpaceGroup) localCapacity() uint64 {
	available := *group.AvailableBytes
	return available + min(group.ReclaimableBytes, math.MaxUint64-available)
}

func (group *bucketSyncSpaceGroup) runnableDemand() (lower, upper uint64, runnable bool) {
	if len(group.entries) == 0 {
		return 0, 0, false
	}
	capacity := group.localCapacity()
	if capacity < group.MinFreeBytes {
		return 0, 0, false
	}
	headroom := capacity - group.MinFreeBytes
	if group.RequiredBytes <= headroom {
		return group.RequiredBytes, group.RequiredBytes, true
	}
	var sizes []uint64
	for _, entry := range group.entries {
		if entry.required <= headroom {
			runnable = true
			if entry.required != 0 {
				sizes = append(sizes, entry.required)
			}
		}
	}
	slices.Sort(sizes)
	if len(sizes) == 0 {
		return 0, 0, runnable
	}
	// The smallest files give an upper bound on how many whole downloads
	// fit. No subset can use more bytes than that many of the largest files.
	count, remaining := 0, headroom
	lower = headroom
	for _, size := range sizes {
		// If this is the first file omitted in size order, every preceding
		// file is present and the omitted file cannot fit.
		lower = min(lower, max(headroom-remaining, headroom-size+1))
		if size > remaining {
			break
		}
		remaining -= size
		count++
	}
	if count == len(sizes) {
		return headroom - remaining, headroom - remaining, true
	}
	for _, size := range sizes[len(sizes)-count:] {
		upper += min(size, headroom-upper)
	}
	return max(lower, sizes[0]), upper, runnable
}

func (sample bucketSyncFilesystemSample) sharedReclaimable(bytes uint64) uint64 {
	if sample.reserve == 0 {
		return bytes
	}
	// Deleting blocks below the reserve makes them available to this volume.
	return min(bytes, sample.used-min(sample.used, sample.reserve))
}

func (check *bucketSyncSpaceCheck) checkSharedPool(ctx context.Context, groups []*bucketSyncSpaceGroup) (status, detail string) {
	var stages []bucketSyncReclaimableStage
	for _, group := range groups {
		if group.overflow {
			return "space_unverified", "planned download bytes exceed the supported range for the shared capacity pool"
		}
		stages = append(stages, group.stages...)
	}
	// Measure the shared pool and each volume's own reserve between stage checks.
	stages = recheckBucketSyncStages(stages)
	poolProbe := check.poolProbe
	if poolProbe == nil {
		poolProbe = probeBucketSyncPoolAvailable
	}
	available, poolErr := poolProbe(ctx, groups[0].pool)
	if poolErr != nil {
		available = 0
	}
	samples := make([]bucketSyncFilesystemSample, len(groups))
	for i, group := range groups {
		sample, err := group.sampleSpace(check.probe)
		if err != nil {
			return "space_unverified", fmt.Sprintf("could not recheck the destination filesystem at %q: %s",
				group.Directory, redactErrorText(err.Error()))
		}
		samples[i] = sample
	}
	reclaimed := make(map[uint64]bucketSyncPoolReclaim)
	for _, stage := range recheckBucketSyncStages(stages) {
		device := stage.identity[0]
		reclaim := reclaimed[device]
		reclaim.total += min(stage.bytes, math.MaxUint64-reclaim.total)
		if stage.beforeDownloads {
			reclaim.beforeDownloads += min(stage.bytes, math.MaxUint64-reclaim.beforeDownloads)
		}
		reclaimed[device] = reclaim
	}
	var lower, upper bucketSyncPoolDemand
	var sharedReclaimable uint64
	var runnableVolumes int
	var reserveUnknown bool
	for i, sample := range samples {
		group := groups[i]
		reclaim := reclaimed[sample.device]
		// Siblings' shared capacity cannot cover a local quota shortfall.
		*group.AvailableBytes = sample.available
		group.ReclaimableBytes = reclaim.total
		group.updateStatus()
		private := sample.reserve - min(sample.reserve, sample.used)
		if !sample.reserveUnknown {
			// A volume sample can include its own reserve or be quota-limited.
			// After excluding its reserve, it is a lower bound for shared space.
			available = max(available, sample.available-min(sample.available, private))
		}
		minDemand, maxDemand, runnable := group.runnableDemand()
		if !runnable {
			// Resume discards interrupted replacements before scheduling,
			// even on volumes that cannot admit any planned download.
			if sample.reserveUnknown {
				reserveUnknown = reserveUnknown || reclaim.beforeDownloads != 0
			} else {
				shared := sample.sharedReclaimable(reclaim.beforeDownloads)
				sharedReclaimable += min(shared, math.MaxUint64-sharedReclaimable)
			}
			continue
		}
		runnableVolumes++
		if sample.reserveUnknown {
			reserveUnknown = true
			minDemand -= min(minDemand, reclaim.total)
			maxDemand -= min(maxDemand, reclaim.total)
			private = 0
		} else {
			shared := sample.sharedReclaimable(reclaim.total)
			private += min(reclaim.total-shared, sample.reserve-private)
			sharedReclaimable += min(shared, math.MaxUint64-sharedReclaimable)
		}
		if !upper.add(maxDemand, private, check.floor) || !lower.add(minDemand, private, check.floor) {
			return "space_unverified", "planned download bytes exceed the supported range for the shared capacity pool"
		}
	}
	if runnableVolumes < 2 {
		return "", ""
	}
	capacity := available + min(sharedReclaimable, math.MaxUint64-available)
	if !upper.fits(capacity) {
		if poolErr != nil {
			return "space_unverified", fmt.Sprintf("could not measure the shared capacity pool at %q: %s",
				groups[0].Directory, redactErrorText(poolErr.Error()))
		}
		if reserveUnknown {
			return "space_unverified", "could not measure the volume reserves in the shared capacity pool"
		}
		if lower.fits(capacity) {
			return "space_unverified", "shared capacity depends on which whole downloads will fit on quota-limited filesystems"
		}
		detail := fmt.Sprintf("shared capacity pool for %d filesystems has %d bytes available for %d required bytes",
			runnableVolumes, available, lower.bytes)
		if sharedReclaimable != 0 {
			detail += fmt.Sprintf(" and an estimated %d reclaimable bytes", sharedReclaimable)
		}
		if lower.floor != 0 {
			detail += fmt.Sprintf(" with a %d-byte shared free-space floor", lower.floor)
		}
		return "insufficient_space", detail
	}
	return "", ""
}

func (check *bucketSyncSpaceCheck) finish(ctx context.Context, report *bucketSyncPreflightReport) {
	pools := make(map[uint64][]*bucketSyncSpaceGroup)
	for i := range check.groups {
		group := &check.groups[i]
		if group.AvailableBytes != nil {
			pools[group.pool] = append(pools[group.pool], group)
			group.measureReclaimable(check.probe)
		}
		group.updateStatus()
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
		if len(group.entries) == 0 {
			continue
		}
		report.Filesystems = append(report.Filesystems, group.bucketSyncFilesystemReport)
		for _, entry := range group.entries {
			row := &report.Entries[entry.index]
			row.Filesystem = group.Directory
			if group.Status != "sufficient" {
				row.Status, row.Detail = group.Status, group.Detail
			}
		}
	}
}
