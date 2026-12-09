package apidserver

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// narrowTarGz writes the entries of the .tar.gz at sourcePath that lie under
// root (a cleaned, slash-separated relative directory) to dst, with root as
// the archive root. It streams the archive: nothing is extracted to disk and
// no file is held in memory. Symlinks are kept as they are, as the build
// would have seen them in the repository; a hard link to a file outside root
// is dropped, since its target is not in the archive. hasDockerfile reports
// whether root/dockerfile is a regular file of the archive. Each non-empty
// contexts[i] directory is copied under api.DockerfileBuildContextsDir/<i>
// (ADR-20261209090000). dst is written through a temporary file and renamed
// into place only on success.
func narrowTarGz(sourcePath, root, dockerfile string, contexts []string, dst string) (hasDockerfile bool, err error) {
	//nolint:forbidigo // sourcePath passed the staging-root allowlist.
	src, err := os.Open(sourcePath)
	if err != nil {
		return false, fmt.Errorf("open staged source: %w", err)
	}
	defer func() { _ = src.Close() }()
	gz, err := gzip.NewReader(src)
	if err != nil {
		return false, fmt.Errorf("read staged source: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return false, fmt.Errorf("create build context archive: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	zw := gzip.NewWriter(out)
	tw := tar.NewWriter(zw)
	hasDockerfile, copyErr := copyTarUnder(tar.NewReader(gz), tw, root, dockerfile, contexts)
	for _, closeErr := range []error{tw.Close(), zw.Close(), out.Close()} {
		if copyErr == nil {
			copyErr = closeErr
		}
	}
	if copyErr != nil {
		return false, copyErr
	}
	if err = os.Rename(tmp, filepath.Clean(dst)); err != nil {
		return false, fmt.Errorf("spool build context archive: %w", err)
	}
	return hasDockerfile, nil
}

func copyTarUnder(tr *tar.Reader, tw *tar.Writer, root, dockerfile string, contexts []string) (hasDockerfile bool, err error) {
	trees := []stagedContextTree{{root: root}}
	for i, dir := range contexts {
		if dir == "" {
			continue
		}
		prefix := path.Join(api.DockerfileBuildContextsDir, strconv.Itoa(i))
		trees = append(trees, stagedContextTree{root: dir, prefix: prefix})
		// The context's directories, so it exists even when empty.
		for _, d := range []string{path.Dir(prefix), prefix} {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d + "/", Mode: 0o755}); err != nil {
				return false, fmt.Errorf("write build context archive: %w", err)
			}
		}
	}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return hasDockerfile, nil
		}
		if err != nil {
			return false, fmt.Errorf("read staged source: %w", err)
		}
		headers := stagedHeaders(h, trees)
		if len(headers) == 0 {
			continue
		}
		if h.Typeflag == tar.TypeReg && headerInRoot(h, root) && headers[0].Name == dockerfile {
			hasDockerfile = true
		}
		if err := writeStagedEntry(tw, tr, h, headers); err != nil {
			return false, err
		}
	}
}

// stagedContextTree is one directory narrowTarGz keeps: root's entries,
// renamed under prefix ("" for the build context itself).
type stagedContextTree struct {
	root, prefix string
}

func headerInRoot(h *tar.Header, root string) bool {
	_, ok := underRoot(h.Name, root)
	return ok
}

// stagedHeaders returns the entry's header for each tree it lies under, the
// build context's first. A hard link whose target is outside the tree is
// dropped there.
func stagedHeaders(h *tar.Header, trees []stagedContextTree) []*tar.Header {
	var headers []*tar.Header
	for _, tree := range trees {
		name, ok := underRoot(h.Name, tree.root)
		if !ok {
			continue
		}
		out := *h
		if h.Typeflag == tar.TypeLink {
			target, inside := underRoot(h.Linkname, tree.root)
			if !inside {
				continue
			}
			out.Linkname = path.Join(tree.prefix, target)
		}
		out.Name = path.Join(tree.prefix, name)
		if h.Typeflag == tar.TypeDir {
			out.Name += "/"
		}
		headers = append(headers, &out)
	}
	return headers
}

// writeStagedEntry writes one source entry under each of its names. A file
// under more than one tree (a context inside the build context) is spooled
// once so its body can be written again.
func writeStagedEntry(tw *tar.Writer, tr *tar.Reader, h *tar.Header, headers []*tar.Header) error {
	var body io.ReadSeeker
	if h.Typeflag == tar.TypeReg && len(headers) > 1 {
		spool, err := os.CreateTemp("", "build-context-*")
		if err != nil {
			return fmt.Errorf("spool build context entry: %w", err)
		}
		defer func() { _ = spool.Close(); _ = os.Remove(spool.Name()) }()
		//nolint:gosec // G110: the staged archive's size was checked against the plan's limit.
		if _, err := io.Copy(spool, tr); err != nil {
			return fmt.Errorf("spool build context entry: %w", err)
		}
		body = spool
	}
	for _, header := range headers {
		if err := tw.WriteHeader(header); err != nil {
			return fmt.Errorf("write build context archive: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		var src io.Reader = tr
		if body != nil {
			if _, err := body.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("spool build context entry: %w", err)
			}
			src = body
		}
		//nolint:gosec // G110: the staged archive's size was checked against the plan's limit.
		if _, err := io.Copy(tw, src); err != nil {
			return fmt.Errorf("write build context archive: %w", err)
		}
	}
	return nil
}

// underRoot maps an archive entry name to its name relative to root, and
// reports whether it lies strictly under root.
func underRoot(name, root string) (string, bool) {
	clean := path.Clean(strings.TrimPrefix(name, "/"))
	rel, ok := strings.CutPrefix(clean, root+"/")
	if root == "." {
		// A context of the whole source (ADR-20261209090000).
		rel, ok = clean, true
	}
	if !ok || rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}
