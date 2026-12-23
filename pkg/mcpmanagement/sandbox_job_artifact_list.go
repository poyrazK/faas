package mcpmanagement

import (
	"context"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const listSandboxJobArtifactFilesTool = "gregale_list_sandbox_job_artifact_files"

type listSandboxJobArtifactFilesArgs struct {
	Artifact string `json:"artifact,omitempty" jsonschema:"Saved directory from artifacts[].path. Defaults to the first archive."`
	JobID    string `json:"job_id" jsonschema:"Sandbox job ID"`
	Offset   int    `json:"offset,omitempty" jsonschema:"File offset from next_offset on a previous page; default 0"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum files per page (1 to 100); default 50"`
}

func (m *management) listSandboxJobArtifactFiles(ctx context.Context, a listSandboxJobArtifactFilesArgs) (any, error) {
	if a.Limit == 0 {
		a.Limit = workspacearchive.DefaultFilePageLimit
	}
	if a.Offset < 0 || a.Offset > api.SandboxArchiveEntriesMax || a.Limit < 1 || a.Limit > workspacearchive.MaxFilePageLimit {
		return nil, invalid("invalid_argument", fmt.Sprintf("provide a file offset from 0 to %d and a limit from 1 to %d",
			api.SandboxArchiveEntriesMax, workspacearchive.MaxFilePageLimit))
	}
	receipt, err := m.sandboxJobArchiveReceipt(ctx, a.JobID, a.Artifact)
	if err != nil {
		return nil, err
	}
	var page workspacearchive.FilePage
	err = m.readVerifiedSandboxArtifact(ctx, receipt, func(r io.Reader, maxBytes int64) error {
		var err error
		page, err = workspacearchive.ListFiles(r, a.Offset, a.Limit, maxBytes, api.SandboxArchiveEntriesMax)
		return err
	})
	if err != nil {
		return nil, err
	}
	return struct {
		JobID string `json:"job_id"`
		workspacearchive.FilePage
	}{JobID: a.JobID, FilePage: page}, nil
}
