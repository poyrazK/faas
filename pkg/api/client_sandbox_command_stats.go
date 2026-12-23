package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// SandboxCommandUsage contains final process accounting. PeakMemoryBytes is
// the OS-reported peak resident set, not the sum of a process tree's peaks.
type SandboxCommandUsage struct {
	WallTimeMillis  int64 `json:"wall_time_ms"`
	CPUUserMillis   int64 `json:"cpu_user_ms"`
	CPUSystemMillis int64 `json:"cpu_system_ms"`
	PeakMemoryBytes int64 `json:"peak_memory_bytes"`
}

// SandboxCommandLiveStats sums the currently visible members of the command's
// process group. CPU totals can decrease when a member exits. Shared resident
// pages may count once per process.
type SandboxCommandLiveStats struct {
	ProcessCount    int   `json:"process_count"`
	ElapsedMillis   int64 `json:"elapsed_ms"`
	CPUUserMillis   int64 `json:"cpu_user_ms"`
	CPUSystemMillis int64 `json:"cpu_system_ms"`
	RSSBytes        int64 `json:"rss_bytes"`
	Partial         bool  `json:"partial"`
}

// SandboxCommandStats is available while a session retains a command handle.
// Running commands have neither final usage nor an exit code.
type SandboxCommandStats struct {
	Handle   string                   `json:"handle"`
	Running  bool                     `json:"running"`
	ExitCode *int                     `json:"exit_code,omitempty"`
	Signal   int                      `json:"signal,omitempty"`
	TimedOut bool                     `json:"timed_out"`
	Live     *SandboxCommandLiveStats `json:"live,omitempty"`
	Limits   *SandboxCommandLimits    `json:"limits,omitempty"`
	*SandboxCommandUsage
	SandboxCommandTermination
}

// SandboxCommandStatsOptions requests a single sample while the command runs.
// Completed commands always return final usage.
type SandboxCommandStatsOptions struct {
	Live bool
}

func (o SandboxCommandStatsOptions) Query() url.Values {
	if o.Live {
		return url.Values{"live": {"true"}}
	}
	return nil
}

// DecodeSandboxCommandStats checks the identity and completeness of the guest
// receipt. A missing measurement must not become a reported zero.
func DecodeSandboxCommandStats(raw json.RawMessage, handle string) (SandboxCommandStats, error) {
	return SandboxCommandStatsOptions{}.Decode(raw, handle)
}

// Decode validates the receipt against the requested sampling mode.
func (o SandboxCommandStatsOptions) Decode(raw json.RawMessage, handle string) (SandboxCommandStats, error) {
	var out SandboxCommandStats
	var fields map[string]json.RawMessage
	invalid := errors.New("invalid sandbox command statistics")
	if len(raw) > 4096 || json.Unmarshal(raw, &out) != nil || out.Handle != handle || json.Unmarshal(raw, &fields) != nil {
		return SandboxCommandStats{}, invalid
	}
	present := func(name string) bool {
		value, ok := fields[name]
		return ok && string(value) != "null"
	}
	if !present("running") || out.Signal < 0 || out.Limits.Validate("") != nil || (out.Live != nil) != (o.Live && out.Running) {
		return SandboxCommandStats{}, invalid
	}
	if !out.validTermination(out.Running, out.Signal, out.TimedOut) {
		return SandboxCommandStats{}, invalid
	}
	if out.Running {
		if out.ExitCode != nil || out.Signal != 0 || out.TimedOut || out.SandboxCommandUsage != nil {
			return SandboxCommandStats{}, invalid
		}
		if live := out.Live; live != nil {
			var sample map[string]json.RawMessage
			if json.Unmarshal(fields["live"], &sample) != nil || live.ProcessCount <= 0 || live.ElapsedMillis < 0 ||
				live.CPUUserMillis < 0 || live.CPUSystemMillis < 0 || live.RSSBytes < 0 {
				return SandboxCommandStats{}, invalid
			}
			for _, key := range []string{"process_count", "elapsed_ms", "cpu_user_ms", "cpu_system_ms", "rss_bytes", "partial"} {
				if v := sample[key]; v == nil || string(v) == "null" {
					return SandboxCommandStats{}, invalid
				}
			}
		}
		return out, nil
	}
	if out.ExitCode == nil || !present("timed_out") || !present("wall_time_ms") || !present("cpu_user_ms") ||
		!present("cpu_system_ms") || !present("peak_memory_bytes") || out.SandboxCommandUsage == nil ||
		out.WallTimeMillis < 0 || out.CPUUserMillis < 0 || out.CPUSystemMillis < 0 || out.PeakMemoryBytes < 0 {
		return SandboxCommandStats{}, invalid
	}
	return out, nil
}

// GetSandboxCommandStats reads a command's status and final usage without
// fetching its output or waiting for it to finish.
func (c *Client) GetSandboxCommandStats(ctx context.Context, id, token, handle string) (SandboxCommandStats, error) {
	return c.GetSandboxCommandStatsWithOptions(ctx, id, token, handle, SandboxCommandStatsOptions{})
}

// GetSandboxCommandStatsWithOptions optionally samples a running process group.
func (c *Client) GetSandboxCommandStatsWithOptions(ctx context.Context, id, token, handle string, opts SandboxCommandStatsOptions) (SandboxCommandStats, error) {
	if !ValidSandboxCommandHandle(handle) {
		return SandboxCommandStats{}, ErrValidation("invalid background command handle")
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodGet, "/exec/"+url.PathEscape(handle)+"/stats", opts.Query(), nil)
	if err != nil {
		return SandboxCommandStats{}, err
	}
	return opts.Decode(raw, handle)
}
