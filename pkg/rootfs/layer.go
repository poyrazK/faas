package rootfs

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire" // wire ops metrics for imaged-only counters
)

// ops is the package-level handle to the imaged daemon's *wire.OpsMetrics.
// cmd/imaged/main.go calls SetOpsMetrics exactly once at startup so the
// package doesn't need to thread a metrics handle through every
// ApplyLayer / applyEntry call. Nil before SetOpsMetrics — the increment
// sites below nil-check via ops.OwnershipClamp / ops.LayerEntrySkipped,
// which return nil and safely no-op (per the wire.OpsMetrics contract).
var ops *wire.OpsMetrics

// preserveRootOwnership makes extraction chown root-owned entries to 0. See
// SetPreserveRootOwnership.
var preserveRootOwnership bool

// SetPreserveRootOwnership is called once at imaged boot. imaged runs as an
// unprivileged service user with CAP_CHOWN, and mkfs.ext4 -d publishes the
// staging tree's owners as-is: an entry owned by uid or gid 0 that is left
// unchanged would reach the guest owned by the service user, not root. Enable
// it only when the process can chown to root; a daemon without CAP_CHOWN
// keeps the previous behaviour instead of failing every build.
func SetPreserveRootOwnership(enabled bool) { preserveRootOwnership = enabled }

// SetOpsMetrics wires the imaged daemon's *wire.OpsMetrics into this
// package so the ownership-clamp and layer-entry-skipped counters
// surface on the daemon's /metrics endpoint (the same registry that
// serves imaged_oci_pull_duration_seconds — see cmd/imaged/main.go).
// Called exactly once at daemon boot; a second call overwrites the
// handle (test isolation). The counters are registered only when
// wire.NewOpsMetrics was called with prefix == "imaged" — on every
// other daemon the accessors return nil and the increment sites
// no-op, so unit tests that don't init OpsMetrics don't crash.
func SetOpsMetrics(o *wire.OpsMetrics) { ops = o }

// layerOwnershipClampReason is the labelled reason passed to
// ops.OwnershipClamp. Closed set:
//   - "out_of_range": uid/gid parsed but < 0 or > 65534.
//   - "unparseable_uid" / "unparseable_gid": Uid/Gid integer zero
//     and Uname/Gname string non-empty — M-3 will resolve against
//     /etc/passwd; today we fall through to the daemon uid/gid.
const (
	ownershipClampOutOfRange     = "out_of_range"
	ownershipClampUnparseableUID = "unparseable_uid"
	ownershipClampUnparseableGID = "unparseable_gid"
)

// recordOwnershipClamp increments the imaged_ownership_clamp_total
// counter under `reason`. Nil-safe — ops.OwnershipClamp returns nil
// when no OpsMetrics have been wired, and prometheus.Counter.Inc on
// a nil receiver is a no-op (the standard library guards this).
func recordOwnershipClamp(reason string) {
	if c := ops.OwnershipClamp(reason); c != nil {
		c.Inc()
	}
}

// recordLayerEntrySkipped increments imaged_layer_entry_skipped_total
// for char/block/fifo entries dropped by applyEntry.
func recordLayerEntrySkipped() {
	if c := ops.LayerEntrySkipped(); c != nil {
		c.Inc()
	}
}

// ApplyLayer unpacks one OCI/Docker layer (an uncompressed tar) into dst,
// applying it on top of whatever earlier layers already populated dst. Layers
// must be applied bottom-to-top. It handles aufs-style whiteouts and refuses any
// entry whose path would escape dst (path traversal is a build-input attack
// surface, spec §9.1).
//
// ApplyLayer materializes whiteouts by deleting from the staging tree, which is
// correct while assembling a complete rootfs or base. The two-drive app path
// uses ApplyLayerGzWithOverlayWhiteouts so deletions also hide paths supplied by
// the shared BASE (drive0) after guest-init mounts the upper filesystem.
func ApplyLayer(dst string, tr *tar.Reader) error {
	return applyLayer(dst, tr, layerApplyOptions{})
}

// ApplyLayerWithResolver is the Resolver-aware sibling of ApplyLayer
// (ADR-142 §Decision 1). Pass a non-nil Resolver to honor named
// users (`Uname!=""`) at chown time; pass nil for today's behaviour
// (the original ApplyLayer delegates here with nil). The Resolver
// is consulted by preserveOwnership when hdr.Uid==0 && hdr.Uname!="";
// out-of-range resolved uid/gid are clamped through the existing
// inOwnershipRange gate (ADR-136).
func ApplyLayerWithResolver(dst string, tr *tar.Reader, res Resolver) error {
	return applyLayer(dst, tr, layerApplyOptions{resolver: res})
}

// ApplyLayerWithOverlayWhiteouts applies one app layer into an overlayfs upper
// tree. Unlike ApplyLayer, whiteouts are retained as overlayfs markers so a
// file that exists only in the shared base drive remains hidden at runtime.
// The ordinary ApplyLayer path intentionally keeps its materialized-tree
// semantics because it is used while assembling a complete rootfs or base.
func ApplyLayerWithOverlayWhiteouts(dst string, tr *tar.Reader) error {
	return applyLayer(dst, tr, layerApplyOptions{preserveWhiteouts: true})
}

type layerApplyOptions struct {
	resolver               Resolver
	preserveWhiteouts      bool
	opaqueRoot             *bool
	skipRuntimeMountpoints bool
	// budget is shared by every layer of one build; nil means unbounded.
	// Customer image builds (Build, BuildFullRootfs) always pass one.
	budget *extractionBudget
}

// extractionBudget bounds the regular-file bytes and the tar entries a build
// writes while applying image layers, so a small compressed layer cannot fill
// the build disk, or its inode table, before the final size check runs.
type extractionBudget struct {
	limit      int64
	used       int64
	maxEntries int
	entries    int
}

// newExtractionBudget fails closed: a non-positive limit admits no bytes.
func newExtractionBudget(limit int64) *extractionBudget {
	return &extractionBudget{limit: limit, maxEntries: api.LayerExtractionMaxEntries}
}

// chargeEntry counts one tar entry, whatever its type, against the cap.
func (b *extractionBudget) chargeEntry() error {
	if b == nil {
		return nil
	}
	if b.entries >= b.maxEntries {
		return &ErrLayerExtractionTooManyEntries{LimitEntries: b.maxEntries}
	}
	b.entries++
	return nil
}

// ErrLayerExtractionTooManyEntries reports that applying image layers would
// create more tar entries than one build may apply.
type ErrLayerExtractionTooManyEntries struct {
	LimitEntries int
}

func (e *ErrLayerExtractionTooManyEntries) Error() string {
	return fmt.Sprintf("rootfs: image layers exceed the extraction entry limit of %d", e.LimitEntries)
}

func (b *extractionBudget) charge(n int64) error {
	if b == nil {
		return nil
	}
	if n < 0 || n > b.limit-b.used {
		return &ErrLayerExtractionExceedsBudget{UsedBytes: b.used, EntryBytes: n, LimitBytes: b.limit}
	}
	b.used += n
	return nil
}

// ErrLayerExtractionExceedsBudget reports that applying image layers would
// write more than the build's extraction budget.
type ErrLayerExtractionExceedsBudget struct {
	UsedBytes  int64
	EntryBytes int64
	LimitBytes int64
}

func (e *ErrLayerExtractionExceedsBudget) Error() string {
	return fmt.Sprintf("rootfs: image layers exceed the extraction budget: %d bytes written, %d declared in next entry, %d budget",
		e.UsedBytes, e.EntryBytes, e.LimitBytes)
}

func applyLayer(dst string, tr *tar.Reader, opts layerApplyOptions) error {
	var times layerTimes
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return times.finish(dst)
		}
		if err != nil {
			return fmt.Errorf("rootfs: read tar: %w", err)
		}
		if err := opts.budget.chargeEntry(); err != nil {
			return err
		}
		// Opaque whiteouts contain the literal ".." marker as part of
		// their fixed format, not as a path component. Normalize that
		// marker before the archive-name guard; the parent path remains
		// unchanged and the opaque branch below still removes the same
		// directory contents.
		archiveName := hdr.Name
		opaque := strings.HasSuffix(archiveName, whiteoutOpaque)
		if opaque {
			archiveName = strings.TrimSuffix(archiveName, whiteoutOpaque) + ".wh.opq"
		}
		// The optimized app artifact is layered over the shared base. The
		// guest owns these pseudo-filesystem mountpoints, so image entries
		// beneath them must never be materialized in the app upper. In
		// particular, a scanner or builder can expose /proc as a mount in
		// the staging namespace; attempting to rename that path later would
		// fail under the imaged daemon's restricted capabilities.
		if opts.skipRuntimeMountpoints && isRuntimeMountpointPath(archiveName) {
			continue
		}
		// The deferred opacity marker is builder metadata in an overlay
		// upper; an image may neither ship nor white out that name.
		if base := filepath.Base(archiveName); opts.preserveWhiteouts && (base == deferredOpaqueMarker || base == whiteoutPrefix+deferredOpaqueMarker) {
			return fmt.Errorf("%w: %q", errReservedOverlayMarker, hdr.Name)
		}

		// Keep all filesystem operations inside the positive validation
		// branch. resolveEntryPath performs the stronger containment and
		// symlink-ancestor checks once the archive name has passed this
		// traversal guard.
		if !hasParentComponent(archiveName) {
			// codeql[go/path-injection] false-positive: resolveEntryPath rejects
			// absolute names, then clamps every ancestor symlink inside dst.
			replaceWhiteouts := opts.preserveWhiteouts && (supportedOverlayEntry(hdr.Typeflag) || opaque || strings.HasPrefix(filepath.Base(archiveName), whiteoutPrefix))
			target, err := resolveLayerEntryPath(dst, archiveName, replaceWhiteouts)
			if err != nil {
				return err
			}
			// The staging root is the image's "/". A directory entry may set
			// its mode and ownership, but no other entry may replace it:
			// applyEntry removes what sits at its target, so a symlink named
			// "./" would swap the empty root for a link and every later entry
			// would be written wherever that link points.
			if filepath.Clean(target) == filepath.Clean(dst) && hdr.Typeflag != tar.TypeDir {
				return fmt.Errorf("rootfs: archive entry %q would replace the image root", hdr.Name)
			}

			base := filepath.Base(archiveName)
			switch {
			case opaque:
				if opts.preserveWhiteouts {
					if err := applyOverlayOpaque(filepath.Dir(target)); err != nil {
						return fmt.Errorf("rootfs: opaque whiteout %s: %w", filepath.Dir(target), err)
					}
					if opts.opaqueRoot != nil && filepath.Clean(filepath.Dir(target)) == filepath.Clean(dst) {
						*opts.opaqueRoot = true
					}
				} else {
					// Opaque dir: drop everything currently under its parent.
					if err := clearDir(filepath.Dir(target)); err != nil {
						return err
					}
				}
				continue
			case strings.HasPrefix(base, whiteoutPrefix):
				// Delete the named sibling from lower layers.
				victimName := strings.TrimPrefix(base, whiteoutPrefix)
				// The traversal guard above saw the archive basename, not the
				// name left after stripping the prefix: ".wh..." passes it but
				// names "..", which would delete the staging directory's parent.
				if err := validateWhiteoutVictim(victimName); err != nil {
					return fmt.Errorf("rootfs: invalid whiteout %q: %w", hdr.Name, err)
				}
				if opts.preserveWhiteouts {
					if err := applyOverlayWhiteout(filepath.Dir(target), victimName); err != nil {
						return fmt.Errorf("rootfs: whiteout %s: %w", victimName, err)
					}
				} else {
					victim := filepath.Join(filepath.Dir(target), victimName)
					if err := os.RemoveAll(victim); err != nil {
						return fmt.Errorf("rootfs: whiteout %s: %w", victim, err)
					}
				}
				continue
			}

			if opts.preserveWhiteouts && supportedOverlayEntry(hdr.Typeflag) {
				if err := replaceOverlayWhiteout(target, hdr.Typeflag == tar.TypeDir); err != nil {
					return fmt.Errorf("rootfs: replace whiteout: %w", err)
				}
			}
			if err := applyEntryWithBudget(dst, target, hdr, tr, opts.resolver, opts.budget); err != nil {
				return err
			}
			if err := times.entry(target, archiveName, hdr); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("rootfs: archive entry %q contains traversal marker", hdr.Name)
	}
}

// ApplyLayerGz applies a gzip- or zstd-compressed layer.
func ApplyLayerGz(dst string, r io.Reader) error {
	return ApplyLayerGzWithResolver(dst, r, nil)
}

// ApplyLayerGzWithResolver is the Resolver-aware sibling of
// ApplyLayerGz (ADR-142 §Decision 1). Delegates to
// ApplyLayerWithResolver after gunzip.
func ApplyLayerGzWithResolver(dst string, r io.Reader, res Resolver) error {
	return applyLayerGz(dst, r, layerApplyOptions{resolver: res})
}

func applyLayerGzWithResolverBudget(dst string, r io.Reader, res Resolver, budget *extractionBudget) error {
	return applyLayerGz(dst, r, layerApplyOptions{resolver: res, budget: budget})
}

// ApplyLayersGzWithin applies gzip-compressed layers to dst in order under
// one extraction budget: their regular-file bytes may not pass limitBytes,
// nor their entries api.LayerExtractionMaxEntries. Use it for layers the
// tenant's build produced, where a small compressed layer can otherwise
// expand without limit. It fails with ErrLayerExtractionExceedsBudget.
func ApplyLayersGzWithin(dst string, layers []io.Reader, limitBytes int64) error {
	budget := newExtractionBudget(limitBytes)
	for i, layer := range layers {
		if err := applyLayerGzWithResolverBudget(dst, layer, nil, budget); err != nil {
			return fmt.Errorf("layer %d: %w", i, err)
		}
	}
	return nil
}

// ApplyLayerGzWithOverlayWhiteouts is the gzip-compressed counterpart to
// ApplyLayerWithOverlayWhiteouts.
func ApplyLayerGzWithOverlayWhiteouts(dst string, r io.Reader) error {
	return applyLayerGz(dst, r, layerApplyOptions{preserveWhiteouts: true})
}

// applyLayerGzForApp applies one OCI layer to the optimized two-drive app
// artifact. The shared base and guest-init provide /dev, /proc, /sys, and
// /tmp, so retaining image-owned entries at those paths is both unnecessary
// and unsafe when one of them is mounted in the staging namespace.
func applyLayerGzForApp(dst string, r io.Reader, budget *extractionBudget) error {
	return applyLayerGzForBuild(dst, r, false, nil, budget)
}

// A sidecar consumes all OCI layers and is an independent read-only root.
// Main app layers retain deletions against the shared base. Both exclude the
// pseudo-filesystem content that guest-init owns.
func applyLayerGzForBuild(dst string, r io.Reader, independentRoot bool, opaqueRoot *bool, budget *extractionBudget) error {
	return applyLayerGz(dst, r, layerApplyOptions{
		preserveWhiteouts:      !independentRoot,
		skipRuntimeMountpoints: true,
		opaqueRoot:             opaqueRoot,
		budget:                 budget,
	})
}

// applyLayerGz applies one compressed OCI layer. Despite the historical name
// it accepts gzip or zstd (OpenCompressedLayer); every Gz entry point above
// shares it.
func applyLayerGz(dst string, r io.Reader, opts layerApplyOptions) error {
	zr, err := OpenCompressedLayer(r)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	var uncompressed io.Reader = zr
	if verifier, ok := r.(layerUncompressedVerifier); ok {
		uncompressed = verifier.VerifyingUncompressedReader(zr)
	}
	if err := applyLayer(dst, tar.NewReader(uncompressed), opts); err != nil {
		return err
	}
	return drainLayer(uncompressed, r)
}

// drainLayer reads the rest of a layer after its tar end-of-archive marker.
// A registry blob reader checks the blob digest only when it reaches EOF, so
// stopping at the tar trailer would apply a layer whose bytes were never
// verified. Reading the compressed stream to its end also checks the gzip CRC
// or zstd frame checksum and finishes any uncompressed-digest verification
// before mkfs or verified consumption. Bytes after the final gzip member are
// tolerated, as before, but still read so they count toward the digest; zstd
// has no such legacy and must end cleanly.
func drainLayer(uncompressed, r io.Reader) error {
	if _, err := io.Copy(io.Discard, uncompressed); err != nil && !errors.Is(err, gzip.ErrHeader) {
		return fmt.Errorf("rootfs: read layer: %w", err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return fmt.Errorf("rootfs: read layer: %w", err)
	}
	return nil
}

type layerUncompressedVerifier interface {
	VerifyingUncompressedReader(io.Reader) io.Reader
}
type forwardedLayerVerifier struct {
	io.Reader
	layerUncompressedVerifier
}

func forwardLayerVerification(reader, source io.Reader) io.Reader {
	if verifier, ok := source.(layerUncompressedVerifier); ok {
		return forwardedLayerVerifier{reader, verifier}
	}
	return reader
}

const (
	whiteoutPrefix = ".wh."
	whiteoutOpaque = ".wh..wh..opq"
)

// validateWhiteoutVictim checks the sibling name an OCI whiteout deletes. It
// must be one ordinary path component: a whiteout only hides an entry in its
// own directory, so ".", "..", separators and NULs are never valid.
func validateWhiteoutVictim(name string) error {
	switch {
	case name == "":
		return errors.New("empty whiteout target")
	case name == "." || name == "..":
		return fmt.Errorf("whiteout target %q is not an entry name", name)
	case strings.ContainsAny(name, "/\x00"):
		return fmt.Errorf("whiteout target %q is not a single path component", name)
	}
	return nil
}

func isRuntimeMountpointPath(name string) bool {
	for strings.HasPrefix(name, "./") {
		name = strings.TrimPrefix(name, "./")
	}
	if name == "" || strings.HasPrefix(name, "/") {
		return false
	}
	first, _, _ := strings.Cut(name, "/")
	switch first {
	case "dev", "proc", "sys", "tmp":
		return true
	default:
		return false
	}
}

func applyEntry(base, target string, hdr *tar.Header, tr io.Reader, res Resolver) error {
	return applyEntryWithBudget(base, target, hdr, tr, res, nil)
}

// applyEntryWithBudget charges regular-file bytes to budget before writing
// them; a nil budget is unbounded.
func applyEntryWithBudget(base, target string, hdr *tar.Header, tr io.Reader, res Resolver, budget *extractionBudget) error {
	// Every extractor shares this guard: base is the archive root, and only a
	// directory entry may land on it (see applyLayer).
	if filepath.Clean(target) == filepath.Clean(base) && hdr.Typeflag != tar.TypeDir {
		return fmt.Errorf("rootfs: archive entry %q would replace the archive root", hdr.Name)
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		// A directory entry replaces any non-directory at its path, as the
		// other entry types do. An existing symlink in particular must not be
		// followed: its target is guest-side data and can name a host path.
		if err := removeNonDirectory(target); err != nil {
			return err
		}
		if err := mkdirImageDirectories(target, 0o755); err != nil {
			return err
		}
		if err := chmodImageDirectory(target, os.FileMode(hdr.Mode)&os.ModePerm); err != nil {
			return err
		}
		return preserveOwnershipWithResolver(target, hdr, res)
	case tar.TypeReg:
		if err := budget.charge(hdr.Size); err != nil {
			return err
		}
		if err := mkdirImageDirectories(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		// Replace the lower inode instead of truncating it: the new layer owns
		// the file's mode, and a lower hardlink must retain its old contents.
		// Removing symlinks also prevents following a guest-side target into
		// the host filesystem (for example /bin/busybox).
		if info, err := os.Lstat(target); err == nil {
			if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(target); err != nil {
					return fmt.Errorf("rootfs: replace file %s: %w", target, err)
				}
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("rootfs: inspect existing entry %s: %w", target, err)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&os.ModePerm)
		if err != nil {
			return err
		}
		// Bound the copy by the declared size to avoid a decompression bomb
		// writing unboundedly.
		if _, err := io.CopyN(f, tr, hdr.Size); err != nil && !errors.Is(err, io.EOF) {
			_ = f.Close()
			return fmt.Errorf("rootfs: write %s: %w", target, err)
		}
		// OpenFile's creation mode is filtered by the daemon's umask; OCI
		// permissions belong to the image, not the assembler's environment.
		if err := f.Chmod(os.FileMode(hdr.Mode) & os.ModePerm); err != nil {
			_ = f.Close()
			return fmt.Errorf("rootfs: file mode %s: %w", target, err)
		}
		if err := f.Close(); err != nil {
			return err
		}
		return preserveOwnershipWithResolver(target, hdr, res)
	case tar.TypeSymlink:
		// A symlink's Linkname is GUEST-side data, not a host path: the
		// string is stored verbatim in the ext4 inode and is resolved by
		// the guest kernel at use time, where the staging root IS "/".
		// So it must be written exactly as the layer declares it —
		// absolute targets stay absolute ("/bin/busybox"), relative
		// targets stay relative ("../lib/foo").
		//
		// Absolute targets are not an edge case: the alpine base layer
		// alone ships 306 of them (every bin/* applet -> /bin/busybox),
		// and so does every Debian/Ubuntu image. Rewriting them into
		// host staging paths — or rejecting them — makes it impossible
		// to build a base rootfs from any real OCI image.
		//
		// This is safe because the host never *follows* these links:
		// resolveEntryPath clamps ancestor symlinks inside dst on every
		// subsequent entry, so a hostile "bin -> /etc" link cannot be
		// used to write through to the host's /etc. See resolveWithin.
		if err := mkdirImageDirectories(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		_ = os.Remove(target)
		if err := os.Symlink(hdr.Linkname, target); err != nil {
			return err
		}
		// os.Lchown on a symlink targets the link itself, not its target,
		// which is what we want: ownership metadata travels with the link.
		return preserveOwnershipWithResolver(target, hdr, res)
	case tar.TypeLink:
		// A hardlink's Linkname IS resolved host-side (os.Link needs a
		// real path), and per tar semantics it is relative to the
		// archive root even when written with a leading "/".
		source, err := resolveLinkSource(base, hdr.Linkname)
		if err != nil {
			return err
		}
		_ = os.Remove(target)
		if err := os.Link(source, target); err != nil {
			return err
		}
		return preserveOwnershipWithResolver(target, hdr, res)
	case tar.TypeChar, tar.TypeBlock:
		// Char/block devices are not expected in app layers and have no
		// safe representation inside a Firecracker guest's rootfs.
		// Skip rather than fail the whole build — the registry pull
		// would have already rejected a layer with a device entry on
		// the publisher side; skipping here is the conservative
		// backstop. The counter gives us a tripwire if a hostile or
		// misbuilt image ever ships one.
		recordLayerEntrySkipped()
		return nil
	default:
		// fifos / other unusual types — same policy as device entries:
		// skip silently, count under the generic bucket.
		recordLayerEntrySkipped()
		return nil
	}
}

func removeNonDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("rootfs: inspect existing entry %s: %w", path, err)
	}
	if info.IsDir() {
		return nil
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("rootfs: replace entry %s with a directory: %w", path, err)
	}
	return nil
}

// preserveOwnershipWithResolver is the Resolver-aware sibling of
// preserveOwnership (ADR-142 §Decision 1). A non-nil Resolver lets
// preserveOwnership honor named users (hdr.Uname!="" with hdr.Uid==0)
// by consulting the merged image /etc/passwd table. The Resolver's
// returned uid/gid are still passed through inOwnershipRange; out-
// of-range values trip recordOwnershipClamp + the fall-through path
// (the same gate as the numeric branch).
func preserveOwnershipWithResolver(target string, hdr *tar.Header, res Resolver) error {
	uid, gid, ok := parseOwnershipWithResolver(hdr, res)
	if !ok {
		// parseOwnership already incremented under the right reason.
		return nil
	}
	return preserveOwnershipUsing(target, uid, gid, os.Lchown)
}

// preserveOwnershipUsing keeps the chown operation injectable for the error
// regression test. Ownership is part of the executable image contract: if the
// imaged service loses CAP_CHOWN, continuing would publish every entry under
// the daemon uid and turn a valid USER image into a runtime-only permission
// failure. Fail the build at the point where the contract is lost.
func preserveOwnershipUsing(target string, uid, gid int, lchown func(string, int, int) error) error {
	if err := lchown(target, uid, gid); err != nil {
		return fmt.Errorf("rootfs: preserve ownership %s as %d:%d: %w", target, uid, gid, err)
	}
	return nil
}

// parseOwnershipWithResolver is the Resolver-aware sibling of
// parseOwnership (ADR-142 §Decision 1). When hdr.Uid==0 and
// hdr.Uname!="" (the named-user shape — distroless, alpine, scratch
// with a custom USER), the Resolver is consulted; on hit the
// returned uid/gid replace the zero; on miss today's fall-through
// applies (counter + daemon uid).
//
// ADR-142 §Decision 5: the resolver is consulted only for the UID
// half; GID falls through to parseOwnershipInt so an image that
// declares Gname!="node" with Gid=0 still hits today's counter
// (a hostile layer is not granted a free pass by declaring only
// half the tuple).
func parseOwnershipWithResolver(hdr *tar.Header, res Resolver) (int, int, bool) {
	if hdr.Uid == 0 && hdr.Uname != "" && res != nil {
		if u, _, ok := res.Resolve(hdr.Uname); ok {
			if !inOwnershipRange(u) {
				recordOwnershipClamp(ownershipClampOutOfRange)
				return 0, 0, false
			}
			// Re-use the gid classifier for the gname branch so
			// the named-gid shape still trips the counter. Today
			// no production base image declares a named gid; if
			// one does, we'd extend the resolver to also map
			// gname. M-4 follow-up.
			gid, ok := parseOwnershipInt(hdr.Gid, hdr.Gname, "gid")
			if !ok {
				return 0, 0, false
			}
			return u, gid, true
		}
	}
	return parseOwnership(hdr)
}

// parseOwnership pulls uid/gid out of the tar header. The tar.Header
// carries BOTH the integer Uid/Gid fields AND the string Uname/Gname
// fields — historically OCI tools have used either depending on the
// build host. We prefer the integer fields (BuildKit and Docker both
// populate Uid/Gid); the string fields are a hint for named users
// (M-3 follow-up) but only matter when the integer is 0 AND the
// string is non-empty.
//
// Outcomes:
//
//	Uid == 0 && Uname == ""  → silent fall-through (BuildKit default)
//	Uid in [0, 65534]         → preserve uid/gid verbatim
//	Uid >  65534              → counter "out_of_range", fall through
//	Uid == 0 && Uname != ""   → counter "unparseable_uid", fall through
//	                            (M-3 will resolve via /etc/passwd)
//
// Returns ok=false when the caller should leave the file under the
// daemon uid/gid. The counter is incremented before returning false.
func parseOwnership(hdr *tar.Header) (int, int, bool) {
	uid, ok := parseOwnershipInt(hdr.Uid, hdr.Uname, "uid")
	if !ok {
		// Reason already incremented inside parseOwnershipInt.
		return 0, 0, false
	}
	gid, ok := parseOwnershipInt(hdr.Gid, hdr.Gname, "gid")
	if !ok {
		return 0, 0, false
	}
	return uid, gid, true
}

// parseOwnershipInt classifies a uid/gid tuple into one of four
// outcomes described on parseOwnership above. ok=true means "preserve
// this integer"; ok=false means "fall through to the daemon uid/gid".
func parseOwnershipInt(intVal int, nameVal, kind string) (int, bool) {
	// Case 1: integer field is populated → use it. In-range is the
	// only success path; anything outside [0, 65534] is clamped.
	if intVal != 0 {
		if !inOwnershipRange(intVal) {
			recordOwnershipClamp(ownershipClampOutOfRange)
			return 0, false
		}
		return intVal, true
	}
	// Case 2: root (integer 0, name empty or "root"). Preserved when the
	// daemon can chown to root; otherwise it falls through as before.
	if preserveRootOwnership && (nameVal == "" || nameVal == "root") {
		return 0, true
	}
	// Case 3: integer is 0 and string is non-empty → named user.
	// M-3 will resolve against /etc/passwd at first start. Today we
	// can't, so fall through and trip the tripwire.
	if nameVal != "" {
		switch kind {
		case "uid":
			recordOwnershipClamp(ownershipClampUnparseableUID)
		case "gid":
			recordOwnershipClamp(ownershipClampUnparseableGID)
		}
		return 0, false
	}
	// Case 4: both empty and root preservation off. Silent
	// fall-through, no counter movement.
	return 0, false
}

// inOwnershipRange gates uid/gid values to the Linux uid_t space —
// POSIX limits uid_t to [0, 2^32-1], but anything above 65534 leaks
// into the tenant-jail uid space ADR-019 reserves (20000-29999).
// Clamping at 65534 keeps a customer image from naming a uid that
// vmmd later hands out to a guest (ADR-019).
func inOwnershipRange(n int) bool {
	return n >= 0 && n <= 65534
}

// safeJoin joins name onto base and guarantees the result stays within base,
// REJECTING (not silently clamping) absolute paths and ".." traversal — a
// malicious or broken layer must fail the build, not be quietly neutralised
// (spec §9.1).
//
// safeJoin is purely SYNTACTIC: it says nothing about symlinks already on
// disk. It is the first of two gates; resolveWithin is the second. It applies
// to tar entry NAMES (and hardlink sources), never to symlink Linknames —
// those are guest-side strings, see applyEntry's TypeSymlink branch.
func safeJoin(base, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("rootfs: empty entry name")
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
		return "", fmt.Errorf("rootfs: absolute entry path %q rejected", name)
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("rootfs: entry %q escapes staging root", name)
	}
	joined := filepath.Join(base, clean)
	// Defence in depth: confirm the final path is still under base.
	rel, err := filepath.Rel(base, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("rootfs: entry %q escapes staging root", name)
	}
	return joined, nil
}

// maxSymlinkHops bounds symlink chasing in resolveWithin, mirroring the
// kernel's SYMLOOP_MAX. A layer containing a symlink cycle ("a -> b",
// "b -> a") must fail the build, not spin forever.
const maxSymlinkHops = 40

// resolveEntryPath computes the host path an entry named `name` is written
// to, given staging root `root`.
//
// The final component is deliberately NOT symlink-resolved: an OCI layer
// entry for path X REPLACES whatever sits at X (overlayfs semantics), so a
// regular-file entry landing on an existing symlink must clobber the link,
// not write through it. Every ANCESTOR component is resolved and clamped
// inside root by resolveWithin.
// hasParentComponent reports whether a tar entry name has a ".." path
// component. Only a whole component can climb out of a directory: a name
// that merely contains two dots, such as usr/share/man/man1/..1.gz,
// "foo..bar" or "...", is an ordinary file name that real base images ship.
// Matching the substring instead rejected every image carrying such a file
// (Hunt 34 H34-47).
func hasParentComponent(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func resolveEntryPath(root, name string) (string, error) {
	return resolveLayerEntryPath(root, name, false)
}

func resolveLayerEntryPath(root, name string, replaceWhiteouts bool) (string, error) {
	// Gate 1 (syntactic): reject absolute names and ".." traversal.
	if _, err := safeJoin(root, name); err != nil {
		return "", err
	}
	clean := filepath.Clean(name)
	if clean == "." {
		return root, nil
	}
	// Gate 2 (on-disk): resolve the parent, clamping ancestor symlinks.
	parent, err := resolveWithinPath(root, filepath.Dir(clean), false, nil, replaceWhiteouts)
	if err != nil {
		return "", fmt.Errorf("rootfs: entry %q: %w", name, err)
	}
	return filepath.Join(parent, filepath.Base(clean)), nil
}

// resolveLinkSource resolves a hardlink's Linkname to a host path. Unlike a
// symlink target, a hardlink source must exist on the host right now for
// os.Link to succeed. Per tar semantics the name is relative to the archive
// root even when a producer writes it with a leading "/", so strip that
// first rather than rejecting it.
func resolveLinkSource(root, linkname string) (string, error) {
	rel := strings.TrimPrefix(linkname, "/")
	if _, err := safeJoin(root, rel); err != nil {
		return "", err
	}
	// Hardlink sources resolve fully — including the last component, which
	// must name a real existing file.
	resolved, err := resolveWithin(root, rel)
	if err != nil {
		return "", fmt.Errorf("rootfs: hardlink %q: %w", linkname, err)
	}
	return resolved, nil
}

// resolveWithin walks `rel` component-by-component beneath `root`, following
// symlinks encountered along the way but CLAMPING them inside root — the
// same contract as a chroot, and what containerd/moby do when unpacking
// layers.
//
// Clamping (rather than rejecting) is what makes it safe to store symlink
// Linknames verbatim. A hostile layer that ships "bin -> /etc" followed by
// "bin/passwd" gets the link written literally, but this walk resolves the
// later write to <root>/etc/passwd — inside staging. The host's /etc is
// unreachable. Rejecting instead would break legitimate images: Debian's
// merged-usr layout ("bin -> usr/bin") relies on exactly this traversal.
//
// TOCTOU note: this is a non-atomic lstat walk, which is sound HERE because
// the staging tree is a fresh os.MkdirTemp written by a single goroutine of
// this daemon. The attacker controls tar bytes, not concurrent filesystem
// access. If staging ever becomes shared or concurrently written, this must
// move to openat2(RESOLVE_IN_ROOT).
func resolveWithin(root, rel string) (string, error) {
	return resolveWithinPath(root, rel, false, nil, false)
}

// Launch checks require existing components, so missing/../app and file/../app
// cannot pass. stopAt lets those read-only checks defer guest-provided mounts
// before inspecting image contents that will be hidden at launch. Extraction
// always passes nil and may create missing components.
func resolveWithinPath(root, rel string, existing bool, stopAt func(string) bool, replaceWhiteouts bool) (string, error) {
	cur := root
	// Remaining components to consume, innermost-first.
	todo := splitPath(rel)
	for hops := 0; len(todo) > 0; {
		comp := todo[0]
		todo = todo[1:]

		switch comp {
		case "", ".":
			continue
		case "..":
			// Clamp at root: ".." from the top stays at the top.
			if cur != root {
				cur = filepath.Dir(cur)
			}
			continue
		}

		next := filepath.Join(cur, comp)
		if stopAt != nil && stopAt(next) {
			return next, nil
		}
		if replaceWhiteouts {
			if err := replaceOverlayWhiteout(next, true); err != nil {
				return "", err
			}
		}
		fi, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) && !existing {
				// Nothing on disk yet — the caller will MkdirAll it.
				cur = next
				continue
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			if existing && len(todo) > 0 && !fi.IsDir() {
				return "", fmt.Errorf("non-directory path component")
			}
			cur = next
			continue
		}

		hops++
		if hops > maxSymlinkHops {
			return "", fmt.Errorf("too many symlink hops resolving %q", rel)
		}
		dest, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(dest) {
			// Absolute link target: re-anchor at root, NOT at host "/".
			// This is the clamp that makes verbatim Linknames safe.
			cur = root
		}
		todo = append(splitPath(dest), todo...)
	}
	return cur, nil
}

// splitPath splits a slash path into components, dropping empties.
func splitPath(p string) []string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	out := parts[:0]
	for _, s := range parts {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// clearDir removes every child of dir but keeps dir itself.
func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func supportedOverlayEntry(kind byte) bool {
	return kind == tar.TypeReg || kind == tar.TypeDir || kind == tar.TypeSymlink || kind == tar.TypeLink
}
