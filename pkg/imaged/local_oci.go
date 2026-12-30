package imaged

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// localOCIIndex and localOCIManifest are the small parts of an OCI layout
// archive produced by builderd's BuildKit exporter. The registry path already
// has an equivalent streaming abstraction; source builds need the same shape
// without pretending a host-local tarball is a registry reference.
type localOCIIndex struct {
	SchemaVersion int              `json:"schemaVersion"`
	MediaType     string           `json:"mediaType"`
	Manifests     []oci.Descriptor `json:"manifests"`
}

// Scale is the largest public plan and permits a 2 GiB app layer. Keep the
// filter bounded to that same ceiling before rootfs assembly applies the
// account-specific, usually smaller limit.
const maxFunctionAppUncompressedBytes int64 = 2 << 30

// loadLocalOCIArchive verifies a builderd-produced OCI content chain before
// exposing its compressed (gzip or zstd) layers or config. The returned
// readers are ordered bottom-to-top and remain valid until cleanup is called.
func loadLocalOCIArchive(archivePath string) (oci.Config, []io.ReadCloser, func(), error) {
	return loadLocalOCIArchiveContext(context.Background(), archivePath)
}

type localOCIProvenance struct {
	Evidence *imagechain.Evidence
	Image    imagechain.Image
	Digest   string
	Streams  []*imagechain.LayerStream
}

func loadLocalOCIArchiveContext(ctx context.Context, archivePath string) (oci.Config, []io.ReadCloser, func(), error) {
	return loadLocalOCIArchiveWithProvenance(ctx, archivePath, nil, runnerBaseLayers{})
}

// loadLocalOCIArchiveWithProvenance extracts and verifies the archive's
// layers. Layers that are base's own blobs are checked by digest alone
// (verifyLocalOCIDiffIDs); a zero base verifies every layer in full.
func loadLocalOCIArchiveWithProvenance(ctx context.Context, archivePath string, proof *localOCIProvenance, base runnerBaseLayers) (oci.Config, []io.ReadCloser, func(), error) {
	archive, err := openLocalOCIArchive(archivePath)
	if err != nil {
		return oci.Config{}, nil, func() {}, err
	}
	defer func() { _ = archive.Close() }()
	tmpDir, err := os.MkdirTemp("", "faas-local-oci-")
	if err != nil {
		return oci.Config{}, nil, func() {}, fmt.Errorf("create local OCI tempdir: %w", err)
	}
	var layerFiles []*os.File
	cleanup := func() {
		for _, f := range layerFiles {
			_ = f.Close()
		}
		_ = os.RemoveAll(tmpDir)
	}
	fail := func(err error) (oci.Config, []io.ReadCloser, func(), error) {
		cleanup()
		return oci.Config{}, nil, func() {}, err
	}

	manifest, err := readVerifiedLocalOCIManifest(ctx, archive)
	if err != nil {
		return fail(err)
	}
	for i := range manifest.Layers {
		f, err := os.Create(filepath.Join(tmpDir, fmt.Sprintf("layer-%03d.blob", i)))
		if err != nil {
			return fail(fmt.Errorf("create OCI layer %d: %w", i, err))
		}
		layerFiles = append(layerFiles, f)
	}

	configBytes, err := extractVerifiedLocalOCIBlobs(ctx, archive, manifest.Manifest, layerFiles)
	if err != nil {
		return fail(err)
	}
	config, err := oci.ParseConfig(bytes.NewReader(configBytes))
	if err != nil {
		return fail(fmt.Errorf("parse OCI config: %w", err))
	}
	if len(manifest.Layers) != len(config.DiffIDs) {
		return fail(fmt.Errorf("OCI layer count mismatch: manifest=%d config=%d", len(manifest.Layers), len(config.DiffIDs)))
	}
	if err := verifyLocalOCIDiffIDs(ctx, manifest.Layers, layerFiles, config.DiffIDs, base, api.LocalOCIMaxUncompressedLayerBytes); err != nil {
		return fail(err)
	}
	for i, f := range layerFiles {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fail(fmt.Errorf("rewind OCI layer %d: %w", i, err))
		}
	}
	readers := make([]io.ReadCloser, len(layerFiles))
	for i, f := range layerFiles {
		readers[i] = f
		if proof != nil {
			d := manifest.Layers[i]
			stream, err := imagechain.NewLayerStream(ctx, f, imagechain.Descriptor{MediaType: d.MediaType, Digest: d.Digest, Size: d.Size}, config.DiffIDs[i], i)
			if err != nil {
				return fail(err)
			}
			readers[i] = stream
			proof.Streams = append(proof.Streams, stream)
		}
	}
	if proof != nil {
		proof.Digest = manifest.digest
		proof.Evidence = &imagechain.Evidence{SourceManifest: bytes.Clone(manifest.raw), Config: bytes.Clone(configBytes)}
		proof.Image, err = imagechain.Validate(proof.Evidence, proof.Digest, proof.Digest)
		if err != nil {
			return fail(err)
		}
	}
	return config, readers, cleanup, nil
}

// localOCIAppLayer produces a source deployment's app layer from its built
// OCI image. An unsigned build whose layer inputs match an earlier layer of
// the account republishes that layer (ADR-20261112170911) without reading
// the image's layers. Otherwise the layers are extracted and verified, split
// at the shared runner base when runtime names one, and built.
func (h *Handler) localOCIAppLayer(ctx context.Context, app state.App, dep state.Deployment, acct state.Account, source *sourceBuildRootfsBinding, runtime string, upstream *upstreamMatch, manifest api.AppManifest, in rootfs.BuildInput) (rootfs.BuildResult, error) {
	var base runnerBaseLayers
	if runtime != "" {
		var err error
		if base, err = h.sharedRuntimeBaseLayers(ctx, runtime, dep); err != nil {
			return rootfs.BuildResult{}, fmt.Errorf("imaged: shared runtime app layer: %w", err)
		}
	}
	baseDiffIDs := base.DiffIDs
	release := sharedRuntimeSplit{
		keepsToolchain: runtime != "" && sharedruntime.ReleaseNeedsPackageManager(runtime, dep.ReleaseCommand, dep.ReleaseCommandShell),
		keepsApp:       runtime != "" && len(dep.ReleaseCommand) > 0,
		plan:           in.Plan,
		releaseCommand: sharedruntime.CommandLine(dep.ReleaseCommand),
	}
	if release.keepsToolchain && !sharedruntime.PythonRuntime(runtime) {
		// ADR-20261130205742 amendment 1: `npx <bin>` runs the app's own
		// binary through the npx shim; the toolchain stays only when a bin
		// is not installed.
		if bins, ok := sharedruntime.ReleaseNpxBins(dep.ReleaseCommand); ok {
			release.keepsToolchain, release.npxBins = false, bins
		}
	}
	if info, err := os.Stat(h.guestInitPath); err == nil {
		release.guestInitBytes = info.Size()
	} else {
		// Count a typical guest-init rather than none, so the estimate
		// does not call a too-large /app one that fits.
		release.guestInitBytes = sharedruntime.NextInitBytesDefault
		if h.log != nil {
			h.log.Warn("imaged: guest-init size for the app layer estimate", "err", err)
		}
	}
	keyRuntime, keyBase := runtime, baseDiffIDs
	if upstream != nil {
		// A layer over an upstream base is its own reuse entry: keyed by the
		// base it was split over, so it never stands in for the full rootfs
		// or a layer over another base.
		keyRuntime, keyBase = upstream.Runtime, upstream.Entry.DiffIDs
	}
	inputs := appLayerInputs(app, acct, dep.ImageDigest, keyRuntime, keyBase, manifest, release)
	keys := layerKeys{resume: h.layerResumeKey(app, inputs, in.StorageKey)}
	if source == nil {
		keys.reuse = h.layerReuseKeyFor(app, inputs)
	}
	in.Manifest = manifest
	var prepareErr error
	prepare := func(build *rootfs.BuildInput) (func(), error) {
		config, layers, cleanup, err := loadLocalOCIArchiveWithProvenance(ctx, dep.RootfsPath, nil, base)
		if err != nil {
			prepareErr = fmt.Errorf("imaged: load built OCI image: %w", err)
			return nil, prepareErr
		}
		markLayerPhase(ctx, "load")
		build.Layers = layersAsReaders(layers)
		if upstream != nil {
			// ADR-20261205152258 amendment 2: drive1 holds only the layers
			// above the upstream base, which boots as drive0. The match read
			// these DiffIDs from this archive's config.
			n := len(upstream.Entry.DiffIDs)
			if len(config.DiffIDs) != len(layers) || n > len(layers) || !slices.Equal(config.DiffIDs[:n], upstream.Entry.DiffIDs) {
				cleanup()
				prepareErr = fmt.Errorf("%w: built OCI image no longer starts with %s", errUpstreamSplit, upstream.Runtime)
				return nil, prepareErr
			}
			build.Layers = layersAsReaders(layers[n:])
			markLayerPhase(ctx, "split")
			return cleanup, nil
		}
		if runtime == "" {
			return cleanup, nil
		}
		shared, err := h.sharedRuntimeAppLayersAt(ctx, runtime, base, dep.RootfsPath, config, layers, &build.Manifest, app, release)
		if err != nil {
			cleanup()
			prepareErr = fmt.Errorf("imaged: shared runtime app layer: %w", err)
			return nil, prepareErr
		}
		if shared.Reason != "" {
			h.log.Info("imaged: shared runtime layer keeps the toolchain", "app", app.Slug, "runtime", runtime, "reason", shared.Reason, "outside_app", shared.OutsideApp)
		}
		markLayerPhase(ctx, "split")
		build.Layers = shared.layers
		return func() { shared.cleanup(); cleanup() }, nil
	}
	result, err := h.buildOrReuseAppLayer(ctx, keys, app, dep, in, prepare)
	switch {
	case err == nil:
		return result, nil
	case prepareErr != nil:
		return rootfs.BuildResult{}, prepareErr
	default:
		return rootfs.BuildResult{}, fmt.Errorf("imaged: build local OCI app layer: %w", err)
	}
}

type verifiedLocalOCIManifest struct {
	oci.Manifest
	digest string
	raw    []byte
}

// readVerifiedLocalOCIManifest reads an archive's single image manifest
// through its index and checks the manifest against its descriptor and the
// local OCI format limits.
func readVerifiedLocalOCIManifest(ctx context.Context, archive io.ReadSeeker) (verifiedLocalOCIManifest, error) {
	indexBytes, err := readLocalOCIEntryFrom(ctx, archive, "index.json", api.LocalOCIMaxIndexBytes)
	if err != nil {
		return verifiedLocalOCIManifest{}, fmt.Errorf("read OCI index: %w", err)
	}
	var index localOCIIndex
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return verifiedLocalOCIManifest{}, fmt.Errorf("decode OCI index: %w", err)
	}
	if len(index.Manifests) != 1 {
		return verifiedLocalOCIManifest{}, fmt.Errorf("OCI index has %d manifests, want exactly one", len(index.Manifests))
	}
	if index.SchemaVersion != 2 || (index.MediaType != "" && index.MediaType != "application/vnd.oci.image.index.v1+json") {
		return verifiedLocalOCIManifest{}, errors.New("unsupported OCI index format")
	}
	manifestBytes, err := readLocalOCIDescriptor(ctx, archive, index.Manifests[0], api.LocalOCIMaxManifestBytes)
	if err != nil {
		return verifiedLocalOCIManifest{}, fmt.Errorf("read OCI manifest: %w", err)
	}
	var manifest oci.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return verifiedLocalOCIManifest{}, fmt.Errorf("decode OCI manifest: %w", err)
	}
	if err := validateLocalOCIManifest(index.Manifests[0], manifest); err != nil {
		return verifiedLocalOCIManifest{}, err
	}
	return verifiedLocalOCIManifest{Manifest: manifest, digest: index.Manifests[0].Digest, raw: manifestBytes}, nil
}

// loadLocalOCIConfigContext reads and verifies only a builderd OCI export's
// image config: index, manifest and config, each against its descriptor.
// Its tar passes seek over the layer blobs, so it costs a few small reads
// where loadLocalOCIArchiveContext copies and decompresses every layer.
func loadLocalOCIConfigContext(ctx context.Context, archivePath string) (oci.Config, error) {
	archive, err := openLocalOCIArchive(archivePath)
	if err != nil {
		return oci.Config{}, err
	}
	defer func() { _ = archive.Close() }()
	manifest, err := readVerifiedLocalOCIManifest(ctx, archive)
	if err != nil {
		return oci.Config{}, err
	}
	configBytes, err := readLocalOCIDescriptor(ctx, archive, manifest.Config, api.LocalOCIMaxConfigBytes)
	if err != nil {
		return oci.Config{}, fmt.Errorf("read OCI config: %w", err)
	}
	config, err := oci.ParseConfig(bytes.NewReader(configBytes))
	if err != nil {
		return oci.Config{}, fmt.Errorf("parse OCI config: %w", err)
	}
	if len(manifest.Layers) != len(config.DiffIDs) {
		return oci.Config{}, fmt.Errorf("OCI layer count mismatch: manifest=%d config=%d", len(manifest.Layers), len(config.DiffIDs))
	}
	return config, nil
}

// functionBuildArtifact selects the portion of a builderd OCI export that
// belongs on a function's drive1. Node and Python builds are expected to be
// based on the selected runtime image, so only layers above that base are
// copied. Go builds are normalized to one small layer containing Railpack's
// executable selected by its image config; this makes both Go runtimes
// independent of the builder VM's base chain.
func (h *Handler) functionBuildArtifact(ctx context.Context, runtime, archivePath string) ([]io.Reader, string, func(), error) {
	return h.functionBuildArtifactForRef(ctx, runtime, archivePath, "")
}

func (h *Handler) functionBuildArtifactForRef(ctx context.Context, runtime, archivePath, recordedRef string) ([]io.Reader, string, func(), error) {
	return h.functionBuildArtifactWithImage(ctx, runtime, archivePath, recordedRef, nil)
}

// functionBuildArtifactWithImage also keeps what a function's image added to
// the runtime base (ADR-20261225170000): the first layers come back whole,
// because packages and commands write anywhere in the filesystem.
func (h *Handler) functionBuildArtifactWithImage(ctx context.Context, runtime, archivePath, recordedRef string, image *api.FunctionImage) ([]io.Reader, string, func(), error) {
	none := func() {}
	sourcePath, _, err := functionHandlerPaths(runtime)
	if err != nil {
		return nil, "", none, err
	}
	goRuntime := runtime == RuntimeGo124 || runtime == RuntimeGo124Alpine || runtime == RuntimeBinary
	splits := !goRuntime || !image.IsZero()
	var baseRef string
	var base runnerBaseLayers
	if splits {
		// Resolved first, so the load does not decompress the base's layers.
		if baseRef, base, err = h.runtimeBaseLayers(ctx, runtime, recordedRef); err != nil {
			return nil, "", none, err
		}
	}
	config, layers, cleanup, err := loadLocalOCIArchiveWithProvenance(ctx, archivePath, nil, base)
	if err != nil {
		return nil, "", none, fmt.Errorf("load built OCI image: %w", err)
	}
	fail := func(err error) ([]io.Reader, string, func(), error) {
		cleanup()
		return nil, "", none, err
	}
	var additions, own []io.ReadCloser
	if splits {
		above, err := oci.LayersAboveBase(base.DiffIDs, config.DiffIDs)
		if err != nil {
			return fail(fmt.Errorf("runtime base %q does not match builder artifact: %w", baseRef, err))
		}
		start := len(config.DiffIDs) - len(above)
		if start < 0 || start > len(layers) {
			return fail(fmt.Errorf("runtime base layer boundary %d is outside artifact layer count %d", start, len(layers)))
		}
		if additions, own, err = splitFunctionImageLayers(layers[start:], image); err != nil {
			return fail(err)
		}
	}
	var function []io.Reader
	var functionCleanup func()
	if goRuntime {
		executable, err := goFunctionExecutable(runtime, config)
		if err != nil {
			return fail(err)
		}
		goLayer, goCleanup, err := makeGoHandlerLayer(layers, executable)
		if err != nil {
			return fail(err)
		}
		function, functionCleanup = []io.Reader{goLayer}, goCleanup
		// Finding the executable read every layer.
		if err := rewindLayers(additions); err != nil {
			goCleanup()
			return fail(err)
		}
	} else if function, functionCleanup, err = makeFunctionAppLayers(own); err != nil {
		return fail(fmt.Errorf("select runtime function files: %w", err))
	}
	if len(additions) == 0 {
		// The selected files are self-contained, so release the much larger
		// local OCI extraction before rootfs assembly begins.
		cleanup()
		return function, sourcePath, functionCleanup, nil
	}
	return append(layersAsReaders(additions), function...), sourcePath, func() {
		functionCleanup()
		cleanup()
	}, nil
}

// runtimeBaseDiffIDs resolves a runtime's runner base and returns its layer
// diff IDs, so a build artifact made FROM that base can be split at it.
func (h *Handler) runtimeBaseDiffIDs(ctx context.Context, runtime, recordedRef string) (string, []string, error) {
	ref, base, err := h.runtimeBaseLayers(ctx, runtime, recordedRef)
	return ref, base.DiffIDs, err
}

// runnerBaseLayers are a runner base's layers as its own manifest and config
// list them: the compressed blob digests and the DiffIDs of their content.
type runnerBaseLayers struct {
	Digests []string
	DiffIDs []string
}

// holds reports whether the layer at index i of an image is the base's own
// layer i. The blob digest names the bytes the base's publisher recorded
// diffID for, so a blob that matches it has that content.
func (b runnerBaseLayers) holds(i int, digest, diffID string) bool {
	return i < len(b.Digests) && i < len(b.DiffIDs) && digest != "" && b.Digests[i] == digest && b.DiffIDs[i] == diffID
}

// runtimeBaseLayers resolves a runtime's runner base and returns its layers.
func (h *Handler) runtimeBaseLayers(ctx context.Context, runtime, recordedRef string) (string, runnerBaseLayers, error) {
	mp, ok := h.oci.(oci.ManifestPuller)
	if !ok {
		return "", runnerBaseLayers{}, errors.New("builder OCI artifact requires a manifest-capable runtime base puller")
	}
	baseRef := recordedRef
	if baseRef == "" {
		baseRef = h.deployBaseRefOverride
	}
	if baseRef == "" {
		var err error
		baseRef, err = resolveDeployBaseRef(runtime, os.Getenv)
		if err != nil {
			return "", runnerBaseLayers{}, err
		}
	}
	baseManifest, err := pullManifestWithAuth(ctx, mp, baseRef, nil)
	if err != nil {
		return "", runnerBaseLayers{}, fmt.Errorf("pull runtime base manifest %q: %w", baseRef, err)
	}
	baseRepo := repoWithHost(baseRef)
	if baseRepo == "" {
		return "", runnerBaseLayers{}, fmt.Errorf("invalid runtime base reference %q", baseRef)
	}
	baseConfig, err := h.pullConfig(ctx, mp, baseRepo, baseManifest.Config.Digest, nil)
	if err != nil {
		return "", runnerBaseLayers{}, fmt.Errorf("pull runtime base config %q: %w", baseRef, err)
	}
	base := runnerBaseLayers{DiffIDs: baseConfig.DiffIDs}
	if len(baseManifest.Layers) == len(baseConfig.DiffIDs) {
		for _, layer := range baseManifest.Layers {
			base.Digests = append(base.Digests, layer.Digest)
		}
	}
	return baseRef, base, nil
}

// makeFunctionAppLayers retains only /app from Railpack's deploy layers.
// The Gregale runtime is already present on immutable drive0; copying
// Railpack's mise installation and build caches into drive1 made a hello-world
// Node function 429 MiB and violated the Free plan's 256 MiB app-layer cap.
// Python dependencies live under /app/.venv and Node dependencies under
// /app/node_modules, so preserving the layered /app tree keeps runtime inputs
// while dropping builder-only /mise, /opt/*-cache, and /root/.cache content.
func makeFunctionAppLayers(layers []io.ReadCloser) ([]io.Reader, func(), error) {
	return filterAppLayers(layers, nil)
}

// appLayerReport records what filterAppLayers dropped and the app's
// package.json, so a shared-runtime app layer can tell whether the runner
// base replaces everything outside /app (H10-140).
type appLayerReport struct {
	// Unexpected names the first non-directory entries outside /app that are
	// not toolchain or cache content.
	Unexpected  []string
	PackageJSON []byte
	// PythonInterpreter, when set, is the runner base's Python: the
	// virtualenv's links into the dropped toolchain move to it (ADR-1500
	// amendment 2), and a link that cannot move is unexpected.
	PythonInterpreter string
	// Python is what a package manager's `run` in the start command is
	// checked against (ADR-1500 amendment 3); filled with PythonInterpreter.
	Python sharedruntime.PythonLayer
	// KeepBun keeps mise's Bun install beside /app for an app that starts
	// through Bun (ADR-20261124160000); BunBinDir is where its bun was.
	KeepBun   bool
	BunBinDir string
	// NextStandalone records the builder's marker beside a Next.js
	// standalone server whose static and public files it copied.
	NextStandalone bool
	// YarnPnP records Yarn Plug'n'Play's loader at the root of /app
	// (ADR-20261125170000): the app runs only through yarn.
	YarnPnP bool
	// NitroServer records a Nitro server at /app/.output/server/index.mjs
	// and NitroJSON the output's nitro.json (ADR-20261129100000).
	NitroServer bool
	NitroJSON   []byte
	// NodeTraceList is the builder's dependency list (ADR-20261130205742).
	NodeTraceList []byte
	// NodeBins names the entries of /app/node_modules/.bin the layers keep:
	// the binaries the npx shim can run.
	NodeBins map[string]bool
	// trackSizes fills keptSizes: the size of every file the filtered layers
	// keep, by name, with later layers, whiteouts and hardlinks applied, as
	// the staged tree will hold them. Only the Nitro choice reads it.
	trackSizes bool
	keptSizes  map[string]keptFile
	// inodes numbers the files keptSizes records; the last number given.
	inodes int
	// layer is the index of the layer being filtered.
	layer int
}

// keptFile is a kept file's size, the layer that wrote it, and the file it
// is: a hard link shares its target's inode, and a later layer's file at a
// name is a new inode, so a link made before the name was replaced still
// holds the old file.
type keptFile struct {
	size  int64
	layer int
	inode int
}

// keepName returns the name a kept entry has in the filtered layer: an /app
// entry, or a Bun install entry when the report keeps Bun.
func (r *appLayerReport) keepName(name string) (string, bool) {
	if kept, ok := functionAppEntryName(name); ok {
		return kept, true
	}
	if r == nil || !r.KeepBun || name == "" || pathpkg.IsAbs(name) {
		return "", false
	}
	clean := pathpkg.Clean(name)
	if !sharedruntime.BunInstallEntry(clean) {
		return "", false
	}
	return clean, true
}

// noteKept records what a kept entry tells the shared runtime start.
func (r *appLayerReport) noteKept(hdr *tar.Header) {
	if r == nil {
		return
	}
	r.noteSize(hdr)
	switch {
	case hdr.Name == sharedruntime.NextStandaloneMarker && hdr.Typeflag == tar.TypeReg:
		r.NextStandalone = true
	case sharedruntime.YarnPnPLoader(hdr.Name):
		r.YarnPnP = true
	case hdr.Name == sharedruntime.NitroServer && hdr.Typeflag == tar.TypeReg:
		r.NitroServer = true
	case r.KeepBun && r.BunBinDir == "" && (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink):
		r.BunBinDir = sharedruntime.BunBinDir(hdr.Name)
	}
	if bin, ok := strings.CutPrefix(hdr.Name, "app/node_modules/.bin/"); ok && bin != "" && !strings.Contains(bin, "/") &&
		hdr.Typeflag != tar.TypeDir && !strings.HasPrefix(bin, ".wh.") {
		if r.NodeBins == nil {
			r.NodeBins = map[string]bool{}
		}
		r.NodeBins[bin] = true
	}
}

const appLayerReportMaxUnexpected = 8

// maxPyvenvConfigBytes bounds the pyvenv.cfg read for rewriting; real ones
// are a few hundred bytes.
const maxPyvenvConfigBytes = 64 << 10

func (r *appLayerReport) dropped(hdr *tar.Header) {
	if r == nil || hdr.Typeflag == tar.TypeDir {
		return
	}
	clean := pathpkg.Clean(hdr.Name)
	if base := pathpkg.Base(clean); strings.HasPrefix(base, ".wh.") {
		return // a whiteout removes a lower file; it adds nothing to the runtime.
	}
	if !sharedruntime.DroppableOutsideApp(clean) {
		r.unexpected(clean)
	}
}

func (r *appLayerReport) unexpected(name string) {
	if len(r.Unexpected) < appLayerReportMaxUnexpected {
		r.Unexpected = append(r.Unexpected, name)
	}
}

// relinkVenv points a kept /app entry of the virtualenv at the runner base's
// Python: interpreter symlinks are retargeted in hdr, and pyvenv.cfg is
// rewritten and returned as the new content. Other entries pass through.
func (r *appLayerReport) relinkVenv(hdr *tar.Header, content io.Reader) (io.Reader, error) {
	switch {
	case hdr.Typeflag == tar.TypeSymlink:
		target, ok := sharedruntime.RelinkVenvLink(hdr.Name, hdr.Linkname, r.PythonInterpreter)
		if !ok {
			r.unexpected(hdr.Name + " -> " + hdr.Linkname)
			return content, nil
		}
		hdr.Linkname = target
	case hdr.Name == sharedruntime.PyvenvConfigPath && hdr.Typeflag == tar.TypeReg:
		if hdr.Size > maxPyvenvConfigBytes {
			r.unexpected(hdr.Name)
			return content, nil
		}
		body := make([]byte, hdr.Size)
		if _, err := io.ReadFull(content, body); err != nil {
			return nil, err
		}
		rewritten, ok := sharedruntime.RewritePyvenvConfig(body, r.PythonInterpreter)
		if !ok {
			r.unexpected(hdr.Name)
			rewritten = body
		}
		hdr.Size = int64(len(rewritten))
		return bytes.NewReader(rewritten), nil
	}
	return content, nil
}

// notePython records a kept /app entry that ResolvePythonStart checks a
// package manager's `run` against: a script in the virtualenv or an
// /app/.env. For a .py file it returns a scanner for inline script metadata.
func (r *appLayerReport) notePython(hdr *tar.Header) *inlineScriptScan {
	switch name := hdr.Name; {
	case hdr.Typeflag == tar.TypeDir:
	case pathpkg.Dir(name) == "app/.venv/bin":
		if r.Python.Scripts == nil {
			r.Python.Scripts = map[string]bool{}
		}
		r.Python.Scripts[pathpkg.Base(name)] = true
	case name == "app/.env":
		r.Python.DotEnv = true
	case hdr.Typeflag == tar.TypeReg && strings.HasSuffix(name, ".py") && !strings.HasPrefix(name, "app/.venv/"):
		return &inlineScriptScan{}
	}
	return nil
}

// inlineScriptScan looks for the `# /// script` line that opens inline
// script metadata (PEP 723) in a file copied through it, holding at most the
// start of one line.
type inlineScriptScan struct {
	line  []byte
	long  bool
	found bool
}

const inlineScriptOpen = "# /// script"

func (s *inlineScriptScan) Write(p []byte) (int, error) {
	for _, c := range p {
		switch {
		case c == '\n':
			s.endLine()
		case len(s.line) < len(inlineScriptOpen)+8:
			s.line = append(s.line, c)
		default:
			s.long = true
		}
	}
	return len(p), nil
}

func (s *inlineScriptScan) endLine() {
	if !s.long && strings.TrimRight(string(s.line), " \t\r") == inlineScriptOpen {
		s.found = true
	}
	s.line, s.long = s.line[:0], false
}

func filterAppLayers(layers []io.ReadCloser, report *appLayerReport) ([]io.Reader, func(), error) {
	tmpDir, err := os.MkdirTemp("", "faas-function-layers-")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create function layer tempdir: %w", err)
	}
	var files []*os.File
	var retainedBytes int64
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

	for i, layer := range layers {
		zr, err := rootfs.OpenCompressedLayer(layer)
		if err != nil {
			return fail(fmt.Errorf("open function layer %d: %w", i, err))
		}
		out, err := os.Create(filepath.Join(tmpDir, fmt.Sprintf("layer-%03d.tar.zst", i)))
		if err != nil {
			_ = zr.Close()
			return fail(fmt.Errorf("create filtered function layer %d: %w", i, err))
		}
		// The filtered layer is read once by rootfs assembly on this node, so
		// it takes zstd: gzip here cost several seconds per hundred MiB.
		zw, err := rootfs.NewLayerWriter(out)
		if err != nil {
			_ = out.Close()
			_ = zr.Close()
			return fail(fmt.Errorf("compress filtered function layer %d: %w", i, err))
		}
		tw := tar.NewWriter(zw)
		tr := tar.NewReader(zr)
		entries := 0
		for {
			hdr, nextErr := tr.Next()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				_ = tw.Close()
				_ = zw.Close()
				_ = out.Close()
				_ = zr.Close()
				return fail(fmt.Errorf("read function layer %d: %w", i, nextErr))
			}
			name, keep := report.keepName(hdr.Name)
			if !keep {
				report.dropped(hdr)
				continue
			}
			copyHeader := *hdr
			copyHeader.Name = name
			if report != nil {
				report.layer = i
			}
			report.noteKept(&copyHeader)
			var content io.Reader = tr
			if report != nil && report.PythonInterpreter != "" {
				relinked, relinkErr := report.relinkVenv(&copyHeader, tr)
				if relinkErr != nil {
					_ = tw.Close()
					_ = zw.Close()
					_ = out.Close()
					_ = zr.Close()
					return fail(fmt.Errorf("read function layer %d virtualenv: %w", i, relinkErr))
				}
				content = relinked
			}
			if copyHeader.Size < 0 || copyHeader.Size > maxFunctionAppUncompressedBytes-retainedBytes {
				_ = tw.Close()
				_ = zw.Close()
				_ = out.Close()
				_ = zr.Close()
				return fail(fmt.Errorf("function layers exceed %d uncompressed bytes", maxFunctionAppUncompressedBytes))
			}
			if copyHeader.Typeflag == tar.TypeLink {
				linkName, linkOK := report.keepName(copyHeader.Linkname)
				if !linkOK {
					_ = tw.Close()
					_ = zw.Close()
					_ = out.Close()
					_ = zr.Close()
					return fail(fmt.Errorf("function layer %d hardlink %q leaves /app", i, copyHeader.Linkname))
				}
				copyHeader.Linkname = linkName
			}
			if err := tw.WriteHeader(&copyHeader); err != nil {
				_ = tw.Close()
				_ = zw.Close()
				_ = out.Close()
				_ = zr.Close()
				return fail(fmt.Errorf("write function layer %d header: %w", i, err))
			}
			var packageJSON bytes.Buffer
			capture := report != nil && (name == "app/package.json" || name == sharedruntime.NitroBuildInfo) && copyHeader.Typeflag == tar.TypeReg && copyHeader.Size <= 1<<20 ||
				report != nil && name == sharedruntime.NodeTraceList && copyHeader.Typeflag == tar.TypeReg && copyHeader.Size <= sharedruntime.NodeTraceMaxListBytes
			if capture {
				content = io.TeeReader(content, &packageJSON)
			}
			var inlineScan *inlineScriptScan
			if report != nil && report.PythonInterpreter != "" {
				if inlineScan = report.notePython(&copyHeader); inlineScan != nil {
					content = io.TeeReader(content, inlineScan)
				}
			}
			if _, err := io.CopyN(tw, content, copyHeader.Size); err != nil {
				_ = tw.Close()
				_ = zw.Close()
				_ = out.Close()
				_ = zr.Close()
				return fail(fmt.Errorf("write function layer %d content: %w", i, err))
			}
			if capture && name == sharedruntime.NitroBuildInfo {
				report.NitroJSON = packageJSON.Bytes()
			} else if capture && name == sharedruntime.NodeTraceList {
				report.NodeTraceList = packageJSON.Bytes()
			} else if capture {
				report.PackageJSON = packageJSON.Bytes()
			}
			if inlineScan != nil {
				if inlineScan.endLine(); inlineScan.found {
					if report.Python.InlineScripts == nil {
						report.Python.InlineScripts = map[string]bool{}
					}
					report.Python.InlineScripts[pathpkg.Base(name)] = true
				}
			}
			retainedBytes += copyHeader.Size
			entries++
		}
		closeErr := errors.Join(tw.Close(), zw.Close(), zr.Close())
		if closeErr != nil {
			_ = out.Close()
			return fail(fmt.Errorf("close function layer %d: %w", i, closeErr))
		}
		if entries == 0 {
			name := out.Name()
			_ = out.Close()
			_ = os.Remove(name)
			continue
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			_ = out.Close()
			return fail(fmt.Errorf("rewind function layer %d: %w", i, err))
		}
		files = append(files, out)
	}
	if len(files) == 0 {
		return fail(errors.New("builder artifact contains no /app files"))
	}
	readers := make([]io.Reader, len(files))
	for i, file := range files {
		readers[i] = file
	}
	return readers, cleanup, nil
}

func functionAppEntryName(name string) (string, bool) {
	if name == "" || pathpkg.IsAbs(name) {
		return "", false
	}
	clean := pathpkg.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	if clean != "app" && !strings.HasPrefix(clean, "app/") {
		return "", false
	}
	return clean, true
}

// functionHandlerSourcePath returns the handler file inside the built source
// tree. A deployment handler that names a file for the runtime selects it
// (ADR-985 shared-tree functions); any other value keeps fallback, the
// runtime's default file.
func functionHandlerSourcePath(runtime, handler, fallback string) (string, error) {
	file, ok, err := api.FunctionHandlerFile(runtime, handler)
	if err != nil {
		return "", err
	}
	if !ok {
		return fallback, nil
	}
	return "/app/" + file, nil
}

func functionHandlerPaths(runtime string) (source, target string, err error) {
	switch runtime {
	case RuntimeNode22:
		return "/app/handler.js", "/app/node22.js", nil
	case RuntimeNode24:
		return "/app/handler.js", "/app/node24.js", nil
	case RuntimePython312, RuntimePython313:
		return "/app/handler.py", "/app/handler.py", nil
	case RuntimeGo124, RuntimeGo124Alpine, RuntimeBinary:
		return "/app/server", "/app/handler", nil
	default:
		return "", "", fmt.Errorf("unsupported function runtime %q", runtime)
	}
}

func makeGoHandlerLayer(layers []io.ReadCloser, executable string) (io.ReadCloser, func(), error) {
	staging, err := os.MkdirTemp("", "faas-go-handler-")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create Go handler staging dir: %w", err)
	}
	cleanupStaging := func() { _ = os.RemoveAll(staging) }
	// The tenant's build produced these layers; one budget across all of them
	// keeps a compressed layer from filling the staging filesystem.
	readers := make([]io.Reader, len(layers))
	for i, layer := range layers {
		readers[i] = layer
	}
	if err := rootfs.ApplyLayersGzWithin(staging, readers, api.GoFunctionLayerExtractionMaxBytes); err != nil {
		cleanupStaging()
		return nil, func() {}, fmt.Errorf("apply Go build layers: %w", err)
	}
	src, info, err := openGoFunctionExecutable(staging, executable)
	if err != nil {
		cleanupStaging()
		return nil, func() {}, err
	}
	defer func() { _ = src.Close() }()

	archive, err := os.CreateTemp("", "faas-go-handler-*.tar.zst")
	if err != nil {
		cleanupStaging()
		return nil, func() {}, fmt.Errorf("create Go handler layer: %w", err)
	}
	removeArchive := func() {
		_ = archive.Close()
		_ = os.Remove(archive.Name())
		cleanupStaging()
	}
	zw, err := rootfs.NewLayerWriter(archive)
	if err != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("compress Go handler layer: %w", err)
	}
	tw := tar.NewWriter(zw)
	hdr := &tar.Header{Name: "app/server", Mode: int64(info.Mode().Perm()), Size: info.Size(), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("write Go handler layer header: %w", err)
	}
	_, copyErr := io.Copy(tw, src)
	closeErr := src.Close()
	if copyErr != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("copy Go handler binary: %w", copyErr)
	}
	if closeErr != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("close Go handler binary: %w", closeErr)
	}
	if err := tw.Close(); err != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("close Go handler tar: %w", err)
	}
	if err := zw.Close(); err != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("close Go handler compression: %w", err)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		removeArchive()
		return nil, func() {}, fmt.Errorf("rewind Go handler layer: %w", err)
	}
	return archive, removeArchive, nil
}

func readLocalOCIEntry(archivePath, name string, maxBytes int64) ([]byte, error) {
	f, err := openLocalOCIArchive(archivePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readLocalOCIEntryFrom(context.Background(), f, name, maxBytes)
}

func localOCIBlobName(digest string) (string, error) {
	const prefix = "sha256:"
	if !strings.HasPrefix(digest, prefix) {
		return "", fmt.Errorf("unsupported digest %q", digest)
	}
	hexPart := strings.TrimPrefix(digest, prefix)
	if len(hexPart) != 64 {
		return "", fmt.Errorf("invalid digest %q", digest)
	}
	if hexPart != strings.ToLower(hexPart) {
		return "", fmt.Errorf("noncanonical digest %q", digest)
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", fmt.Errorf("invalid digest %q: %w", digest, err)
	}
	return "blobs/sha256/" + hexPart, nil
}

// buildLocalOCIAppLayer converts a source-build OCI tarball into the app's
// bootable drive1. Source-built apps do not have a registry reference or a
// platform-runtime prefix to feed through the registry two-drive path, so all
// layers from this content-verified local artifact are applied here. Content
// verification alone does not establish an approved publisher's identity.
func (h *Handler) buildLocalOCIAppLayer(ctx context.Context, app state.App, dep *state.Deployment, acct state.Account, source *sourceBuildRootfsBinding) error {
	digest, err := localOCIManifestDigestContext(ctx, dep.RootfsPath)
	if err != nil {
		return fmt.Errorf("imaged: verify source build digest: %w", err)
	}
	pins, ok := h.store.(state.DeploymentBuildDigestStore)
	if !ok {
		return fmt.Errorf("imaged: source build digest store is unavailable")
	}
	exportPath := dep.RootfsPath
	if source != nil && source.ExportPath != "" {
		exportPath = source.ExportPath
	}
	if err := pins.PinDeploymentBuildDigest(ctx, dep.ID, exportPath, digest); err != nil {
		return fmt.Errorf("imaged: pin source build digest: %w", err)
	}
	dep.ImageDigest = digest
	// The config alone gives the manifest. The layers are read only when the
	// app layer is built, not when an earlier one is reused.
	config, err := loadLocalOCIConfigContext(ctx, dep.RootfsPath)
	if err != nil {
		return fmt.Errorf("imaged: load built OCI image: %w", err)
	}

	healthcheck, err := sourceComposeHealthcheck(*dep)
	if err != nil {
		return fmt.Errorf("imaged: frozen Compose healthcheck: %w", err)
	}
	if config, err = applySourceComposeHealthcheck(config, healthcheck); err != nil {
		return fmt.Errorf("imaged: Compose healthcheck: %w", err)
	}
	config = applySourceBuildProcess(config, *dep)
	if config, err = applyUploadedImageCommand(config, *dep); err != nil {
		return fmt.Errorf("imaged: frozen image command: %w", err)
	}
	if app.SandboxTemplate && len(config.Entrypoint) == 0 && len(config.Cmd) == 0 {
		// A template image never runs its own command: sessions run
		// guest-init's sandbox server, and their commands need a shell.
		config.Cmd = []string{sandboxTemplateShell}
	}
	manifest, err := manifestFromLocalOCIConfig(config, *dep)
	if err != nil {
		return fmt.Errorf("imaged: built OCI manifest: %w", err)
	}
	// Seed health defaults before reviewed fields, which may explicitly
	// clear the HTTP path for TCP readiness. PORT follows the final contract.
	applyContainerHealthDefault(&manifest)
	manifest = applyAppStartCommand(manifest, app)
	if dep.Handler != "" {
		manifest.Entrypoint = []string{dep.Handler}
	}
	manifest, err = applyOverrides(manifest, *dep)
	if err != nil {
		return fmt.Errorf("imaged: built OCI manifest overrides: %w", err)
	}
	manifest = h.stampPostgresPool(h.stampIssueCapture(h.stampProfiling(applyAppLifecycle(manifest, app), app, acct), app, acct), app, acct)
	manifest, err = state.ApplyDeploymentRuntime(manifest, *dep)
	if err != nil {
		return fmt.Errorf("imaged: scoped source runtime: %w", err)
	}
	// Seed PORT from the final guest contract, after reviewed runtime fields
	// and explicit environment values have been applied.
	applyContainerEnvDefaults(&manifest)
	if err := manifest.Validate(); err != nil {
		return fmt.Errorf("imaged: built OCI manifest invalid: %w", err)
	}
	if err := checkCompanionPorts(manifest, *dep); err != nil {
		return fmt.Errorf("imaged: workload ports: %w", err)
	}
	// Publish the built image's runtime contract before the scheduler can
	// prime it, including ports inherited from the base image.
	if err := h.recordSourceRuntimeProfile(ctx, dep, manifest); err != nil {
		return err
	}
	if err := h.store.SetDeploymentSecretReloadSignal(ctx, dep.ID, manifest.SecretReloadSignal); err != nil {
		return fmt.Errorf("imaged: persist local OCI secret reload support: %w", err)
	}
	if err := h.store.SetDeploymentBeforeCheckpointHook(ctx, dep.ID, manifest.BeforeCheckpoint != nil); err != nil {
		return fmt.Errorf("imaged: persist local OCI before_checkpoint hook: %w", err)
	}
	markLayerPhase(ctx, "manifest")

	be, err := h.storageFor()
	if err != nil {
		return fmt.Errorf("imaged: local OCI storageFor: %w", err)
	}
	appsKey := storagekey.AppLayer(app.Slug, dep.ID)
	runtime := sharedRuntimeClaim(app, source)
	if app.SandboxTemplate {
		// A template boots as a whole root filesystem over the agent base,
		// never on a runner base (ADR-20261027090013).
		_, layers, cleanup, err := loadLocalOCIArchiveContext(ctx, dep.RootfsPath)
		if err != nil {
			return fmt.Errorf("imaged: load built OCI image: %w", err)
		}
		defer cleanup()
		return h.publishSandboxTemplateRootfs(ctx, app, *dep, acct, source, be, appsKey, layersAsReaders(layers), manifest)
	}
	if source == nil {
		unsigned, provErr := h.sharedRuntimeFromProvenance(ctx, app, *dep)
		if provErr != nil {
			return fmt.Errorf("imaged: shared runtime: %w", provErr)
		}
		runtime = unsigned
	}
	// ADR-20261205152258 amendment 2: an image (uploaded, or built by
	// builderd from a Dockerfile) on no runner base may sit on an upstream
	// base. Signed builder exports bind their base at signing and keep the
	// full rootfs.
	upstream, waitUpstream, err := h.localUpstreamBase(ctx, app, dep, acct, source, runtime, config)
	if err != nil {
		return err
	}
	// schedd boots the runner base as drive0, so it must be staged before the
	// deployment is recorded against it. Staging depends only on the runtime,
	// not on the app layer, so it runs while the layer is built and is
	// joined before the layer is signed (0.5–18 s of each deploy on prod,
	// 2026-11-29, which used to follow the layer build).
	var stagedBase BaseStageResult
	waitRuntimeBase := stageRuntimeBaseAsync(ctx, runtime, func(ctx context.Context) error {
		selected := app
		selected.Runtime = runtime
		var err error
		stagedBase, err = h.stageDeploymentRuntimeBase(ctx, selected)
		return err
	})
	ctx = withImageProgress(ctx, h.store, dep.ID, "app image")
	// ADR-20261204195146: a developer layer built on its owner's node is
	// written to this node's cache only and uploaded after the hand-off.
	buildCtx, devLayerNode := h.devLayerBuildContext(ctx, be, app, *dep, appsKey)
	devLayerHeld := false
	if devLayerNode != "" {
		// A layer written node-first and never recorded pending would stay
		// pinned with no upload: leave it to the cache's eviction.
		defer func() {
			if !devLayerHeld {
				h.releaseDevLayer(be, dep.ID, appsKey)
			}
		}()
	}
	buildInput := rootfs.BuildInput{
		GuestInitPath:  h.guestInitPath,
		Plan:           acct.Plan,
		Storage:        be,
		StorageKey:     appsKey,
		SBOMRun:        h.syftRun,
		SBOMStorageKey: h.sbomStorageKeyForDeployment(ctx, dep.ID),
	}
	// A base that cannot be staged asks for this layer again: a base another
	// node changed retries the whole preparation, and an unavailable upstream
	// base falls back to the full rootfs. signd signs the key once, so the
	// staging is joined before the signature, not after it.
	buildInput.BeforeSign = func(context.Context) error {
		if upstream != nil {
			if err := waitUpstream(); err != nil {
				return fmt.Errorf("%w: %w", errUpstreamBase, err)
			}
			return nil
		}
		if err := waitRuntimeBase(); err != nil {
			return err
		}
		if runtime != "" {
			// Only the wait left after the layer was published.
			markLayerPhase(ctx, "runtime_base")
		}
		return nil
	}
	result, err := h.localOCIAppLayer(buildCtx, app, *dep, acct, source, runtime, upstream, manifest, buildInput)
	if upstream != nil {
		// As on the registry path, only the base itself (staging) or the
		// split falls back to the full rootfs, both before the layer is
		// signed; a failed build fails the deploy. The recorded base is
		// cleared first so the full layer never boots over it.
		var fallback error
		switch {
		case err == nil:
			fallback = waitUpstream()
		case (errors.Is(err, errUpstreamSplit) || errors.Is(err, errUpstreamBase)) && ctx.Err() == nil:
			fallback = err
		}
		if fallback != nil {
			h.log.Warn("imaged: upstream base unavailable; using full rootfs",
				"app", app.Slug, "deployment", dep.ID, "base", upstream.Runtime, "err", fallback)
			if clearErr := h.stampUpstreamRuntimeBase(ctx, *dep, ""); clearErr != nil {
				return errors.Join(fallback, clearErr)
			}
			dep.RuntimeBase, upstream = "", nil
			result, err = h.localOCIAppLayer(buildCtx, app, *dep, acct, source, runtime, nil, manifest, buildInput)
		}
	}
	if err != nil {
		return err
	}
	h.updateBuildProvenanceSBOM(ctx, dep.ID, result.SBOMKey)
	if runtime != "" {
		// Already joined before the signature. An image preparation
		// attempt's scan step reloads the deployment, sees this stamp, and
		// skips staging the same base again (runtimeBaseStagedThisAttempt).
		if err := waitRuntimeBase(); err != nil {
			return err
		}
		h.noteStagedRuntimeBase(ctx, runtime, stagedBase)
	}
	if source == nil && runtime != "" {
		// A signed build stamps the runner base with its source rootfs
		// record; an unsigned one stamps it before the rootfs it boots under.
		stamper, ok := h.store.(state.DeploymentRuntimeBaseStore)
		if !ok {
			return fmt.Errorf("imaged: deployment runtime base store unavailable")
		}
		if err := stamper.SetDeploymentRuntimeBase(ctx, dep.ID, runtime); err != nil {
			return fmt.Errorf("imaged: stamp runtime base: %w", err)
		}
	}
	// The pending record goes before the rootfs stamp, so no boot of the
	// deployment can be placed without it.
	pendingLayer, err := h.holdDevLayerUpload(ctx, be, dep.ID, devLayerNode, appsKey)
	if err != nil {
		return err
	}
	devLayerHeld = pendingLayer
	if err := h.publishSourceRootfs(ctx, app, *dep, appsKey, result, source); err != nil {
		return fmt.Errorf("imaged: stamp local OCI rootfs: %w", err)
	}
	if !pendingLayer {
		// A pending layer is replicated after its upload.
		if err := h.replicateLayer(ctx, appsKey); err != nil {
			return err
		}
	}
	markLayerPhase(ctx, "publish_rootfs")
	upstreamRuntime := ""
	if upstream != nil {
		upstreamRuntime = upstream.Runtime
	}
	h.log.Info("imaged: build local OCI app layer", "app", app.Slug, "bytes", result.ContentBytes, "upstream_base", upstreamRuntime)
	// Source deployments with companions need the same build and secret-scan
	// gate as registry-image deployments before snapshot prime can consume them.
	scFindings, err := h.buildSidecarLayers(ctx, app, *dep, acct)
	if err != nil {
		return err
	}
	markLayerPhase(ctx, "sidecars")
	if len(scFindings) > 0 {
		upsertDeploymentSecretFindings(ctx, h.store, dep.ID,
			scFindings, layerSecretScanStatusCompleteWithRedactions,
			dep.ImageDigest, time.Now().UTC(), h.log)
		if markErr := h.markDeployFailed(ctx, dep.ID, errImageSecretDetected, "companion image secret detected"); markErr != nil {
			h.log.Warn("imaged: mark deploy failed on companion layer secret",
				"deployment", dep.ID, "app", app.Slug, "err", markErr)
		}
		return errImageSecretDetected
	}
	return nil
}

// errUpstreamSplit marks a local OCI image whose layers no longer split over
// the upstream base it matched; the caller builds the full rootfs instead.
var errUpstreamSplit = errors.New("imaged: upstream base split")

// errUpstreamBase marks a layer left unsigned because the upstream base it
// was split over could not be staged.
var errUpstreamBase = errors.New("imaged: upstream base unavailable")

// localUpstreamBase picks and records the upstream base a local OCI image
// (uploaded, or an unsigned builderd export) is split over, or nil for the
// full rootfs, and starts staging it alongside the layer build; wait joins
// the staging. It records runtime_base before the layer is built, as the
// registry path does, so upstream base GC keeps the staged base; a stale
// upstream runtime_base from an earlier attempt is cleared when this one
// takes the full rootfs. Only a failure to change runtime_base is an error.
func (h *Handler) localUpstreamBase(ctx context.Context, app state.App, dep *state.Deployment, acct state.Account,
	source *sourceBuildRootfsBinding, runtime string, config oci.Config) (*upstreamMatch, func() error, error) {
	var picked *upstreamMatch
	// schedd boots a runtime_base only for a container app with no runtime
	// (sched.deploymentBaseKey).
	if source == nil && runtime == "" && app.Type != state.AppTypeFunction && strings.TrimSpace(app.Runtime) == "" &&
		!app.SandboxTemplate && dep.FullRootfsOverride == nil {
		if match, ok := h.upstreamBaseForChain(ctx, app, *dep, acct, config.DiffIDs); ok {
			picked = &match
		}
	}
	if picked != nil {
		err := h.stampUpstreamRuntimeBase(ctx, *dep, picked.Runtime)
		if err == nil {
			dep.RuntimeBase = picked.Runtime
			match := *picked
			wait := stageRuntimeBaseAsync(ctx, match.Runtime, func(ctx context.Context) error {
				_, err := h.EnsureUpstreamBase(ctx, match.Runtime, match.Entry.Reference, oci.ImageArchitecture)
				return err
			})
			return picked, wait, nil
		}
		h.log.Warn("imaged: upstream base unavailable; using full rootfs",
			"app", app.Slug, "deployment", dep.ID, "base", picked.Runtime, "err", err)
	}
	if api.IsUpstreamBaseRuntime(dep.RuntimeBase) {
		if err := h.stampUpstreamRuntimeBase(ctx, *dep, ""); err != nil {
			return nil, nil, err
		}
		dep.RuntimeBase = ""
	}
	return nil, nil, nil
}

// stageRuntimeBaseAsync starts staging the runner base an app layer boots on
// (empty runtime: nothing to stage) and returns a wait for its result, which
// may be called more than once. The staging is detached from ctx's
// cancellation: the base is node-wide and other deploys boot on it, staging
// waits on runtimeBaseMu without watching ctx, and stopping it between its
// pull, publish and digest steps would only leave work for the next deploy.
// A deploy whose layer build fails returns at once and leaves it to finish.
func stageRuntimeBaseAsync(ctx context.Context, runtime string, stage func(context.Context) error) (wait func() error) {
	if runtime == "" {
		return func() error { return nil }
	}
	ctx = context.WithoutCancel(ctx)
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		err = stage(ctx)
	}()
	return func() error {
		<-done
		return err
	}
}
