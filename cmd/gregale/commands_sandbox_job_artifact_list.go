package main

import (
	"context"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func listSandboxJobArtifactFiles(ctx context.Context, client *Client, link api.SandboxArchiveLink, jobID string, offset, limit int) int {
	var page workspacearchive.FilePage
	err := readCLISandboxArchive(ctx, client, link, func(r io.Reader) error {
		var err error
		page, err = workspacearchive.ListFiles(r, offset, limit, sandboxTransferMaxBytes(), api.SandboxArchiveEntriesMax)
		return err
	})
	if err != nil {
		return printErr("Could not list the sandbox job artifact", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			JobID string `json:"job_id"`
			workspacearchive.FilePage
		}{JobID: jobID, FilePage: page}))
	}
	if len(page.Files) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No files on this page.")
	}
	for _, file := range page.Files {
		_, _ = fmt.Fprintf(osStdout, "%d\t%q\n", file.SizeBytes, file.Path)
	}
	if page.NextOffset != 0 {
		_, _ = fmt.Fprintf(osStderr, "Next page. Run gregale sandbox job artifact get %s --list --offset %d --limit %d.\n", jobID, page.NextOffset, limit)
	}
	return 0
}
