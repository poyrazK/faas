// Package appresourceproto defines the live guest resource event sent over
// the framework-ready vsock listener.
package appresourceproto

import (
	"encoding/json"
	"fmt"
)

// EventType is separate from the historical route resource slot. An idle
// guest can send a live sample without adding an idle slot to route analytics.
const EventType byte = 0x0D

const (
	maxBodyBytes = 128
	maxMemoryMB  = 1 << 20
	maxCPUMilli  = 256_000
)

// Sample carries memory measured against a limit from the same scope and an
// optional recent CPU rate from the app cgroup. The timestamp is when the
// guest read the counters. Zero CPU is a measured value.
type Sample struct {
	SampledAtUnixMS   int64 `json:"sampled_at_ms"`
	MemoryMB          int   `json:"memory_mb"`
	MemoryLimitMB     int   `json:"memory_limit_mb,omitempty"`
	CPUPeakMillicores *int  `json:"cpu_peak_millicores,omitempty"`
}

func Decode(body []byte) (Sample, error) {
	w := Sample{MemoryMB: -1}
	if len(body) > maxBodyBytes {
		return w, fmt.Errorf("app resource frame: body too large: %d", len(body))
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return w, fmt.Errorf("app resource frame: %w", err)
	}
	if w.SampledAtUnixMS <= 0 {
		return w, fmt.Errorf("app resource frame: invalid sample timestamp")
	}
	if w.MemoryMB < 0 || w.MemoryMB > maxMemoryMB || w.MemoryLimitMB < 0 || w.MemoryLimitMB > maxMemoryMB {
		return w, fmt.Errorf("app resource frame: invalid memory sample")
	}
	if w.CPUPeakMillicores != nil && (*w.CPUPeakMillicores < 0 || *w.CPUPeakMillicores > maxCPUMilli) {
		return w, fmt.Errorf("app resource frame: invalid CPU sample")
	}
	return w, nil
}
