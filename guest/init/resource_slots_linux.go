//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appresourceproto"
)

// resourceSlotEmitType is the guest event discriminator for one resource
// slot (ADR-20261121170000). It must match
// cmd/vmmd/framework_ready_recv.go::VsockFrameworkReadyHostTypeResourceSlot.
const resourceSlotEmitType byte = 0x0C

// resourceSlotWire mirrors the host-side resourceSlotWire. Memory is MiB
// of the app cgroup's memory.current; CPU comes from its cpu.stat. PeakAgeMS
// is how long before the send the memory peak was sampled, so vmmd can stamp
// the slot with its own clock instead of trusting the guest's.
type resourceSlotWire struct {
	Samples           int   `json:"samples"`
	MemStartMB        int   `json:"mem_start_mb"`
	MemPeakMB         int   `json:"mem_peak_mb"`
	MemEndMB          int   `json:"mem_end_mb"`
	MemLimitMB        int   `json:"mem_limit_mb,omitempty"`
	CPUUsec           int64 `json:"cpu_usec"`
	CPUPeakMillicores int   `json:"cpu_peak_millicores"`
	CPULimitMillis    int   `json:"cpu_limit_millicores,omitempty"`
	PeakAgeMS         int64 `json:"peak_age_ms"`
}

// resourceSlot folds one-second samples of the app cgroup.
type resourceSlot struct {
	wire    resourceSlotWire
	peakAt  time.Time
	lastMB  int
	lastCPU int64
	lastAt  time.Time
	primed  bool
}

// observe adds one sample. The first sample of the sampler only primes the
// CPU counter; every later one also yields a rate. A slot starts from the
// sample before it when that was lower: a paused guest takes its first sample
// up to a second after the request that woke it, so memory the request added
// would otherwise look like the level the slot began at.
func (s *resourceSlot) observe(at time.Time, memBytes uint64, cpuUsec int64) (millicores int, measured bool) {
	mb := int(memBytes >> 20)
	w := &s.wire
	if w.Samples == 0 {
		w.MemStartMB, w.MemPeakMB, s.peakAt = mb, mb, at
		if s.primed {
			w.MemStartMB = min(mb, s.lastMB)
		}
	}
	if mb > w.MemPeakMB {
		w.MemPeakMB, s.peakAt = mb, at
	}
	w.MemEndMB = mb
	w.Samples++
	if s.primed && cpuUsec >= s.lastCPU {
		delta := cpuUsec - s.lastCPU
		w.CPUUsec += delta
		if elapsed := at.Sub(s.lastAt).Microseconds(); elapsed > 0 {
			millicores, measured = int(delta*1000/elapsed), true
			w.CPUPeakMillicores = max(w.CPUPeakMillicores, millicores)
		}
	}
	s.lastMB, s.lastCPU, s.lastAt, s.primed = mb, cpuUsec, at, true
	return millicores, measured
}

// take returns the slot to send and starts the next one; ok is false when
// the slot saw nothing worth sending (no sample, or an idle app).
func (s *resourceSlot) take(now time.Time) (resourceSlotWire, bool) {
	w := s.wire
	s.wire = resourceSlotWire{}
	if w.Samples == 0 {
		return w, false
	}
	if w.CPUUsec == 0 && w.MemPeakMB == w.MemStartMB && w.MemEndMB == w.MemStartMB {
		return w, false
	}
	w.PeakAgeMS = max(now.Sub(s.peakAt).Milliseconds(), 0)
	return w, true
}

// startResourceSlots samples leaf every second and sends a slot every
// RouteResourceSlotInterval for as long as the workload runs. It is
// best-effort: a read or send failure drops that sample or slot.
func startResourceSlots(leaf string, log *slog.Logger) (stop func()) {
	if leaf == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runResourceSlots(ctx, leaf, api.RouteResourceSampleInterval, api.RouteResourceSlotInterval, time.Now, EmitResourceSlot, emitAppResourceSample, log)
	}()
	return func() {
		cancel()
		<-done
	}
}

func runResourceSlots(ctx context.Context, leaf string, sampleEvery, slotEvery time.Duration, now func() time.Time, emit func(resourceSlotWire) error, emitLive func(appresourceproto.Sample) error, log *slog.Logger) {
	sample := time.NewTicker(sampleEvery)
	defer sample.Stop()
	slotEnd := now().Add(slotEvery)
	// Allow scheduling jitter, and reset the live CPU window when the guest
	// misses a tick. Guest wall time advances during quiet pauses.
	maxLiveCPUGap := sampleEvery + sampleEvery/2
	var slot resourceSlot
	var livePeak, previousLivePeak *int
	var failures, liveFailures int
	for {
		select {
		case <-ctx.Done():
			return
		case <-sample.C:
		}
		at := now()
		mem, merr := readCgroupUint(filepath.Join(leaf, "memory.current"))
		cpu, cerr := readCgroupCPUUsec(filepath.Join(leaf, "cpu.stat"))
		missedSample := liveResourceGap(at, slot.lastAt) > maxLiveCPUGap
		if missedSample {
			livePeak, previousLivePeak = nil, nil
		}
		if merr == nil && cerr == nil {
			rate, measured := slot.observe(at, mem, cpu)
			if measured && !missedSample && (livePeak == nil || rate > *livePeak) {
				livePeak = &rate
			}
		}
		if at.Before(slotEnd) {
			continue
		}
		slotEnd = at.Add(slotEvery)
		// The receiver reconstructs the peak time from the frame receipt.
		// Send the historical slot before the live stream can delay it.
		if w, ok := slot.take(at); ok {
			w.MemLimitMB, w.CPULimitMillis = resourceSlotLimits(leaf)
			if err := emit(w); err != nil {
				failures++
				// Bound failure logging when the guest's host isn't listening.
				if failures%100 == 1 {
					log.Debug("resource slot not sent", "err", err, "failures", failures)
				}
			}
		}
		// A guest can pause while sending the historical slot. Sample again on
		// the next tick instead of sending the readings taken before the pause.
		if liveResourceGap(now(), at) > maxLiveCPUGap {
			livePeak, previousLivePeak = nil, nil
			slotEnd = at
			continue
		}
		// Send the current reading independently of the historical slot,
		// whose peak may predate a quiet pause and which skips idle workloads.
		if merr == nil {
			// Keep a peak visible for two reports. Prometheus can scrape less
			// often than the guest reports.
			peak := livePeak
			if previousLivePeak != nil && (peak == nil || *previousLivePeak > *peak) {
				peak = previousLivePeak
			}
			snapshot := liveAppResourceSample(leaf, mem, peak)
			snapshot.SampledAtUnixMS = at.UnixMilli()
			if err := emitLive(snapshot); err != nil {
				liveFailures++
				if liveFailures%100 == 1 {
					log.Debug("live app resource sample not sent", "err", err, "failures", liveFailures)
				}
			}
		}
		livePeak, previousLivePeak = nil, livePeak
	}
}

func liveResourceGap(at, previous time.Time) time.Duration {
	// The resume hook may advance wall time on hosts whose guest monotonic
	// clock stopped during a snapshot restore.
	return max(at.Sub(previous), at.Round(0).Sub(previous.Round(0)))
}

func liveAppResourceSample(leaf string, memoryBytes uint64, peak *int) appresourceproto.Sample {
	sample := appresourceproto.Sample{
		MemoryMB:          int(memoryBytes >> 20),
		MemoryLimitMB:     readCgroupMemoryLimitMB(filepath.Join(leaf, "memory.max")),
		CPUPeakMillicores: peak,
	}
	if sample.MemoryLimitMB == 0 {
		stats, err := readMeminfo(resourceSlotMeminfo)
		if err == nil && stats.HasMemAvailable && stats.MemAvailable <= stats.MemTotal && stats.MemTotal > 0 {
			sample.MemoryLimitMB = int(stats.MemTotal >> 20)
			sample.MemoryMB = int((stats.MemTotal - stats.MemAvailable) >> 20)
		}
	}
	return sample
}

func emitAppResourceSample(sample appresourceproto.Sample) error {
	body, err := json.Marshal(sample)
	if err != nil {
		return fmt.Errorf("emit live app resources: %w", err)
	}
	return sendGuestEventFrame(append([]byte{appresourceproto.EventType}, body...), time.Second)
}

// resourceSlotMeminfo is a variable so tests can point it at a fixture.
var resourceSlotMeminfo = "/proc/meminfo"

// resourceSlotLimits is the app's memory and CPU limit: the leaf's own
// memory.max and cpu.max when set (a partitioned VM with sidecars), else the
// VM itself, whose memory and vCPUs are the plan's (native acceptance
// 2026-11-21: a single-process app's leaf has neither).
func resourceSlotLimits(leaf string) (memMB, cpuMillicores int) {
	memMB = readCgroupMemoryLimitMB(filepath.Join(leaf, "memory.max"))
	if memMB == 0 {
		if stats, err := readMeminfo(resourceSlotMeminfo); err == nil {
			memMB = int(stats.MemTotal >> 20)
		}
	}
	cpuMillicores = readCgroupCPULimitMillicores(filepath.Join(leaf, "cpu.max"))
	if cpuMillicores == 0 {
		cpuMillicores = runtime.NumCPU() * 1000
	}
	return memMB, cpuMillicores
}

// EmitResourceSlot sends one slot over the guest event stream.
func EmitResourceSlot(w resourceSlotWire) error {
	body, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("EmitResourceSlot: marshal: %w", err)
	}
	if len(body) > api.RouteResourceGuestFrameMaxBytes {
		return fmt.Errorf("EmitResourceSlot: body too large: %d", len(body))
	}
	return sendGuestEventFrame(append([]byte{resourceSlotEmitType}, body...), time.Second)
}

func readCgroupUint(path string) (uint64, error) {
	//nolint:forbidigo // fixed cgroup path inside the guest.
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

// readCgroupCPUUsec reads usage_usec from cpu.stat.
func readCgroupCPUUsec(path string) (int64, error) {
	//nolint:forbidigo // fixed cgroup path inside the guest.
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, fmt.Errorf("%s: no usage_usec", path)
}

// readCgroupMemoryLimitMB is memory.max in MiB; 0 for "max" or unreadable.
func readCgroupMemoryLimitMB(path string) int {
	v, err := readCgroupUint(path)
	if err != nil {
		return 0
	}
	return int(v >> 20)
}

// readCgroupCPULimitMillicores is cpu.max as millicores; 0 for "max" or
// unreadable.
func readCgroupCPULimitMillicores(path string) int {
	//nolint:forbidigo // fixed cgroup path inside the guest.
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) != 2 || fields[0] == "max" {
		return 0
	}
	quota, qerr := strconv.ParseInt(fields[0], 10, 64)
	period, perr := strconv.ParseInt(fields[1], 10, 64)
	if qerr != nil || perr != nil || quota <= 0 || period <= 0 {
		return 0
	}
	return int(quota * 1000 / period)
}
