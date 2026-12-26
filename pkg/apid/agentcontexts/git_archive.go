package agentcontexts

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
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
		if p != agentcontext.ManifestPath {
			return nil
		}
		if h.Typeflag == tar.TypeSymlink {
			// Followed, it would make a package of the few files an import reads.
			return agentcontext.NewProblem("agent_context_invalid_path", p, "%s is a link; it must be a regular file", p)
		}
		isPackage = true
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
	x := &extractor{root: root, isPackage: isPackage, looked: map[string]bool{}, want: map[string]bool{}, parents: map[string]bool{}, links: map[string]string{}, executable: map[string]bool{}}
	for pass := 1; ; pass++ {
		if err := walkArchive(ctx, archive, dir, max, x.take); err != nil {
			return agentcontext.Tree{}, err
		}
		tree, err := agentcontext.ReadTree(name, root.FS())
		x.locate(tree.Sources)
		if isPackage {
			return tree, err
		}
		if !x.lookFor(tree.Reads) || pass == importPassesMax {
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
	// one those in want, and the links among their parent directories. links
	// are the links taken so far and where they lead ("" is out of the tree),
	// fresh those of the last pass, reads every path looked for.
	later   bool
	want    map[string]bool
	parents map[string]bool
	looked  map[string]bool
	links   map[string]string
	fresh   []string
	reads   []string

	executable map[string]bool
}

// locate follows the links to each source file and notes which can be run.
// One that leads out of the tree is dropped.
func (x *extractor) locate(sources map[string]agentcontext.SourceFile) {
	for name, src := range sources {
		p, ok := x.follow(src.Path)
		if !ok {
			delete(sources, name)
			continue
		}
		at := agentcontext.SourceFile{Path: p, Executable: x.executable[p]}
		seen := map[string]bool{p: true}
		for _, c := range src.Copies {
			// Most copies are links to the file itself.
			if p, ok := x.follow(c.Path); ok && !seen[p] {
				seen[p] = true
				at.Copies = append(at.Copies, agentcontext.SourceFile{Path: p, Executable: x.executable[p]})
			}
		}
		sources[name] = at
	}
}

// follow is the file p names once no part of its path is a link.
func (x *extractor) follow(p string) (string, bool) {
	for range extractorLinksMax {
		next := ""
		for at := p; at != "."; at = path.Dir(at) {
			if target, ok := x.links[at]; ok {
				if target == "" {
					return "", false
				}
				next = path.Join(target, strings.TrimPrefix(p, at))
				break
			}
		}
		if next == "" {
			return p, true
		}
		p = next
	}
	return "", false
}

// These end links that lead into
// themselves: a -> a/b makes ever longer paths.
const (
	extractorLooksMax = 2 * api.AgentContextImportRefsMax
	extractorPathMax  = 1024
	extractorLinksMax = 40
)

// lookFor makes paths, and where links lead them, the files of the next pass
// and reports whether any of them is new.
func (x *extractor) lookFor(paths []string) bool {
	x.later = true
	clear(x.want)
	clear(x.parents)
	todo := slices.Clone(paths)
	for _, link := range x.fresh {
		todo = append(todo, x.links[link])
		for _, p := range x.reads {
			if rest, ok := strings.CutPrefix(p, link+"/"); ok {
				todo = append(todo, path.Join(x.links[link], rest))
			}
		}
	}
	x.fresh = nil
	for len(todo) > 0 && len(x.looked) < extractorLooksMax {
		p := todo[0]
		todo = todo[1:]
		if x.looked[p] || len(p) > extractorPathMax {
			continue
		}
		x.looked[p], x.want[p] = true, true
		x.reads = append(x.reads, p)
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if target, ok := x.links[dir]; ok && target == "" {
				break // Nothing behind it is in the tree.
			} else if ok {
				todo = append(todo, path.Join(target, strings.TrimPrefix(p, dir+"/")))
			} else {
				x.parents[dir] = true
			}
		}
	}
	return len(x.want) > 0
}

// wanted reports whether this pass of an import takes p.
func (x *extractor) wanted(p string, link bool) bool {
	if x.later {
		// The first pass took a candidate already.
		_, taken := x.links[p]
		return !taken && !agentcontext.ImportCandidate(p) && (x.want[p] || link && x.parents[p])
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
	} else {
		if !x.wanted(p, h.Typeflag == tar.TypeSymlink) || h.Size > api.AgentContextVersionBytesMax {
			return nil
		}
		// An import leaves out what is not text; a skill's images must not
		// use up its limit.
		head := bufio.NewReaderSize(r, 8<<10)
		if start, _ := head.Peek(8 << 10); bytes.IndexByte(start, 0) >= 0 {
			return nil
		}
		r = head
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
		if path.IsAbs(h.Linkname) || !filepath.IsLocal(target) {
			target = ""
		} else {
			x.fresh = append(x.fresh, p)
		}
		x.links[p] = target
		if !x.looked[p] && !agentcontext.ImportCandidate(p) {
			// A changed link changes what is behind it.
			x.looked[p] = true
			x.reads = append(x.reads, p)
		}
		return nil
	}
	x.executable[p] = h.Mode&0o111 != 0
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
