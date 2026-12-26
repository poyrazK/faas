package imaged

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// nextStandaloneEntry reports whether a filtered /app entry belongs in a
// Next.js standalone app layer (ADR-20261124160000): the standalone tree and
// the directories above it.
func nextStandaloneEntry(name string) bool {
	prefix := sharedruntime.NextStandalonePrefix
	return name == "app" || name == "app/.next" || name == prefix || strings.HasPrefix(name, prefix+"/")
}

// selectNextStandalone re-reads layers that filterAppLayers wrote and keeps
// only the standalone tree, which must hold the server. On an error the
// input layers are left where they were read to and the caller rewinds
// them.
func selectNextStandalone(layers []io.Reader) ([]io.Reader, func(), error) {
	return selectAppTree(layers, nextStandaloneEntry, sharedruntime.NextStandaloneServer)
}

// selectAppTree re-reads layers that filterAppLayers wrote and keeps only
// the entries keep accepts, which must include the regular file server. On
// an error the input layers are left where they were read to and the caller
// rewinds them.
func selectAppTree(layers []io.Reader, keep func(string) bool, server string) ([]io.Reader, func(), error) {
	return selectAppEntries(layers, func(hdr *tar.Header) bool { return keep(pathpkg.Clean(hdr.Name)) }, server)
}

// selectAppEntries is selectAppTree with keep deciding on the whole header.
// An empty server requires no file.
func selectAppEntries(layers []io.Reader, keep func(*tar.Header) bool, server string) ([]io.Reader, func(), error) {
	tmpDir, err := os.MkdirTemp("", "faas-app-tree-")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create standalone layer tempdir: %w", err)
	}
	var files []*os.File
	cleanup := func() {
		for _, file := range files {
			_ = file.Close()
		}
		_ = os.RemoveAll(tmpDir)
	}
	fail := func(err error) ([]io.Reader, func(), error) {
		cleanup()
		return nil, func() {}, err
	}
	sawServer := false
	for i, layer := range layers {
		out, err := os.Create(filepath.Join(tmpDir, fmt.Sprintf("layer-%03d.tar.zst", i)))
		if err != nil {
			return fail(fmt.Errorf("create standalone layer %d: %w", i, err))
		}
		files = append(files, out)
		entries, sawThis, err := copyLayerEntries(layer, out, keep, server)
		if err != nil {
			return fail(fmt.Errorf("standalone layer %d: %w", i, err))
		}
		sawServer = sawServer || sawThis
		if entries == 0 {
			files = files[:len(files)-1]
			_ = out.Close()
			_ = os.Remove(out.Name())
			continue
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return fail(fmt.Errorf("rewind standalone layer %d: %w", i, err))
		}
	}
	if server != "" && !sawServer {
		return fail(fmt.Errorf("no %s in the app layer", server))
	}
	readers := make([]io.Reader, len(files))
	for i, file := range files {
		readers[i] = file
	}
	return readers, cleanup, nil
}

// copyLayerEntries copies one layer's entries that keep accepts to out, and
// reports whether it copied the regular file server. A kept hardlink must
// point at a kept entry.
func copyLayerEntries(layer io.Reader, out io.Writer, keep func(*tar.Header) bool, server string) (int, bool, error) {
	zr, err := rootfs.OpenCompressedLayer(layer)
	if err != nil {
		return 0, false, fmt.Errorf("open layer: %w", err)
	}
	defer func() { _ = zr.Close() }()
	zw, err := rootfs.NewLayerWriter(out)
	if err != nil {
		return 0, false, fmt.Errorf("compress layer: %w", err)
	}
	tw := tar.NewWriter(zw)
	tr := tar.NewReader(zr)
	entries, sawServer := 0, false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return 0, false, fmt.Errorf("read layer: %w", err)
		}
		name := pathpkg.Clean(hdr.Name)
		if !keep(hdr) {
			continue
		}
		if hdr.Typeflag == tar.TypeLink && !keep(&tar.Header{Name: hdr.Linkname, Typeflag: tar.TypeReg}) {
			_ = tw.Close()
			_ = zw.Close()
			return 0, false, fmt.Errorf("hardlink %q points at a dropped entry", hdr.Linkname)
		}
		sawServer = sawServer || (name == server && hdr.Typeflag == tar.TypeReg)
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return 0, false, fmt.Errorf("write %s header: %w", name, err)
		}
		if _, err := io.CopyN(tw, tr, hdr.Size); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return 0, false, fmt.Errorf("write %s: %w", name, err)
		}
		entries++
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return 0, false, fmt.Errorf("close layer: %w", err)
	}
	return entries, sawServer, nil
}

// rewindLayers seeks filtered layer files back to their start.
func rewindLayers[L io.Reader](layers []L) error {
	for i, layer := range layers {
		seeker, ok := any(layer).(io.Seeker)
		if !ok {
			return fmt.Errorf("layer %d cannot be re-read", i)
		}
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("rewind layer %d: %w", i, err)
		}
	}
	return nil
}
