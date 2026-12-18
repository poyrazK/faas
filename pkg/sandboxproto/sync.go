package sandboxproto

// Workspace sync (ADR-20261218140941): file_manifest lists a workspace
// directory's files with their content hashes, skipping what the client's
// ignore patterns name; file_apply takes a push's changes as one stream and
// applies them only if nothing the push replaces changed since.

import (
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// OpFileManifest streams Path's manifest as data frames: one JSON
	// wsync.Entry per line, sorted by path. Ignore holds the client's
	// patterns; MaxEntries bounds the files. The result is a
	// ManifestResult.
	OpFileManifest = "file_manifest"
	// OpFileApply reads an apply stream (wsync.WriteStream) as the upload
	// and changes Path to match, within MaxBytes uploaded and MaxEntries
	// changes. The result is a wsync.ApplyResult; conflicts are a result
	// with Applied false, not an error.
	OpFileApply = "file_apply"
)

// ManifestResult ends a file_manifest.
type ManifestResult struct {
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
}

func (r Request) validateManifest() error {
	if err := firstError(validPath("path", r.Path), positiveInt("max_entries", r.MaxEntries, MaxArchiveEntries)); err != nil {
		return err
	}
	_, err := wsync.NewMatcher(r.Ignore)
	return err
}
