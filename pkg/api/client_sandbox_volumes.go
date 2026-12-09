package api

import (
	"context"
	"net/url"
)

// CreateSandboxVolume creates an empty named volume (ADR-20261209094558 §2).
func (c *Client) CreateSandboxVolume(ctx context.Context, req CreateSandboxVolumeRequest) (SandboxVolume, error) {
	var out SandboxVolume
	return out, c.do(ctx, "POST", "/v1/sandbox-volumes", req, &out)
}

// ListSandboxVolumes lists the account's named volumes, newest first.
func (c *Client) ListSandboxVolumes(ctx context.Context) (SandboxVolumeList, error) {
	var out SandboxVolumeList
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes", nil, &out)
}

// GetSandboxVolume reads one named volume by id or name.
func (c *Client) GetSandboxVolume(ctx context.Context, ref string) (SandboxVolume, error) {
	var out SandboxVolume
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes/"+url.PathEscape(ref), nil, &out)
}

// ListSandboxVolumeVersions lists a named volume's stored versions, newest
// first.
func (c *Client) ListSandboxVolumeVersions(ctx context.Context, ref string) (SandboxVolumeVersionList, error) {
	var out SandboxVolumeVersionList
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/versions", nil, &out)
}

// GrowSandboxVolume grows a named volume no session writes; it never
// shrinks.
func (c *Client) GrowSandboxVolume(ctx context.Context, ref string, sizeGB int) (SandboxVolume, error) {
	var out SandboxVolume
	return out, c.do(ctx, "PATCH", "/v1/sandbox-volumes/"+url.PathEscape(ref), GrowSandboxVolumeRequest{SizeGB: sizeGB}, &out)
}

// PublishSandboxVolume asks a named volume's writer for a version now. The
// answer's VersionRequestedAt is set while the version is being taken; it is
// nil when the volume has no writer, whose newest version already is its
// state.
func (c *Client) PublishSandboxVolume(ctx context.Context, ref string) (SandboxVolume, error) {
	var out SandboxVolume
	return out, c.do(ctx, "POST", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/versions", nil, &out)
}

// DeleteSandboxVolume deletes a named volume no live session attaches.
func (c *Client) DeleteSandboxVolume(ctx context.Context, ref string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-volumes/"+url.PathEscape(ref), nil, nil)
}
