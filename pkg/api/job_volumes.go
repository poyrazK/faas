package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Named volumes that jobs attach (ADR-20261228093500 §4).

// CodeJobVolumeOneTask: a run of a job that writes a volume has several tasks.
const CodeJobVolumeOneTask = "job_volume_one_task"

// JobVolumeAttach is a named volume a job attaches.
type JobVolumeAttach struct {
	// Volume is the volume's ID or name.
	Volume string `json:"volume"`
	// MountPath is where the job sees the files: absolute, outside the system
	// directories, /app, /workspace and /tmp.
	MountPath string `json:"mount_path"`
	// Mode is ro (the default), or rw for the one volume the job writes. Only
	// a run that succeeds makes what it wrote the volume's newest version.
	Mode string `json:"mode,omitempty"`
	// Version pins a stored version to read; empty takes the newest as each
	// run is created.
	Version string `json:"version,omitempty"`
}

// PutJobVolumesRequest replaces the volumes a job attaches, from its next run
// on. An empty list removes them.
type PutJobVolumesRequest struct {
	Volumes []JobVolumeAttach `json:"volumes"`
}

// JobVolume is a volume a job attaches.
type JobVolume struct {
	VolumeID  string `json:"volume_id"`
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	Mode      string `json:"mode"`
	// Version is the pinned version, if any.
	Version string `json:"version,omitempty"`
}

// JobVolumeList is a job's volumes.
type JobVolumeList struct {
	Volumes []JobVolume `json:"volumes"`
}

// JobRunVolume is a volume one run attaches.
type JobRunVolume struct {
	VolumeID  string `json:"volume_id"`
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	Mode      string `json:"mode"`
	// Version is the one the run reads, or whose files it started from.
	Version string `json:"version,omitempty"`
	// PublishedVersion is the version the run wrote.
	PublishedVersion string `json:"published_version,omitempty"`
}

// JobRunVolumeList is a run's volumes.
type JobRunVolumeList struct {
	Volumes []JobRunVolume `json:"volumes"`
}

// JobVolumesProblem says what is wrong with the volumes a job would attach, or
// "". The plan's count is checked apart.
func JobVolumesProblem(vols []JobVolumeAttach) string {
	written := ""
	for i, v := range vols {
		switch {
		case v.Volume == "":
			return "each volume names a volume by id or name"
		case v.Mode != "" && v.Mode != SandboxVolumeModeRO && v.Mode != SandboxVolumeModeRW:
			return "a volume's mode is ro or rw"
		case v.Mode == SandboxVolumeModeRW && v.Version != "":
			return "a job writes over the volume's newest version; version goes with mode ro"
		case v.Mode == SandboxVolumeModeRW && written != "":
			return "a job writes one volume at most: " + written + " and " + v.Volume + " are both rw"
		}
		if v.Mode == SandboxVolumeModeRW {
			written = v.Volume
		}
		if detail := SandboxVolumeMountPathProblem(v.MountPath); detail != "" {
			return detail
		}
		for _, prev := range vols[:i] {
			switch {
			case SandboxVolumeMountsNest(prev.MountPath, v.MountPath):
				return "two volumes cannot mount on or inside each other: " + prev.MountPath + " and " + v.MountPath
			case prev.Volume == v.Volume:
				return "a job attaches a volume once: " + v.Volume
			}
		}
	}
	return ""
}

// JobVolumes lists the volumes a job attaches.
func (c *Client) JobVolumes(ctx context.Context, job string) (JobVolumeList, error) {
	var out JobVolumeList
	return out, c.do(ctx, "GET", "/v1/jobs/"+url.PathEscape(job)+"/volumes", nil, &out)
}

// PutJobVolumes replaces the volumes a job attaches.
func (c *Client) PutJobVolumes(ctx context.Context, job string, req PutJobVolumesRequest) (JobVolumeList, error) {
	var out JobVolumeList
	return out, c.do(ctx, "PUT", "/v1/jobs/"+url.PathEscape(job)+"/volumes", req, &out)
}

// JobRunVolumes lists the volume versions a run attaches and the one it wrote.
func (c *Client) JobRunVolumes(ctx context.Context, job, runID string) (JobRunVolumeList, error) {
	var out JobRunVolumeList
	return out, c.do(ctx, "GET", "/v1/jobs/"+url.PathEscape(job)+"/runs/"+url.PathEscape(runID)+"/volumes", nil, &out)
}

// ErrJobVolumesUnavailable refuses volumes on jobs where they are off.
func ErrJobVolumesUnavailable() *Problem {
	return NewProblem(http.StatusForbidden, CodeAppVolumesUnavailable, "Job volumes unavailable",
		"jobs cannot attach named volumes on this platform yet")
}

// ErrJobVolumeNoVersion refuses a run, or a job, that would read an empty
// volume.
func ErrJobVolumeNoVersion(volume string) *Problem {
	return NewProblem(http.StatusConflict, CodeVolumeNoVersion, "Volume has no stored version",
		fmt.Sprintf("volume %q has no stored version for the job to read. Write to it first, from a sandbox or a job that attaches it rw", volume))
}

// ErrJobVolumeOneTask refuses several tasks that would all write one volume.
func ErrJobVolumeOneTask(volume string) *Problem {
	return NewProblem(http.StatusBadRequest, CodeJobVolumeOneTask, "One task writes a volume",
		fmt.Sprintf("the job writes volume %q, which has one writer at a time, so each run has one task. Ask for 1 task, or attach the volume ro", volume))
}
