package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Named volumes that apps read (ADR-20261228093500).
const (
	// CodeVolumeNoVersion: a deploy attaches a volume nothing was stored in.
	CodeVolumeNoVersion = "volume_no_version"
	// CodeVolumeVersionGone: a rollback's volume version was deleted since.
	CodeVolumeVersionGone = "volume_version_gone"
	// CodeVolumesNotPlaced: no node can hold what a deployment reads.
	CodeVolumesNotPlaced = "volumes_not_placed"
	// CodeVolumePublishFailed starts the message of a job task whose command
	// succeeded but whose volume was not stored.
	CodeVolumePublishFailed = "volume_publish_failed"
	// CodeAppVolumesUnavailable: apps cannot read volumes here yet.
	CodeAppVolumesUnavailable = "app_volumes_unavailable"
	// CodeVolumeNotShared: a teammate adds a volume of the app's creator.
	CodeVolumeNotShared = "volume_not_shared"
)

// AppVolumeAttach is a named volume an app reads.
type AppVolumeAttach struct {
	// Volume is the volume's ID or name.
	Volume string `json:"volume"`
	// MountPath is where the app sees the files, read-only: absolute, outside
	// the system directories, /app, /workspace and /tmp.
	MountPath string `json:"mount_path"`
	// Version pins a stored version; empty takes the newest at each deploy.
	Version string `json:"version,omitempty"`
}

// PutAppVolumesRequest replaces the volumes an app reads, from its next
// deployment on. An empty list removes them.
type PutAppVolumesRequest struct {
	Volumes []AppVolumeAttach `json:"volumes"`
}

// AppVolume is a volume an app reads.
type AppVolume struct {
	VolumeID  string `json:"volume_id"`
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	// Version is the pinned version, if any.
	Version string `json:"version,omitempty"`
	// LatestVersion is the volume's newest stored version, and
	// DeployedVersion the one the app's newest live deployment reads.
	LatestVersion   string `json:"latest_version,omitempty"`
	DeployedVersion string `json:"deployed_version,omitempty"`
}

// AppVolumeList is an app's volumes.
type AppVolumeList struct {
	Volumes []AppVolume `json:"volumes"`
}

// RefreshAppVolumesRequest deploys an app again to read its volumes' newest
// versions.
type RefreshAppVolumesRequest struct {
	// Force deploys even when the live deployment reads the newest ones.
	Force bool `json:"force,omitempty"`
}

// RefreshAppVolumesResponse has the new deployment, or UpToDate when the live
// one already reads the newest versions.
type RefreshAppVolumesResponse struct {
	UpToDate   bool                `json:"up_to_date"`
	Deployment *DeploymentResponse `json:"deployment,omitempty"`
}

// AppVolumeMountPathProblem says why an app cannot mount a volume at p, or "".
func AppVolumeMountPathProblem(p string) string {
	if p == "/app" {
		return "mount_path cannot be /app, which holds the app's own code; use a directory inside it"
	}
	return SandboxVolumeMountPathProblem(p)
}

// AppVolumesProblem says what is wrong with the volumes an app would read, or
// "". The plan's count is checked apart.
func AppVolumesProblem(vols []AppVolumeAttach) string {
	for i, v := range vols {
		if v.Volume == "" {
			return "each volume names a volume by id or name"
		}
		if detail := AppVolumeMountPathProblem(v.MountPath); detail != "" {
			return detail
		}
		for _, prev := range vols[:i] {
			switch {
			case SandboxVolumeMountsNest(prev.MountPath, v.MountPath):
				return "two volumes cannot mount on or inside each other: " + prev.MountPath + " and " + v.MountPath
			case prev.Volume == v.Volume:
				return "an app attaches a volume once: " + v.Volume
			}
		}
	}
	return ""
}

// AppVolumes lists the volumes an app reads.
func (c *Client) AppVolumes(ctx context.Context, slug string) (AppVolumeList, error) {
	var out AppVolumeList
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/volumes", nil, &out)
}

// PutAppVolumes replaces the volumes an app reads.
func (c *Client) PutAppVolumes(ctx context.Context, slug string, req PutAppVolumesRequest) (AppVolumeList, error) {
	var out AppVolumeList
	return out, c.do(ctx, "PUT", "/v1/apps/"+url.PathEscape(slug)+"/volumes", req, &out)
}

// RefreshAppVolumes deploys an app's live source again with the newest version
// of each volume it does not pin.
func (c *Client) RefreshAppVolumes(ctx context.Context, slug string, req RefreshAppVolumesRequest) (RefreshAppVolumesResponse, error) {
	var out RefreshAppVolumesResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+url.PathEscape(slug)+"/volumes/refresh", req, &out)
}

// ErrAppVolumesUnavailable refuses volumes on apps where they are off.
func ErrAppVolumesUnavailable() *Problem {
	return NewProblem(http.StatusForbidden, CodeAppVolumesUnavailable, "App volumes unavailable",
		"apps cannot read named volumes on this platform yet")
}

// ErrVolumeNotShared refuses a teammate adding a volume of the app's creator.
func ErrVolumeNotShared() *Problem {
	return NewProblem(http.StatusForbidden, CodeVolumeNotShared, "Volume is not shared",
		"only the account that owns a volume can add it to an app. Ask the app's creator to add it; deploys by teammates then read it")
}

// ErrVolumeNoVersion refuses a deployment that would read an empty volume.
func ErrVolumeNoVersion(volume string) *Problem {
	return NewProblem(http.StatusConflict, CodeVolumeNoVersion, "Volume has no stored version",
		fmt.Sprintf("volume %q has no stored version to deploy with. Write to it from a sandbox, or remove it from the app, then deploy again", volume))
}

// ErrVolumeVersionGone refuses a rollback to a deployment whose data is gone.
func ErrVolumeVersionGone(volume string) *Problem {
	return NewProblem(http.StatusConflict, CodeVolumeVersionGone, "Volume version is gone",
		fmt.Sprintf("the version of volume %q that deployment read was deleted. An app's last %d replaced deployments keep theirs. Deploy again to run with the newest version", volume, AppVolumeRollbackDeploymentsKept))
}

// ErrAppVolumesNotPlaced fails a deployment no node has room for.
func ErrAppVolumesNotPlaced() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeVolumesNotPlaced, "Volumes could not be placed",
		"no server has room for the volumes this deployment reads. Attach a smaller volume, or deploy again later")
}
