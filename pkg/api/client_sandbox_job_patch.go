package api

import (
	"context"
	"net/http"
)

// SandboxJobPatch describes the source changes used by an edited rerun.
type SandboxJobPatch struct {
	JobID            string                `json:"job_id"`
	ParentJobID      string                `json:"parent_job_id"`
	BaseCommit       string                `json:"base_commit,omitempty"`
	BaseSnapshotID   string                `json:"base_snapshot_id,omitempty"`
	SourceSnapshotID string                `json:"source_snapshot_id"`
	SourceSHA256     string                `json:"source_sha256"`
	Files            []SandboxJobPatchFile `json:"files"`
	ChangedFiles     int                   `json:"changed_files"`
	UnsupportedFiles int                   `json:"unsupported_files"`
	FilesTruncated   bool                  `json:"files_truncated,omitempty"`
	PatchTruncated   bool                  `json:"patch_truncated,omitempty"`
	Complete         bool                  `json:"complete"`
	Preview          bool                  `json:"preview,omitempty"`
	Patch            string                `json:"patch,omitempty"`
}

type SandboxJobPatchFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Format string `json:"format"`
}

// GetSandboxJobPatch reads the full bounded patch or its smaller review preview.
func (c *Client) GetSandboxJobPatch(ctx context.Context, id string, preview bool) (SandboxJobPatch, error) {
	var result SandboxJobPatch
	reqPath := sandboxJobPath(id) + "/patch"
	if preview {
		reqPath += "?preview=true"
	}
	err := c.doWithClientAndIdempotencyKey(ctx, c.uploadHTTP(), http.MethodGet, reqPath, nil, &result, "")
	return result, err
}
