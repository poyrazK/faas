package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// SandboxFileRangeOptions selects bytes starting at Offset or, with Tail,
// ending at the file's current size. MaxBytes defaults to 64 KiB.
type SandboxFileRangeOptions struct {
	Offset   int64
	Tail     bool
	MaxBytes int64
}

// SandboxFileRange is a single read of [Offset, NextOffset). Size is the
// size observed on the open file for this call. JSON encodes Data as base64.
type SandboxFileRange struct {
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"next_offset"`
	Size       int64  `json:"size"`
	Data       []byte `json:"data"`
}

// ReadSandboxFileRange fetches a bounded part of a workspace file. Pass
// NextOffset as the next Offset to continue, including after an append.
func (c *Client) ReadSandboxFileRange(ctx context.Context, id, token, path string, opts SandboxFileRangeOptions) (SandboxFileRange, error) {
	var empty SandboxFileRange
	if opts.MaxBytes == 0 {
		opts.MaxBytes = SandboxFileRangeMaxBytes
	}
	if path == "" || opts.Offset < 0 || (opts.Tail && opts.Offset != 0) {
		return empty, errors.New("api: provide a file path and either a non-negative offset or tail")
	}
	if opts.MaxBytes < 1 || opts.MaxBytes > SandboxFileRangeMaxBytes {
		return empty, fmt.Errorf("api: max_bytes must be from 1 to %d", SandboxFileRangeMaxBytes)
	}
	q := url.Values{"path": {path}, "max_bytes": {strconv.FormatInt(opts.MaxBytes, 10)}}
	if opts.Tail {
		q.Set("tail", "true")
	} else {
		q.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodGet, "/files:range", q, nil)
	if err != nil {
		return empty, err
	}
	var page SandboxFileRange
	if err := json.Unmarshal(raw, &page); err != nil {
		return empty, fmt.Errorf("api: decode sandbox file range: %w", err)
	}
	// Never follow a cursor or return more bytes than requested on the
	// strength of a malformed guest response.
	start := opts.Offset
	if opts.Tail {
		start = max(0, page.Size-opts.MaxBytes)
	}
	if page.Data == nil || page.Offset != start || page.Size < start ||
		int64(len(page.Data)) != min(opts.MaxBytes, page.Size-start) || page.NextOffset != start+int64(len(page.Data)) {
		return empty, errors.New("api: inconsistent sandbox file range")
	}
	return page, nil
}
