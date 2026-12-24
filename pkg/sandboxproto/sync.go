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
	// OpFileFetch reads newline-separated paths, relative to Path, as the
	// upload and streams their current contents back as data frames: an
	// apply stream without bases (wsync.WriteFetchStream), within
	// MaxBytes of files and MaxEntries paths. The result is a
	// FetchResult.
	OpFileFetch = "file_fetch"
)

// Chunked transfer (ADR-20261218140941 slice 3). A file of
// wsync.ChunkThreshold bytes or more travels as content-defined chunks; the
// guest keeps chunks it received in a store at the workspace root
// (wsync.ChunkStoreDir), so an interrupted transfer resumes.
const (
	// OpChunksMissing reads a ChunksMissingRequest (JSON) as the upload:
	// chunk hashes, and Sources, files under Path whose chunks the guest
	// indexes first (the versions a push replaces). The result is a
	// ChunksMissingResult: the hashes neither its store nor its index has.
	OpChunksMissing = "chunks_missing"
	// OpChunksPut reads chunks (wsync.WriteChunks) as the upload and keeps
	// them in the store, within MaxBytes in the store. The result is a
	// ChunksPutResult.
	OpChunksPut = "chunks_put"
	// OpChunksGet reads newline-separated chunk hashes as the upload and
	// streams those chunks (wsync.WriteChunks) as data frames, from the
	// store or from files a chunked file_fetch indexed.
	OpChunksGet = "chunks_get"
)

// CodeMissingChunks: a chunked file_apply named chunks the guest cannot
// find; the client sends them (chunks_put) and applies again.
const CodeMissingChunks = "missing_chunks"

// Limits of one chunk call.
const (
	MaxChunkHashes  = 20_000
	MaxChunkSources = 10_000
	MaxChunksPerPut = 4096
)

// ChunksMissingRequest is chunks_missing's upload.
type ChunksMissingRequest struct {
	Hashes  []string `json:"hashes"`
	Sources []string `json:"sources,omitempty"`
}

// ChunksMissingResult answers chunks_missing.
type ChunksMissingResult struct {
	Missing []string `json:"missing"`
}

// ChunksPutResult answers chunks_put.
type ChunksPutResult struct {
	Stored int   `json:"stored"`
	Bytes  int64 `json:"bytes"`
}

// MaxFetchListBytes bounds a file_fetch's uploaded path list.
const MaxFetchListBytes = 64 << 20

// FetchResult ends a file_fetch.
type FetchResult struct {
	Entries int `json:"entries"`
}

// ManifestResult ends a file_manifest.
type ManifestResult struct {
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
	// Dirs says the manifest lists directories, as asked, and that
	// file_apply takes wsync.OpMakeDir and OpRemoveDir.
	Dirs bool `json:"dirs,omitempty"`
}

func (r Request) validateManifest() error {
	if err := firstError(validPath("path", r.Path), positiveInt("max_entries", r.MaxEntries, MaxArchiveEntries)); err != nil {
		return err
	}
	_, err := wsync.NewMatcher(r.Ignore)
	return err
}
