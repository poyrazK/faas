package api

import "time"

// App resource samples come from guest resource slots. The freshness window
// allows for the guest's 10-second slot and Prometheus's 15-second scrape.
const (
	AppResourceSampleMaxAge     = 45 * time.Second
	AppResourceMemoryMetric     = "vmmd_app_memory_used_bytes"
	AppResourceLimitMetric      = "vmmd_app_memory_limit_bytes"
	AppResourceCPUMetric        = "vmmd_app_cpu_peak_cores"
	AppResourceSampleTimeMetric = "vmmd_app_resource_sample_timestamp_seconds"
)

// AppInstanceResources reports a recent workload sample for one active wake.
// Memory is app cgroup usage. The denominator is the cgroup limit when set,
// or the VM's usable memory for a single-workload guest.
type AppInstanceResources struct {
	SampledAt     time.Time `json:"sampled_at"`
	MemoryMB      int       `json:"memory_mb"`
	MemoryLimitMB *int      `json:"memory_limit_mb,omitempty"`
	CPUPeakCores  *float64  `json:"cpu_peak_cores,omitempty"`
}
