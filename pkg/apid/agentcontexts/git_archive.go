package agentcontexts

import (
	"archive/tar"
	"compress/gzip"
	"context"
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
//
// An import is read again until it names no file that was not looked for:
// what an instruction file imports, or links to, is only known once it is
// unpacked.
func readRepositoryArchive(ctx context.Context, archive io.ReadSeeker, name, dir, scratch string, max int64) (agentcontext.Tree, error) {
	isPackage := false
	err := walkArchive(ctx, archive, dir, max, func(p string, h *tar.Header, _ io.Reader) error {
		isPackage = isPackage || p == agentcontext.ManifestPath && h.Typeflag == tar.TypeReg
		return nil
	})
	if err != nil {
		return agentcontext.Tree{}, err
	}
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: scratch: %w", err)
	}
	root, err := os.OpenRoot(scratch)
	if err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: scratch: %w", err)
	}
	defer func() { _ = root.Close() }()
	x := &extractor{root: root, isPackage: isPackage, looked: map[string]bool{}, want: map[string]bool{}}
	for pass := 1; ; pass++ {
		if err := walkArchive(ctx, archive, dir, max, x.take); err != nil {
			return agentcontext.Tree{}, err
		}
		tree, err := agentcontext.ReadTree(name, root.FS())
		if !x.lookFor(append(tree.Reads, x.links...)) || pass == importPassesMax {
			tree.Reads = x.reads
			return tree, err
		}
	}
}

// importPassesMax is how often an archive is read: once for the instruction
// files, then for each level of what they import or link to.
const importPassesMax = 12

// walkArchive visits the files and links of a GitHub archive below dir, by
// their path there. GitHub puts everything in one top-level directory.
func walkArchive(ctx context.Context, archive io.ReadSeeker, dir string, max int64, visit func(p string, h *tar.Header, r io.Reader) error) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("agent context sync: rewind archive: %w", err)
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("agent context sync: archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	// One byte more than allowed, so that N reaches 0 only past the limit.
	limited := &io.LimitedReader{R: gz, N: max + 1}
	tr := tar.NewReader(limited)
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("agent context sync: archive: %w", err)
		}
		h, err := tr.Next()
		switch {
		case err != nil && limited.N <= 0:
			// The limit can fall between two files, which reads as the end.
			return errArchiveSize
		case errors.Is(err, io.EOF):
			return nil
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

	// An import's first pass takes the files found by their path, each later
	// one those in want. links are where the links taken so far lead, reads
	// every path looked for.
	later  bool
	want   map[string]bool
	looked map[string]bool
	links  []string
	reads  []string
}

// lookFor makes paths the files of the next pass and reports whether any of
// them is new.
func (x *extractor) lookFor(paths []string) bool {
	x.later, x.links = true, nil
	clear(x.want)
	for _, p := range paths {
		if !x.looked[p] {
			x.looked[p], x.want[p] = true, true
			x.reads = append(x.reads, p)
		}
	}
	return len(x.want) > 0
}

// wanted reports whether this pass of an import takes p.
func (x *extractor) wanted(p string) bool {
	if x.later {
		// The first pass took it already.
		return x.want[p] && !agentcontext.ImportCandidate(p)
	}
	return agentcontext.ImportCandidate(p)
}

func (x *extractor) take(p string, h *tar.Header, r io.Reader) error {
	maxFiles, maxBytes := api.AgentContextGitImportFilesMax, int64(api.AgentContextGitImportBytesMax)
	if x.isPackage {
		if hiddenPath(p) {
			return nil
		}
		// ReadTree names the file that is one too many.
		maxFiles, maxBytes = api.AgentContextFilesMax+2, api.AgentContextVersionBytesMax+api.AgentContextVersionBytesMax/2
	} else if !x.wanted(p) || h.Size > api.AgentContextGitImportFileMaxBytes {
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
		target := path.Join(path.Dir(p), h.Linkname) //nolint:gosec // G305: a name to look for in the archive, never opened.
		if !path.IsAbs(h.Linkname) && filepath.IsLocal(target) {
			x.links = append(x.links, target)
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
