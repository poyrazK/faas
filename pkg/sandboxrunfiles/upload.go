// Package sandboxrunfiles uploads the files a desktop run starts with
// (ADR-20261215080439 amendment 9) as one workspace snapshot, for the CLI and
// the MCP server.
package sandboxrunfiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// Upload saves files as a workspace snapshot and returns it. The same files
// answer the snapshot of their first upload while it is kept.
func Upload(ctx context.Context, client *api.Client, files []workspacearchive.File) (api.SandboxSnapshot, error) {
	if len(files) == 0 {
		return api.SandboxSnapshot{}, errors.New("no files to upload")
	}
	staged, err := os.CreateTemp("", "gregale-run-files-*")
	if err != nil {
		return api.SandboxSnapshot{}, err
	}
	defer func() { _ = os.Remove(staged.Name()) }()
	defer func() { _ = staged.Close() }()
	sum := sha256.New()
	if err := workspacearchive.WriteFiles(io.MultiWriter(staged, sum), files); err != nil {
		return api.SandboxSnapshot{}, err
	}
	size, err := staged.Seek(0, io.SeekCurrent)
	if err != nil {
		return api.SandboxSnapshot{}, err
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	snap, found, err := client.LookupSandboxSource(ctx, size, digest)
	if err == nil && !found {
		if _, err = staged.Seek(0, io.SeekStart); err == nil {
			snap, err = client.UploadSandboxSource(ctx, staged, size, digest)
		}
	}
	if err != nil {
		return api.SandboxSnapshot{}, fmt.Errorf("upload the run's files: %w", err)
	}
	if snap.ID == "" || snap.Bytes != size || snap.SHA256 != digest {
		return api.SandboxSnapshot{}, errors.New("the uploaded files do not match what was sent")
	}
	return snap, nil
}
