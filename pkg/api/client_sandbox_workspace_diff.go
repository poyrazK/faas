package api

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SandboxWorkspaceBaselineRequest selects a tree of regular files. Exclusions
// are directory basenames in addition to .git and node_modules.
type SandboxWorkspaceBaselineRequest struct {
	Path        string   `json:"path,omitempty" jsonschema:"Directory under /workspace. Defaults to the workspace root."`
	ExcludeDirs []string `json:"exclude_dirs,omitempty" jsonschema:"Additional directory names to skip at every depth, up to 32. No globs or paths."`
	RetainText  bool     `json:"retain_text,omitempty" jsonschema:"Keep small UTF-8 files in guest memory for optional unified diffs. May include sensitive text."`
}

func (r SandboxWorkspaceBaselineRequest) Validate() *Problem {
	if len(r.Path) > SandboxFilePathMaxBytes || !utf8.ValidString(r.Path) || strings.ContainsRune(r.Path, 0) {
		return ErrValidation("path must be at most 4096 bytes of UTF-8 without NUL")
	}
	if len(r.ExcludeDirs) > 32 {
		return ErrValidation("exclude_dirs accepts at most 32 directory names")
	}
	for _, name := range r.ExcludeDirs {
		if len(name) > 255 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "/\x00*?[\\") {
			return ErrValidation("each exclude_dirs entry must be a literal directory name up to 255 bytes")
		}
	}
	return nil
}

// SandboxWorkspaceBaseline describes the one active baseline in a guest.
type SandboxWorkspaceBaseline struct {
	BaselineID    string `json:"baseline_id"`
	Path          string `json:"path"`
	Files         int    `json:"files"`
	Bytes         int64  `json:"bytes"`
	RetainedFiles int    `json:"retained_files"`
	RetainedBytes int    `json:"retained_bytes"`
}

type SandboxWorkspaceDiffRequest struct {
	BaselineID     string `json:"baseline_id" jsonschema:"ID returned by the baseline operation in this session."`
	After          string `json:"after,omitempty" jsonschema:"Copy next_after from the previous page. Each page compares the live workspace again."`
	Limit          int    `json:"limit,omitempty" jsonschema:"Maximum changed files per page, from 1 to 100. Defaults to 100."`
	IncludePatches bool   `json:"include_patches,omitempty" jsonschema:"Include file metadata and available unified diffs. Requires a baseline with retain_text."`
}

func validWorkspaceBaselineID(id string) bool {
	return len(id) == 36 && uuid.Validate(id) == nil
}

func (r SandboxWorkspaceDiffRequest) Validate() *Problem {
	if !validWorkspaceBaselineID(r.BaselineID) {
		return ErrValidation("baseline_id must be a UUID from this sandbox")
	}
	if r.Limit < 0 || r.Limit > SandboxWorkspaceMaxChanges {
		return ErrValidation("limit must be between 1 and 100 when set")
	}
	if r.After != "" && !validWorkspaceChangePath(r.After) {
		return ErrValidation("after must be a workspace-relative file path")
	}
	return nil
}

func validWorkspaceChangePath(p string) bool {
	return p != "." && len(p) <= SandboxFilePathMaxBytes && fs.ValidPath(p) && !strings.ContainsRune(p, 0)
}

type SandboxWorkspaceFile struct {
	Bytes  int64  `json:"bytes"`
	Mode   uint32 `json:"mode"`
	SHA256 string `json:"sha256"`
}

type SandboxWorkspaceChange struct {
	Path         string                `json:"path"`
	Before       *SandboxWorkspaceFile `json:"before,omitempty"`
	After        *SandboxWorkspaceFile `json:"after,omitempty"`
	Patch        string                `json:"patch,omitempty"`
	PatchOmitted string                `json:"patch_omitted,omitempty"`
}

// SandboxWorkspaceDiff groups one page of paths by change type. TotalChanges
// counts the entire comparison, including paths before the page cursor.
type SandboxWorkspaceDiff struct {
	BaselineID   string                   `json:"baseline_id"`
	Added        []string                 `json:"added"`
	Modified     []string                 `json:"modified"`
	Deleted      []string                 `json:"deleted"`
	TotalChanges int                      `json:"total_changes"`
	NextAfter    string                   `json:"next_after,omitempty"`
	Details      []SandboxWorkspaceChange `json:"details,omitempty"`
}

// CreateSandboxWorkspaceBaseline replaces the previous baseline on success.
func (c *Client) CreateSandboxWorkspaceBaseline(ctx context.Context, id, token string, req SandboxWorkspaceBaselineRequest) (SandboxWorkspaceBaseline, error) {
	var out SandboxWorkspaceBaseline
	if prob := req.Validate(); prob != nil {
		return out, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:baseline", nil, req)
	if err != nil {
		return out, err
	}
	return DecodeSandboxWorkspaceBaseline(raw, req)
}

func DecodeSandboxWorkspaceBaseline(raw json.RawMessage, req SandboxWorkspaceBaselineRequest) (SandboxWorkspaceBaseline, error) {
	var out SandboxWorkspaceBaseline
	if len(raw) > SandboxWorkspaceMaxResponseBytes || json.Unmarshal(raw, &out) != nil || !validWorkspaceBaselineID(out.BaselineID) ||
		(out.Path != "." && !validWorkspaceChangePath(out.Path)) || out.Files < 0 || out.Files > SandboxWorkspaceMaxEntries ||
		out.Bytes < 0 || out.Bytes > SandboxWorkspaceMaxScanBytes || out.RetainedFiles < 0 || out.RetainedFiles > out.Files ||
		out.RetainedBytes < 0 || out.RetainedBytes > SandboxWorkspaceMaxRetainedBytes || int64(out.RetainedBytes) > out.Bytes ||
		(!req.RetainText && (out.RetainedFiles != 0 || out.RetainedBytes != 0)) {
		return SandboxWorkspaceBaseline{}, errors.New("api: invalid sandbox workspace baseline")
	}
	return out, nil
}

// DiffSandboxWorkspace compares the current tree without advancing the baseline.
func (c *Client) DiffSandboxWorkspace(ctx context.Context, id, token string, req SandboxWorkspaceDiffRequest) (SandboxWorkspaceDiff, error) {
	var out SandboxWorkspaceDiff
	if prob := req.Validate(); prob != nil {
		return out, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:diff", nil, req)
	if err != nil {
		return out, err
	}
	if len(raw) > SandboxWorkspaceMaxResponseBytes || json.Unmarshal(raw, &out) != nil || !out.validPage(req) {
		return SandboxWorkspaceDiff{}, errors.New("api: invalid sandbox workspace diff")
	}
	return out, nil
}

func (d SandboxWorkspaceDiff) validPage(req SandboxWorkspaceDiffRequest) bool {
	n := len(d.Added) + len(d.Modified) + len(d.Deleted)
	if d.BaselineID != req.BaselineID || d.Added == nil || d.Modified == nil || d.Deleted == nil ||
		n > SandboxWorkspaceMaxChanges || (req.Limit > 0 && n > req.Limit) || n > d.TotalChanges || d.TotalChanges > 2*SandboxWorkspaceMaxEntries ||
		(req.IncludePatches && len(d.Details) != n) || (!req.IncludePatches && len(d.Details) != 0) {
		return false
	}
	seen := make(map[string]bool, n)
	last := ""
	for _, group := range [][]string{d.Added, d.Modified, d.Deleted} {
		for _, name := range group {
			if !validWorkspaceChangePath(name) || name <= req.After || seen[name] {
				return false
			}
			last = max(last, name)
			seen[name] = true
		}
	}
	for _, detail := range d.Details {
		if !seen[detail.Path] || (detail.Patch == "") == (detail.PatchOmitted == "") {
			return false
		}
		delete(seen, detail.Path)
	}
	if d.NextAfter != "" {
		return d.NextAfter == last && n < d.TotalChanges
	}
	return req.After != "" || n == d.TotalChanges
}
