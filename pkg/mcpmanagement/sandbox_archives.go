package mcpmanagement

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type sandboxArchiveArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	Directory string `json:"directory" jsonschema:"Path to archive inside the workspace, such as /workspace/test-results"`
}

func (m *management) createSandboxArchiveLink(ctx context.Context, a sandboxArchiveArgs) (any, error) {
	rel, inside := sandboxproto.WorkspacePath("/workspace", a.Directory)
	if a.Directory == "" || !inside {
		return nil, invalid("invalid_argument", "directory must name a path inside /workspace")
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	// Workspace calls run on the compute gateway just like app log streams.
	snap, err := m.logsClient().PersistSandboxWorkspace(ctx, a.SandboxID, token, rel)
	if err != nil {
		return nil, m.sandboxDataError(a.SandboxID, err)
	}
	if snap.SnapshotID == "" {
		return nil, invalid("invalid_response", "the sandbox did not return a snapshot ID")
	}
	link, err := m.sandboxArchiveDownloadURL(ctx, snap)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = m.client.DeleteSandboxSnapshot(cleanup, snap.SnapshotID)
		return nil, err
	}
	return link, nil
}

func (m *management) sandboxArchiveDownloadURL(ctx context.Context, snap api.PersistSandboxWorkspaceResponse) (api.SandboxArchiveLink, error) {
	link, err := m.sandboxArchiveDownloadLink(ctx, snap)
	if err != nil {
		return link, err
	}
	link.URL = strings.TrimRight(m.publicAPIBase(), "/") + link.URL
	return link, nil
}

func (m *management) sandboxArchiveDownloadLink(ctx context.Context, snap api.PersistSandboxWorkspaceResponse) (api.SandboxArchiveLink, error) {
	link, err := m.client.CreateSandboxArchiveLink(ctx, snap.SnapshotID)
	if err != nil {
		return link, err
	}
	if _, err = api.ValidateSandboxArchiveLink(link); err != nil || link.SnapshotID != snap.SnapshotID || link.Bytes != snap.Bytes || link.SHA256 != snap.SHA256 {
		return link, invalid("invalid_response", "the download did not match the snapshot receipt")
	}
	return link, nil
}
