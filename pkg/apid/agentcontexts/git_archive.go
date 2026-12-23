package agentcontexts

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

// errArchiveSize is a repository that unpacks past the plan's limit.
var errArchiveSize = &syncError{codeGitTooLarge, "the repository unpacks to more than the plan allows"}

// readRepositoryArchive unpacks what a package needs from a GitHub archive
// below dir into scratch, and reads it. scratch is an os.Root, so neither a
// file name nor a link in the archive reaches outside it.
func readRepositoryArchive(archive io.ReadSeeker, name, dir, scratch string, max int64) (agentcontext.Bundle, string, error) {
	isPackage := false
	err := walkArchive(archive, dir, max, func(p string, h *tar.Header, _ io.Reader) error {
		isPackage = isPackage || p == agentcontext.ManifestPath && h.Typeflag == tar.TypeReg
		return nil
	})
	if err != nil {
		return agentcontext.Bundle{}, "", err
	}
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return agentcontext.Bundle{}, "", fmt.Errorf("agent context sync: scratch: %w", err)
	}
	root, err := os.OpenRoot(scratch)
	if err != nil {
		return agentcontext.Bundle{}, "", fmt.Errorf("agent context sync: scratch: %w", err)
	}
	defer func() { _ = root.Close() }()
	x := &extractor{root: root, isPackage: isPackage}
	if err := walkArchive(archive, dir, max, x.take); err != nil {
		return agentcontext.Bundle{}, "", err
	}
	return agentcontext.ReadTree(name, root.FS())
}

// walkArchive visits the files and links of a GitHub archive below dir, by
// their path there. GitHub puts everything in one top-level directory.
func walkArchive(archive io.ReadSeeker, dir string, max int64, visit func(p string, h *tar.Header, r io.Reader) error) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("agent context sync: rewind archive: %w", err)
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("agent context sync: archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	limited := &io.LimitedReader{R: gz, N: max}
	tr := tar.NewReader(limited)
	for {
		h, err := tr.Next()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil && limited.N <= 0:
			return errArchiveSize
		case err != nil:
			return fmt.Errorf("agent context sync: archive: %w", err)
		case h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink:
			continue
		}
		_, p, _ := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		p, ok := agentcontext.TreePath(dir, p)
		if !ok || !filepath.IsLocal(p) {
			continue
		}
		if err := visit(p, h, tr); err != nil {
			if limited.N <= 0 {
				return errArchiveSize
			}
			return err
		}
	}
}

// extractor writes the files a package or an import may read.
type extractor struct {
	root      *os.Root
	isPackage bool
	files     int
	bytes     int64
}

func (x *extractor) take(p string, h *tar.Header, r io.Reader) error {
	maxFiles, maxBytes := api.AgentContextGitImportFilesMax, int64(api.AgentContextGitImportBytesMax)
	if x.isPackage {
		if hiddenPath(p) {
			return nil
		}
		// ReadTree names the file that is one too many.
		maxFiles, maxBytes = api.AgentContextFilesMax+2, api.AgentContextVersionBytesMax+api.AgentContextVersionBytesMax/2
	} else if !agentcontext.ImportCandidate(p) || h.Size > api.AgentContextGitImportFileMaxBytes {
		return nil
	}
	if x.files++; x.files > maxFiles {
		return agentcontext.NewProblem("agent_context_too_large", p, "the repository holds more than %d files to read", maxFiles)
	}
	if x.bytes += h.Size; x.bytes > maxBytes {
		return agentcontext.NewProblem("agent_context_too_large", p, "the files to read exceed %d bytes", maxBytes)
	}
	name := filepath.FromSlash(p)
	if err := x.root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return fmt.Errorf("agent context sync: unpack %s: %w", p, err)
	}
	if h.Typeflag == tar.TypeSymlink {
		// AGENTS.md is often a link to CLAUDE.md. The root refuses to
		// follow one that leads out of it.
		if err := x.root.Symlink(filepath.FromSlash(h.Linkname), name); err != nil {
			return fmt.Errorf("agent context sync: link %s: %w", p, err)
		}
		return nil
	}
	f, err := x.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("agent context sync: unpack %s: %w", p, err)
	}
	_, err = io.Copy(f, r)
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("agent context sync: unpack %s: %w", p, err)
	}
	return nil
}

func hiddenPath(p string) bool {
	for ; p != "."; p = path.Dir(p) {
		if strings.HasPrefix(path.Base(p), ".") {
			return true
		}
	}
	return false
}
