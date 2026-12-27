package api

// Sandbox folders (ADR-20261225190000): a folder of one session saved as a
// workspace snapshot and unpacked into others as a private, writable copy.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SandboxFolderPathMax bounds a mounted folder's path in bytes.
const SandboxFolderPathMax = 1024

// MountSandboxFolderRequest is POST /v1/sandboxes/{id}/folders: the snapshot
// workspace:persist answered, and the directory its files appear in. Path is
// absolute under /workspace or relative to it.
type MountSandboxFolderRequest struct {
	SnapshotID string `json:"snapshot_id"`
	Path       string `json:"path"`
}

// SandboxFolder answers a mount. Path is absolute.
type SandboxFolder struct {
	SandboxID  string `json:"sandbox_id"`
	SnapshotID string `json:"snapshot_id"`
	Path       string `json:"path"`
	// Bytes is the compressed size of the snapshot.
	Bytes int64 `json:"bytes"`
}

// Validate checks the request and answers the path relative to /workspace.
func (r MountSandboxFolderRequest) Validate() (string, *Problem) {
	if _, err := uuid.Parse(r.SnapshotID); err != nil {
		return "", ErrValidation("snapshot_id must be a sandbox snapshot ID")
	}
	switch {
	case r.Path == "":
		return "", ErrValidation("path is required, such as /workspace/node_modules")
	case len(r.Path) > SandboxFolderPathMax || !utf8.ValidString(r.Path) || strings.IndexByte(r.Path, 0) >= 0:
		return "", ErrValidation(fmt.Sprintf("path must be at most %d bytes of UTF-8 without NUL", SandboxFolderPathMax))
	}
	rel := path.Clean(r.Path)
	if path.IsAbs(rel) {
		inside, ok := strings.CutPrefix(rel, "/workspace/")
		if !ok {
			return "", ErrValidation("path must be a directory inside /workspace")
		}
		rel = inside
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", ErrValidation("path must be a directory inside /workspace")
	}
	return rel, nil
}

// MountSandboxFolder unpacks a snapshot into a new directory of a running
// session.
func (c *Client) MountSandboxFolder(ctx context.Context, id string, req MountSandboxFolderRequest) (SandboxFolder, error) {
	client := *c
	client.http = c.uploadHTTP()
	session := client.sandboxSession(c.token)
	var out SandboxFolder
	err := session.do(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/folders", req, &out)
	return out, err
}
