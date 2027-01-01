package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

// RollbackSandboxVolume makes a named volume no session writes one of its
// stored versions again. The answer's CopyFromVersion is set until that is
// stored as the volume's newest version.
func (c *Client) RollbackSandboxVolume(ctx context.Context, ref, version string) (SandboxVolume, error) {
	var out SandboxVolume
	return out, c.do(ctx, "POST", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/rollback", RollbackSandboxVolumeRequest{Version: version}, &out)
}

// SandboxVolumeFileQuery names a path in a named volume's stored version;
// an empty Version is the newest.
type SandboxVolumeFileQuery struct {
	Path    string
	Version string
	// Cursor and Limit page a listing.
	Cursor string
	Limit  int
}

func (q SandboxVolumeFileQuery) values() url.Values {
	v := url.Values{"path": {q.Path}}
	if q.Version != "" {
		v.Set("version", q.Version)
	}
	if q.Cursor != "" {
		v.Set("cursor", q.Cursor)
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	return v
}

// ListSandboxVolumeFiles lists one directory of a named volume's stored
// version.
func (c *Client) ListSandboxVolumeFiles(ctx context.Context, ref string, q SandboxVolumeFileQuery) (SandboxVolumeFileList, error) {
	var out SandboxVolumeFileList
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files:list?"+q.values().Encode(), nil, &out)
}

// DownloadSandboxVolumeFile writes one file of a named volume's stored
// version to dst and returns the version it came from.
func (c *Client) DownloadSandboxVolumeFile(ctx context.Context, ref string, q SandboxVolumeFileQuery, dst io.Writer) (version string, n int64, err error) {
	resp, err := c.getSandboxVolumeFile(ctx, ref, q, "")
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength < 0 {
		return "", 0, errors.New("download sandbox volume file: no content length")
	}
	n, err = io.Copy(dst, io.LimitReader(resp.Body, resp.ContentLength+1))
	if err != nil {
		return "", n, fmt.Errorf("download sandbox volume file: %w", err)
	}
	if n != resp.ContentLength {
		return "", n, &ResponseTruncatedError{Expected: resp.ContentLength, Received: n}
	}
	return resp.Header.Get(SandboxVolumeVersionHeader), n, nil
}

// SandboxVolumeFileRange is part of a file of a named volume's stored
// version.
type SandboxVolumeFileRange struct {
	Version string
	Data    []byte
	Offset  int64
	Size    int64
}

// ReadSandboxVolumeFile reads up to maxBytes of a file from offset.
func (c *Client) ReadSandboxVolumeFile(ctx context.Context, ref string, q SandboxVolumeFileQuery, offset int64, maxBytes int) (SandboxVolumeFileRange, error) {
	out := SandboxVolumeFileRange{Offset: offset}
	if offset < 0 || maxBytes < 1 {
		return out, errors.New("read sandbox volume file: offset must not be negative and maxBytes at least 1")
	}
	resp, err := c.getSandboxVolumeFile(ctx, ref, q, fmt.Sprintf("bytes=%d-%d", offset, offset+int64(maxBytes)-1))
	if err != nil {
		return out, err
	}
	defer func() { _ = resp.Body.Close() }()
	out.Version = resp.Header.Get(SandboxVolumeVersionHeader)
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if out.Data, err = io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes))); err != nil {
			return out, fmt.Errorf("read sandbox volume file: %w", err)
		}
		_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
		if out.Size, err = strconv.ParseInt(total, 10, 64); err != nil {
			return out, fmt.Errorf("read sandbox volume file: content range: %w", err)
		}
	case http.StatusRequestedRangeNotSatisfiable: // at or past the end
		_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
		if out.Size, err = strconv.ParseInt(total, 10, 64); err != nil {
			return out, fmt.Errorf("read sandbox volume file: content range: %w", err)
		}
	default: // 200: an empty file has no ranges
	}
	return out, nil
}

// getSandboxVolumeFile asks for a file, or a byte range of it. The caller
// closes the body.
func (c *Client) getSandboxVolumeFile(ctx context.Context, ref string, q SandboxVolumeFileQuery, byteRange string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files?"+q.values().Encode(), nil)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	cli := *c.http
	if !c.requestTimeoutExplicit {
		cli.Timeout = SandboxArchiveDownloadTimeout(int64(SandboxVolumeDownloadMaxBytes))
	}
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read sandbox volume file: %w", err)
	}
	if resp.StatusCode == http.StatusOK || byteRange != "" && (resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusRequestedRangeNotSatisfiable) {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBoundedResponse(resp, maxResponseBodyBytes)
	if err != nil {
		return nil, err
	}
	return nil, apiErrorFromResponse(resp, data)
}

// UploadSandboxVolumeFile sends one file of size bytes to a named volume no
// session writes. mode is its permission bits; 0 leaves the default. The
// file is in the volume once GetSandboxVolumeUpload says applied.
func (c *Client) UploadSandboxVolumeFile(ctx context.Context, ref, path string, mode uint32, body io.Reader, size int64) (SandboxVolumeUpload, error) {
	var out SandboxVolumeUpload
	q := url.Values{"path": {path}}
	if mode != 0 {
		q.Set("mode", strconv.FormatUint(uint64(mode), 8))
	}
	if size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+"/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files?"+q.Encode(), body)
	if err != nil {
		return out, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := c.uploadHTTP()
	if c.deployHTTP == nil && !c.requestTimeoutExplicit && client.Timeout == DefaultClientTimeout {
		client = c.sandboxSessionWithTimeout(c.token, SandboxSourceUploadTimeout, sandboxSourceUploadTransport).http
	}
	httpClient := *client
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return out, c.doReq(&httpClient, req, &out)
}

// DeleteSandboxVolumeFile deletes what is at path in a named volume no
// session writes; recursive lets it take a directory that holds something.
// It is done once GetSandboxVolumeUpload says applied.
func (c *Client) DeleteSandboxVolumeFile(ctx context.Context, ref, path string, recursive bool) (SandboxVolumeUpload, error) {
	var out SandboxVolumeUpload
	q := url.Values{"path": {path}}
	if recursive {
		q.Set("recursive", "true")
	}
	return out, c.do(ctx, "DELETE", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files?"+q.Encode(), nil, &out)
}

// MoveSandboxVolumeFile renames a file, or a directory within its parent, in
// a named volume no session writes.
func (c *Client) MoveSandboxVolumeFile(ctx context.Context, ref, from, to string) (SandboxVolumeUpload, error) {
	var out SandboxVolumeUpload
	return out, c.do(ctx, "POST", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files:move", MoveSandboxVolumeFileRequest{From: from, To: to}, &out)
}

// MakeSandboxVolumeDirectory makes a directory, and its parents, in a named
// volume no session writes.
func (c *Client) MakeSandboxVolumeDirectory(ctx context.Context, ref, path string) (SandboxVolumeUpload, error) {
	var out SandboxVolumeUpload
	return out, c.do(ctx, "POST", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files:mkdir", MakeSandboxVolumeDirectoryRequest{Path: path}, &out)
}

// DiffSandboxVolume lists what changed at and beneath path from one stored
// version to another; an empty to is the newest, and an empty path the
// volume's root.
func (c *Client) DiffSandboxVolume(ctx context.Context, ref, from, to, path string) (SandboxVolumeDiff, error) {
	var out SandboxVolumeDiff
	q := url.Values{"from": {from}}
	if to != "" {
		q.Set("to", to)
	}
	if path != "" {
		q.Set("path", path)
	}
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/files:diff?"+q.Encode(), nil, &out)
}

// GetSandboxVolumeUpload reads one upload, or other change, to a named
// volume.
func (c *Client) GetSandboxVolumeUpload(ctx context.Context, ref, id string) (SandboxVolumeUpload, error) {
	var out SandboxVolumeUpload
	return out, c.do(ctx, "GET", "/v1/sandbox-volumes/"+url.PathEscape(ref)+"/uploads/"+url.PathEscape(id), nil, &out)
}
