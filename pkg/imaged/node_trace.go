package imaged

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// Node dependency trace (ADR-20261130205742): the builder lists the
// node_modules files a Node app's start and release commands load, and
// imaged keeps only those when the list covers the commands the deployment
// runs. Everything outside node_modules ships as built.

// nodeTraceFor parses a build's list and reports whether it covers
// commands. An absent, unreadable or other list does not apply.
func nodeTraceFor(list []byte, commands []string) (sharedruntime.NodeTrace, bool) {
	if len(list) == 0 {
		return sharedruntime.NodeTrace{}, false
	}
	trace, err := sharedruntime.ParseNodeTrace(list)
	if err != nil || !trace.Covers(commands) {
		return sharedruntime.NodeTrace{}, false
	}
	return trace, true
}

// nodeTraceCommandsIn returns the commands a list says it traced, for a log
// line that explains why it did not apply.
func nodeTraceCommandsIn(list []byte) []string {
	trace, err := sharedruntime.ParseNodeTrace(list)
	if err != nil {
		return nil
	}
	return trace.Commands
}

// nodeTraceEntry returns whether a layer entry stays: what the list keeps,
// and inside node_modules also every symlink (pnpm's package links, which
// cost nothing) and every whiteout (it only removes what a lower layer
// added).
func nodeTraceEntry(trace sharedruntime.NodeTrace) func(*tar.Header) bool {
	keep := trace.Keeper()
	return func(hdr *tar.Header) bool {
		name := pathpkg.Clean(hdr.Name)
		if keep(name) {
			return true
		}
		if !strings.HasPrefix(name, "app/node_modules/") {
			return false
		}
		return hdr.Typeflag == tar.TypeSymlink || strings.HasPrefix(pathpkg.Base(name), ".wh.")
	}
}

// selectNodeTrace re-reads layers that filterAppLayers wrote and keeps the
// entries the list keeps. On an error the input layers are left where they
// were read to and the caller rewinds them.
func selectNodeTrace(layers []io.Reader, trace sharedruntime.NodeTrace) ([]io.Reader, func(), error) {
	return selectAppEntries(layers, nodeTraceEntry(trace), "")
}

// scanNodeTrace reads layers for the build's list and returns the last
// layer's copy of it, or nil.
func scanNodeTrace(layers []io.ReadCloser) ([]byte, error) {
	var list []byte
	for i, layer := range layers {
		zr, err := rootfs.OpenCompressedLayer(layer)
		if err != nil {
			return nil, fmt.Errorf("open layer %d: %w", i, err)
		}
		tr := tar.NewReader(zr)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = zr.Close()
				return nil, fmt.Errorf("read layer %d: %w", i, err)
			}
			name, ok := functionAppEntryName(hdr.Name)
			if !ok || name != sharedruntime.NodeTraceList || hdr.Typeflag != tar.TypeReg {
				continue
			}
			if hdr.Size > sharedruntime.NodeTraceMaxListBytes {
				list = nil
				continue
			}
			var buf bytes.Buffer
			if _, err := io.CopyN(&buf, tr, hdr.Size); err != nil {
				_ = zr.Close()
				return nil, fmt.Errorf("read dependency list in layer %d: %w", i, err)
			}
			list = buf.Bytes()
		}
		if err := zr.Close(); err != nil {
			return nil, fmt.Errorf("close layer %d: %w", i, err)
		}
	}
	return list, nil
}

// filterNodeModules copies raw artifact layers, dropping the /app/node_modules
// entries the list does not keep; everything else, the toolchain included,
// stays. It serves a release command that keeps the toolchain
// (ReasonReleasePackageManager).
func filterNodeModules(layers []io.ReadCloser, trace sharedruntime.NodeTrace) ([]io.Reader, func(), error) {
	keep := nodeTraceEntry(trace)
	tmpDir, err := os.MkdirTemp("", "faas-node-trace-")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create node trace tempdir: %w", err)
	}
	var files []*os.File
	cleanup := func() {
		for _, f := range files {
			_ = f.Close()
		}
		_ = os.RemoveAll(tmpDir)
	}
	fail := func(err error) ([]io.Reader, func(), error) {
		cleanup()
		return nil, func() {}, err
	}
	stays := func(hdr *tar.Header) bool {
		name, ok := functionAppEntryName(hdr.Name)
		if !ok || (name != "app/node_modules" && !strings.HasPrefix(name, "app/node_modules/") && name != sharedruntime.NodeTraceList) {
			return true
		}
		renamed := *hdr
		renamed.Name = name
		return keep(&renamed)
	}
	for i, layer := range layers {
		out, err := os.Create(filepath.Join(tmpDir, fmt.Sprintf("layer-%03d.tar.zst", i)))
		if err != nil {
			return fail(fmt.Errorf("create node trace layer %d: %w", i, err))
		}
		files = append(files, out)
		if _, _, err := copyLayerEntries(layer, out, stays, ""); err != nil {
			return fail(fmt.Errorf("node trace layer %d: %w", i, err))
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return fail(fmt.Errorf("rewind node trace layer %d: %w", i, err))
		}
	}
	readers := make([]io.Reader, len(files))
	for i, f := range files {
		readers[i] = f
	}
	return readers, cleanup, nil
}

// splitLog is h.log, or a discarding logger for a Handler built without one
// (unit tests of the shared-runtime split).
func (h *Handler) splitLog() *slog.Logger {
	if h.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return h.log
}

// nodeToolchainLayers keeps every layer above the runner base for a release
// command that needs the toolchain, and only the node_modules files the
// commands load when the build's list covers them (ADR-20261130205742).
// layers are those layers, unread; it reopens the artifact to copy them.
func (h *Handler) nodeToolchainLayers(ctx context.Context, archivePath string, base runnerBaseLayers, start int, layers []io.ReadCloser, commands []string) (sharedRuntimeLayers, error) {
	if traced, ok := h.toolchainNodeTrace(ctx, archivePath, base, start, layers, commands); ok {
		return traced, nil
	}
	// The scan read the layers; reopen them.
	_, all, allCleanup, err := loadLocalOCIArchiveWithProvenance(ctx, archivePath, nil, base)
	if err != nil {
		return sharedRuntimeLayers{}, fmt.Errorf("reload build artifact: %w", err)
	}
	if start > len(all) {
		allCleanup()
		return sharedRuntimeLayers{}, fmt.Errorf("runtime base layer boundary %d is outside artifact layer count %d", start, len(all))
	}
	return sharedRuntimeLayers{layers: layersAsReaders(all[start:]), cleanup: allCleanup, Reason: sharedruntime.ReasonReleasePackageManager}, nil
}

// missingNpxBin returns the first of bins that /app/node_modules/.bin does
// not hold, or "".
func missingNpxBin(bins []string, installed map[string]bool) string {
	for _, bin := range bins {
		if !installed[bin] {
			return bin
		}
	}
	return ""
}

// withNpxShim adds the npx shim (sharedruntime.NpxShim) as a last layer
// when the release command runs installed binaries through npx and the
// layer has no npm (ADR-20261130205742 amendment 1).
func withNpxShim(layers sharedRuntimeLayers, bins []string) (sharedRuntimeLayers, error) {
	if len(bins) == 0 {
		return layers, nil
	}
	shim, err := npxShimLayer()
	if err != nil {
		layers.cleanup()
		return sharedRuntimeLayers{}, err
	}
	layers.layers = append(layers.layers, bytes.NewReader(shim))
	return layers, nil
}

// npxShimLayer is a gzip tar holding NpxShim at NpxShimPath.
func npxShimLayer() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, dir := range []string{"usr/", "usr/local/", "usr/local/bin/"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o755}); err != nil {
			return nil, fmt.Errorf("npx shim layer: %w", err)
		}
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: sharedruntime.NpxShimPath, Mode: 0o755, Size: int64(len(sharedruntime.NpxShim))}); err != nil {
		return nil, fmt.Errorf("npx shim layer: %w", err)
	}
	if _, err := io.WriteString(tw, sharedruntime.NpxShim); err != nil {
		return nil, fmt.Errorf("npx shim layer: %w", err)
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return nil, fmt.Errorf("npx shim layer: %w", err)
	}
	return buf.Bytes(), nil
}

// toolchainNodeTrace applies the list to an artifact whose layers above the
// runner base all ship because the release command keeps the toolchain.
// layers are those layers, which it reads once for the list; it reopens the
// artifact at archivePath to filter them. It returns ok false, with nothing
// to clean up, when the list is absent or does not cover commands, or the
// artifact cannot be read again.
func (h *Handler) toolchainNodeTrace(ctx context.Context, archivePath string, base runnerBaseLayers, start int, layers []io.ReadCloser, commands []string) (sharedRuntimeLayers, bool) {
	list, err := scanNodeTrace(layers)
	if err != nil {
		h.splitLog().Info("imaged: dependency list unreadable; keeping every layer", "err", err)
		return sharedRuntimeLayers{}, false
	}
	trace, ok := nodeTraceFor(list, commands)
	if !ok {
		h.splitLog().Info("imaged: dependency trace not applied; keeping every layer", "list_bytes", len(list),
			"commands", commands, "traced", nodeTraceCommandsIn(list))
		return sharedRuntimeLayers{}, false
	}
	_, all, allCleanup, err := loadLocalOCIArchiveWithProvenance(ctx, archivePath, nil, base)
	if err != nil || start > len(all) {
		if err == nil {
			allCleanup()
		}
		return sharedRuntimeLayers{}, false
	}
	filtered, cleanup, err := filterNodeModules(all[start:], trace)
	allCleanup()
	if err != nil {
		h.splitLog().Info("imaged: dependency trace not applied; keeping every layer", "err", err)
		return sharedRuntimeLayers{}, false
	}
	return sharedRuntimeLayers{layers: filtered, cleanup: cleanup, Reason: sharedruntime.ReasonReleasePackageManager, NodeTrace: true}, true
}
