package mcpmanagement

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const (
	readSandboxJobArtifactFileTool = "gregale_read_sandbox_job_artifact_file"
	// Leave room for JSON escaping of the content and path in an MCP result.
	sandboxJobArtifactExcerptBytes = 16 << 10
)

type readSandboxJobArtifactFileArgs struct {
	Artifact string `json:"artifact,omitempty" jsonschema:"Saved directory from artifacts[].path. Defaults to the first archive."`
	JobID    string `json:"job_id" jsonschema:"Sandbox job ID"`
	Path     string `json:"path" jsonschema:"File path relative to the saved artifact directory, such as junit.xml"`
}

type sandboxJobArtifactFile struct {
	JobID     string `json:"job_id"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

func (m *management) readSandboxJobArtifactFile(ctx context.Context, a readSandboxJobArtifactFileArgs) (any, error) {
	if err := validSandboxPath(a.Path); err != nil {
		return nil, err
	}
	if !fs.ValidPath(a.Path) || a.Path == "." || strings.ContainsRune(a.Path, '\\') {
		return nil, invalid("invalid_argument", "path must name a file relative to the artifact directory")
	}

	receipt, err := m.sandboxJobArchiveReceipt(ctx, a.JobID, a.Artifact)
	if err != nil {
		return nil, err
	}
	data, size, err := m.readVerifiedSandboxArtifactFile(ctx, receipt, a.Path)
	if err != nil {
		return nil, err
	}
	text := safetext.Clean(string(data))
	excerpt := safetext.Truncate(text, sandboxJobArtifactExcerptBytes)
	return sandboxJobArtifactFile{
		JobID: a.JobID, Path: a.Path, SizeBytes: size,
		Content: excerpt, Truncated: int64(len(data)) < size || len(excerpt) < len(text),
	}, nil
}

func (m *management) readVerifiedSandboxArtifactFile(ctx context.Context, receipt api.PersistSandboxWorkspaceResponse, path string) ([]byte, int64, error) {
	var data []byte
	var size int64
	var missing bool
	err := m.readVerifiedSandboxArtifact(ctx, receipt, func(r io.Reader, maxBytes int64) error {
		var err error
		data, size, err = workspacearchive.ReadFilePrefix(r, path, sandboxJobArtifactExcerptBytes, maxBytes, api.SandboxArchiveEntriesMax)
		// A missing file has still consumed the archive. Verify its checksum
		// before reporting that the requested path is absent.
		if errors.Is(err, fs.ErrNotExist) {
			missing = true
			return nil
		}
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	if missing {
		return nil, 0, invalid("sandbox_job_artifact_file_not_found", "the saved archive has no regular file at that path")
	}
	return data, size, nil
}

func (m *management) readVerifiedSandboxArtifact(ctx context.Context, receipt api.PersistSandboxWorkspaceResponse, read func(io.Reader, int64) error) error {
	maxBytes := int64(api.SandboxWorkspaceArchiveMaxMB[api.PlanScale.PlanIndex()]) << 20
	if receipt.Bytes <= 0 || receipt.Bytes > maxBytes {
		return invalid("sandbox_job_archive_invalid", "the archive receipt has an invalid size")
	}
	if api.SandboxArchiveDownloadTimeout(receipt.Bytes) > sandboxArtifactInspectionTimeout {
		return &api.APIError{Problem: *api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeSandboxArtifactInspectionTooLarge,
			"Artifact too large to inspect", "the archive cannot be verified within the MCP request budget").
			WithHint("Use gregale_get_sandbox_job_artifact with this job ID to download the archive.")}
	}
	link, err := m.sandboxArchiveDownloadLink(ctx, receipt)
	if err != nil {
		return err
	}
	body, err := m.client.OpenSandboxArchive(ctx, link)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	err = workspacearchive.ReadVerified(body, receipt.Bytes, receipt.SHA256, func(r io.Reader) error {
		return read(r, maxBytes)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return invalid("sandbox_job_archive_invalid", "the archive could not be verified against the job receipt")
	}
	return nil
}
