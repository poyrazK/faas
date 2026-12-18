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
	device              uint64
	pool                uint64
	stages              []bucketSyncReclaimableStage
	entries             []bucketSyncSpaceEntry
	startupReclaimable  uint64
	conflictReclaimable uint64
	replacementBytes    uint64
	smallestReplacement uint64
	inPlaceCount        int
	overflow            bool
}

type bucketSyncSpaceEntry struct {
	index             int
	required          uint64
	mayPublishInPlace bool
}

type bucketSyncReclaimableStage struct {
	directory           string
	name                string
	info                os.FileInfo
	identity            [2]uint64
	bytes               uint64
	beforeDownloads     bool
	discardedOnConflict bool
}

type bucketSyncPoolReclaim struct {
	total           uint64
	beforeDownloads uint64
	onConflict      uint64
}

func (reclaim *bucketSyncPoolReclaim) add(stage bucketSyncReclaimableStage) {
	reclaim.total += min(stage.bytes, math.MaxUint64-reclaim.total)
	if stage.beforeDownloads {
		reclaim.beforeDownloads += min(stage.bytes, math.MaxUint64-reclaim.beforeDownloads)
	}
	if stage.discardedOnConflict {
		reclaim.onConflict += min(stage.bytes, math.MaxUint64-reclaim.onConflict)
	}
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

func (check *bucketSyncSpaceCheck) add(parent *os.Root, entry bucketSyncSpaceEntry, reclaim bucketSyncReclaimableStage) {
	group := check.recordSample(parent, reclaim)
	if len(group.entries) == 0 {
		group.Directory = filepath.Clean(parent.Name())
	}
	if entry.required > math.MaxUint64-group.RequiredBytes {
		group.RequiredBytes, group.overflow = math.MaxUint64, true
	} else {
		group.RequiredBytes += entry.required
	}
	if entry.mayPublishInPlace {
		group.replacementBytes += min(entry.required, math.MaxUint64-group.replacementBytes)
		if group.inPlaceCount == 0 {
			group.smallestReplacement = entry.required
		} else {
			group.smallestReplacement = min(group.smallestReplacement, entry.required)
		}
		group.inPlaceCount++
	}
	group.entries = append(group.entries, entry)
}

func (check *bucketSyncSpaceCheck) addCleanup(parent *os.Root, reclaim bucketSyncReclaimableStage, beforeDownloads bool) {
	if reclaim.bytes == 0 {
		return
	}
	reclaim.beforeDownloads = beforeDownloads
	reclaim.discardedOnConflict = !beforeDownloads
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
			current.discardedOnConflict = reclaim.discardedOnConflict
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
	defer closeBucketResource(parent)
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

func (group *bucketSyncSpaceGroup) sampleSpace(probe bucketSyncPreflightSpaceProbe) (bucketSyncFilesystemSample, error) {
	parent, err := os.OpenRoot(group.Directory)
	if err != nil {
		return bucketSyncFilesystemSample{}, err
	}
	defer closeBucketResource(parent)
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
	if len(stages) != 0 && (len(group.entries) > 1 || len(stages) > 1 || stages[0].discardedOnConflict) {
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
	var reclaim bucketSyncPoolReclaim
	for _, stage := range stages {
		reclaim.add(stage)
	}
	group.ReclaimableBytes = reclaim.total
	group.startupReclaimable = reclaim.beforeDownloads
	group.conflictReclaimable = reclaim.onConflict
}

const bucketSyncInPlaceSpaceDetail = "disk space depends on whether the staged multipart file can be verified and published in place"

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
	if group.fitsLocalCapacity(capacity) {
		group.Status, group.Detail = "sufficient", ""
		return
	}
	if group.fitsWithInPlacePublication(capacity) {
		group.Status, group.Detail = "space_unverified", bucketSyncInPlaceSpaceDetail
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

func (group *bucketSyncSpaceGroup) fitsLocalCapacity(capacity uint64) bool {
	return capacity >= group.MinFreeBytes && group.RequiredBytes <= capacity-group.MinFreeBytes
}

func (group *bucketSyncSpaceGroup) fitsWithInPlacePublication(capacity uint64) bool {
	if group.inPlaceCount == 0 {
		return false
	}
	return group.inPlaceCount == len(group.entries) ||
		capacity >= group.MinFreeBytes && group.RequiredBytes-group.replacementBytes <= capacity-group.MinFreeBytes
}

func (group *bucketSyncSpaceGroup) runnableDemand(capacity uint64, assumeInPlace bool) (lower, upper uint64, runnable bool) {
	required, count := group.RequiredBytes, len(group.entries)
	if assumeInPlace {
		required -= group.replacementBytes
		count -= group.inPlaceCount
	}
	if count == 0 || capacity < group.MinFreeBytes {
		return 0, 0, false
	}
	headroom := capacity - group.MinFreeBytes
	if required <= headroom {
		return required, required, true
	}
	var sizes []uint64
	for _, entry := range group.entries {
		if assumeInPlace && entry.mayPublishInPlace {
			continue
		}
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

func (sample bucketSyncFilesystemSample) possibleSharedReclaimable(bytes uint64) uint64 {
	if sample.reserveUnknown || sample.reserve == 0 {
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
		reclaim.add(stage)
		reclaimed[device] = reclaim
	}
	var startupShared, totalShared, possibleStartupShared, possibleTotalShared uint64
	for _, sample := range samples {
		reclaim := reclaimed[sample.device]
		startup := sample.possibleSharedReclaimable(reclaim.beforeDownloads)
		total := sample.possibleSharedReclaimable(reclaim.total)
		if !sample.reserveUnknown {
			startupShared += min(startup, math.MaxUint64-startupShared)
			totalShared += min(total, math.MaxUint64-totalShared)
			private := sample.reserve - min(sample.reserve, sample.used)
			// A volume sample can include its own reserve or be quota-limited.
			// After excluding its reserve, it is a lower bound for shared space.
			available = max(available, sample.available-min(sample.available, private))
		}
		// The worker can discard its old stage even if its download
		// still fails the destination quota or free-space floor.
		possibleStartupShared += min(startup, math.MaxUint64-possibleStartupShared)
		possibleTotalShared += min(total, math.MaxUint64-possibleTotalShared)
	}
	var lower, upper, startupUpper bucketSyncPoolDemand
	var runnableVolumes int
	reserveUnknown := possibleTotalShared != totalShared
	for i, sample := range samples {
		group := groups[i]
		reclaim := reclaimed[sample.device]
		*group.AvailableBytes = sample.available
		group.ReclaimableBytes = reclaim.total
		group.startupReclaimable = reclaim.beforeDownloads
		group.conflictReclaimable = reclaim.onConflict
		group.updateStatus()
		private := sample.reserve - min(sample.reserve, sample.used)
		local := group.localCapacity()
		possibleLocal := local
		ownStartupShared := sample.possibleSharedReclaimable(reclaim.beforeDownloads)
		ownTotalShared := sample.possibleSharedReclaimable(reclaim.total)
		siblingShared := possibleTotalShared - min(possibleTotalShared, ownTotalShared)
		// A volume at the shared-space limit can gain space from siblings'
		// cleanup. An equally tight quota may still cap it after cleanup.
		if siblingShared != 0 && (poolErr != nil || sample.reserveUnknown ||
			sample.available-min(sample.available, private) >= available) {
			possibleLocal += min(siblingShared, math.MaxUint64-possibleLocal)
			if group.Status == "insufficient_space" &&
				(group.fitsLocalCapacity(possibleLocal) || group.fitsWithInPlacePublication(possibleLocal)) {
				group.Status = "space_unverified"
				group.Detail = "destination space depends on when workers on sibling volumes discard obsolete stages"
				siblingStartupShared := possibleStartupShared - min(possibleStartupShared, ownStartupShared)
				startupLocal := local + min(siblingStartupShared, math.MaxUint64-local)
				if group.fitsLocalCapacity(startupLocal) || group.fitsWithInPlacePublication(startupLocal) {
					group.Detail = "destination space depends on how sibling startup cleanup affects the volume's available space"
				}
			}
		}
		minDemand, maxDemand, runnable := group.runnableDemand(local, false)
		possiblyRunnable := runnable
		if possibleLocal != local {
			_, maxDemand, possiblyRunnable = group.runnableDemand(possibleLocal, false)
		}
		if !possiblyRunnable {
			continue
		}
		runnableVolumes++
		if group.inPlaceCount != 0 {
			// If a replacement is admitted, it costs at least as much
			// as the smallest replacement, even if it crowds out a
			// larger download on this quota-limited volume.
			minDemand, _, runnable = group.runnableDemand(local, true)
			minDemand = min(minDemand, group.smallestReplacement)
		}
		startupMax := maxDemand
		startupPrivate := private
		if sample.reserveUnknown {
			reserveUnknown = true
			minDemand -= min(minDemand, reclaim.total)
			maxDemand -= min(maxDemand, reclaim.total)
			startupMax -= min(startupMax, reclaim.beforeDownloads)
			private, startupPrivate = 0, 0
		} else {
			private += min(reclaim.total-ownTotalShared, sample.reserve-private)
			startupPrivate += min(reclaim.beforeDownloads-ownStartupShared, sample.reserve-startupPrivate)
		}
		if !upper.add(maxDemand, private, check.floor) || !startupUpper.add(startupMax, startupPrivate, check.floor) ||
			runnable && !lower.add(minDemand, private, check.floor) {
			return "space_unverified", "planned download bytes exceed the supported range for the shared capacity pool"
		}
	}
	if runnableVolumes < 2 {
		return "", ""
	}
	capacity := available + min(totalShared, math.MaxUint64-available)
	if !upper.fits(capacity) {
		if poolErr != nil {
			return "space_unverified", fmt.Sprintf("could not measure the shared capacity pool at %q: %s",
				groups[0].Directory, redactErrorText(poolErr.Error()))
		}
		if reserveUnknown {
			return "space_unverified", "could not measure the volume reserves in the shared capacity pool"
		}
		if lower.fits(capacity) {
			return "space_unverified", "shared capacity depends on which whole downloads will fit on their filesystems"
		}
		detail := fmt.Sprintf("shared capacity pool for %d filesystems has %d bytes available for %d required bytes",
			runnableVolumes, available, lower.bytes)
		if totalShared != 0 {
			detail += fmt.Sprintf(" and an estimated %d reclaimable bytes", totalShared)
		}
		if lower.floor != 0 {
			detail += fmt.Sprintf(" with a %d-byte shared free-space floor", lower.floor)
		}
		return "insufficient_space", detail
	}
	if !startupUpper.fits(available + min(startupShared, math.MaxUint64-available)) {
		return "space_unverified", "shared capacity depends on when restore workers discard obsolete stages"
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
		certainReclaim := group.startupReclaimable
		if len(group.entries) == 1 {
			// A lone download can reclaim its own old stage. Cleanup
			// attached to a conflicting entry still depends on order.
			certainReclaim = group.ReclaimableBytes - group.conflictReclaimable
		}
		if group.Status == "sufficient" && certainReclaim < group.ReclaimableBytes {
			available := *group.AvailableBytes
			if !group.fitsLocalCapacity(available + min(certainReclaim, math.MaxUint64-available)) {
				group.Status = "space_unverified"
				group.Detail = "destination space depends on when restore workers discard obsolete stages"
			}
		}
		report.Filesystems = append(report.Filesystems, group.bucketSyncFilesystemReport)
		for _, entry := range group.entries {
			row := &report.Entries[entry.index]
			row.Filesystem = group.Directory
			if entry.mayPublishInPlace && group.Status == "insufficient_space" {
				row.Status, row.Detail = "space_unverified", bucketSyncInPlaceSpaceDetail
			} else if group.Status != "sufficient" {
				row.Status, row.Detail = group.Status, group.Detail
			}
		}
	}
}
