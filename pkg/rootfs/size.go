package rootfs

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// App-layer sizing (spec §4.6). The per-app drive1 ext4 must fit the
// content (deps + code + guest-init + app.json) plus filesystem overhead,
// and the final image must fit the plan's app-layer cap. Getting this
// wrong either rejects a valid app or produces an unbootable too-small fs.
// CheckCapForStaging computes the minimum required size for admission; the
// builder then provisions the sparse artifact at the plan's full advertised
// logical capacity.
//
// Slack calibration note (run 30656504195, 2026-07-31,
// base-debian-parent staging — mkfs.ext4 -d failed mid-populate on
// /usr/share/zoneinfo/Africa/Dakar with "Could not allocate block in
// ext2 filesystem"). The previous 10 % slack was tuned for trees of
// medium-to-large files; it under-estimates trees of mostly-tiny files
// by a factor of ~3× (a 76 MB apparent Debian 12-slim tree needs a
// 109 MB ext4 — a 1.45× expansion — because ~70 % of files are under
// 4 KB and mkfs.ext4's lazy allocation rounds them up). The base-image
// staging path (BuildBase / BuildBaseFromStaging, ADR-053) now walks
// the staging tree once to compute a small-file ratio and adds slack
// proportional to it. The per-app CheckCap path keeps the simpler
// percentage-of-apparent formula since the cap rejects before slack
// matters (and per-app users mostly ship larger code artefacts, not
// zoneinfo).

const (
	// mib is one mebibyte.
	mib = int64(1024 * 1024)
	// MinLayerMB floors the image so tiny apps still get room for inode tables
	// and journal.
	MinLayerMB = 16
	// slackFloorMB is the minimum absolute metadata overhead added when
	// sizing shared base filesystems.
	slackFloorMB = 4
	// appSlackFloorMB leaves enough metadata and work-directory room for a
	// reliable minimum-size admission estimate. Publication uses the plan's
	// full logical capacity after this estimate passes.
	appSlackFloorMB = 16
	// baseSlackPct is the baseline fractional overhead for
	// BasePaddedSizeMB, floored at slackFloorMB. Calibrated to match
	// the legacy 10 % for trees where most files sit at or above
	// smallFileThreshold (e.g. alpine-builder, node22 npm trees).
	baseSlackPct = 10
	// smallFileThreshold is the boundary (in bytes) below which a
	// regular file in the staging tree is counted as "small" for the
	// BasePaddedSizeMB per-file overhead. Matches the default ext4
	// block size: anything under one block wastes up to a full block's
	// worth of alignment when copied via mkfs.ext4's -d. Files at or
	// above this size fit one block exactly and don't contribute.
	smallFileThreshold = 4096
	// smallFileSlackPct is the per-small-file fractional overhead
	// blended into the base slack. Empirical calibration: with
	// baseSlackPct=10 and a Debian-shaped tree where 80 % of files
	// are small, the combined effective slack is
	// 10 % + (80 % × smallFileSlackPct / 100) = 58 %, matching the
	// 1.45× apparent-to-image ratio observed at run 30656504195 (109 MB
	// ext4 for 75 MB Debian 12-slim apparent bytes). With no small
	// files, the formula degenerates to the legacy 10 %.
	smallFileSlackPct = 60
	// perAppSlackPct is the simple percentage-of-apparent slack used
	// by PaddedSizeMB / CheckCap. Kept conservative on purpose; the
	// per-app cap path rejects early for users shipping too much, and
	// per-app layers see fewer tiny files than base images (no
	// zoneinfo).
	perAppSlackPct = 10
	// ext4BlockBytes is the block size mkfs.ext4 gives app and full-rootfs
	// images. e2fsprogs 1.47's mke2fs.conf (the builders') no longer picks
	// 1 KiB blocks for small filesystems, so every image uses 4 KiB.
	ext4BlockBytes = 4096
	// ext4InodeBytes is mke2fs's default inode size.
	ext4InodeBytes = 256
	// blockHeadroomMB is the writable room BlockSizeMB keeps free beyond
	// the tree, the filesystem's metadata and any root-only reserve:
	// enough for guest boot's work directories (the ENOSPC regression had
	// 52 free blocks).
	blockHeadroomMB = 8
	// ext4ReservedPct is mke2fs's default root-only reserve, which
	// two-drive app layers keep (MkfsCommand).
	ext4ReservedPct = 5
	// inodeHeadroom is the inodes the block-accurate admission keeps free
	// beyond the tree: ext4's reserved inodes, lost+found, and room for
	// the workload to create files.
	inodeHeadroom = 1024
)

// DirSize returns the total apparent size in bytes of every regular file under
// root (following the tree, not counting directory entries themselves).
func DirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("rootfs: sizing %s: %w", root, err)
	}
	return total, nil
}

// SmallFileStats summarises a staging tree's file-size distribution for the
// BasePaddedSizeMB path. ContentBytes is the same total DirSize would
// compute; SmallRatio is the fraction of regular files under
// smallFileThreshold (0.0 for an empty tree, 1.0 for an entirely-small
// tree). The ratio drives the per-file slack overhead — see package doc
// for the calibration.
type SmallFileStats struct {
	ContentBytes int64
	SmallRatio   float64
	// AllocatedBytes is what the tree takes in whole ext4 blocks
	// (BlockTally): each regular file rounded up to ext4BlockBytes, long
	// symlinks, and directories by their entries. Unlike ContentBytes ×
	// slack, it charges a small file its block and a large file almost
	// nothing more. Zero when the caller did not tally the tree; the
	// block-accurate admission is then skipped.
	AllocatedBytes int64
	// Entries is the inodes the tree takes (BlockTally.Entries).
	Entries int64
}

// InspectStaging walks `root` once, returning the apparent-size total, the
// fraction of regular files below smallFileThreshold, and the block tally
// app and full-rootfs admission uses (AllocatedBytes, Entries). A file's
// hard links share one inode and its blocks, as mkfs.ext4 -d stores them;
// ContentBytes still counts every link, as DirSize does. Single-walk by
// design — the staging tree is one MkdirTemp removal away, and the cost is
// dwarfed by the mkfs.ext4 -d that follows.
func InspectStaging(root string) (SmallFileStats, error) {
	return inspectStaging(root, true)
}

// inspectBaseStaging is InspectStaging without the block tally: a shared
// base is sized by BasePaddedSizeMB alone, so it skips reading symlinks and
// recording directories it would not use.
func inspectBaseStaging(root string) (SmallFileStats, error) {
	return inspectStaging(root, false)
}

// fileIdentity is the device and inode of a hard-linked file.
type fileIdentity struct{ dev, ino uint64 }

func inspectStaging(root string, withTally bool) (SmallFileStats, error) {
	var stats SmallFileStats
	var total, small, n int64
	var tally BlockTally
	var linked map[fileIdentity]bool
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			if withTally {
				tally.Dir(rel)
			}
			return nil
		case !withTally && !d.Type().IsRegular():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			// path is inside the staging tree WalkDir is walking; the
			// link is read, never followed.
			target, err := os.Readlink(path) //nolint:forbidigo
			if err != nil {
				return err
			}
			tally.Symlink(rel, target)
			return nil
		case !d.Type().IsRegular():
			tally.Other(rel)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sz := info.Size()
		n++
		total += sz
		if withTally {
			tallyRegular(&tally, &linked, rel, info)
		}
		if sz < smallFileThreshold {
			small++
		}
		return nil
	})
	if err != nil {
		return SmallFileStats{}, fmt.Errorf("rootfs: inspect staging %s: %w", root, err)
	}
	stats.ContentBytes = total
	if withTally {
		stats.AllocatedBytes = tally.AllocatedBytes()
		stats.Entries = tally.Entries()
	}
	if n > 0 {
		stats.SmallRatio = float64(small) / float64(n)
	}
	return stats, nil
}

// tallyRegular records a regular file, or a hard link to one already
// recorded.
func tallyRegular(tally *BlockTally, linked *map[fileIdentity]bool, rel string, info fs.FileInfo) {
	key, ok := hardLinkKey(info)
	if !ok {
		tally.File(rel, info.Size())
		return
	}
	if *linked == nil {
		*linked = map[fileIdentity]bool{}
	}
	if (*linked)[key] {
		tally.Link(rel)
		return
	}
	(*linked)[key] = true
	tally.File(rel, info.Size())
}

// PaddedSizeMB computes the ext4 image size in whole MB for the given content
// size: content + max(perAppSlackPct%, slack floor), rounded up, floored at
// MinLayerMB. The slack covers ext4 metadata (inodes, journal, block
// bitmaps). Used by CheckCap (per-app layer cap); see package doc for the
// base-image equivalent (BasePaddedSizeMB).
func PaddedSizeMB(contentBytes int64) int {
	if contentBytes < 0 {
		contentBytes = 0
	}
	slack := contentBytes * int64(perAppSlackPct) / 100
	if floor := int64(appSlackFloorMB) * mib; slack < floor {
		slack = floor
	}
	total := contentBytes + slack
	sizeMB := int((total + mib - 1) / mib) // ceil to MB
	if sizeMB < MinLayerMB {
		sizeMB = MinLayerMB
	}
	return sizeMB
}

// BasePaddedSizeMB computes the ext4 image size in whole MB for a base
// image, given the staging tree's apparent total and small-file ratio
// (from InspectStaging). The slack blends a baseline (baseSlackPct)
// with a per-small-file overhead (smallFileSlackPct × smallRatio):
//
//	effectiveSlackPct = baseSlackPct + smallRatio × smallFileSlackPct
//
// floored at slackFloorMB. For all-big-file trees (smallRatio=0) this
// degenerates to the legacy 10 % slack; for a Debian 12-slim-shaped
// tree (smallRatio ≈ 0.8) it produces ~58 % overhead, matching the
// empirical 1.45× apparent-to-image ratio observed at run 30656504195
// (2026-07-31, base-debian-parent staging). The cap check (CheckCap)
// still rejects over-limit per-app layers; this helper is for the
// base staging path only.
func BasePaddedSizeMB(contentBytes int64, smallRatio float64) int {
	if contentBytes < 0 {
		contentBytes = 0
	}
	if smallRatio < 0 {
		smallRatio = 0
	}
	if smallRatio > 1 {
		smallRatio = 1
	}
	effectivePct := int64(baseSlackPct) + int64(float64(smallFileSlackPct)*smallRatio+0.5)
	slack := contentBytes * effectivePct / 100
	if floor := int64(slackFloorMB) * mib; slack < floor {
		slack = floor
	}
	total := contentBytes + slack
	sizeMB := int((total + mib - 1) / mib) // ceil to MB
	if sizeMB < MinLayerMB {
		sizeMB = MinLayerMB
	}
	return sizeMB
}

// CheckCap enforces the plan's app-layer cap against the padded image size. It
// returns an actionable *api.Problem (naming the cap and observed size) when the
// layer would exceed the cap — the deploy fails here, before any snapshot work.
func CheckCap(l api.Limits, contentBytes int64) (sizeMB int, err error) {
	sizeMB = PaddedSizeMB(contentBytes)
	if sizeMB > l.EphemeralDiskMaxMB() {
		return sizeMB, api.ErrAppLayerTooLarge(l, int64(sizeMB)*mib)
	}
	return sizeMB, nil
}

// CheckCapForStaging is the app-layer cap check for a fully materialized
// staging tree. Unlike CheckCap, it accounts for ext4's per-file block
// allocation when the tree contains many small runtime files (for example,
// Node's CA bundle and npm metadata). Using only apparent byte size can make
// mkfs.ext4 -d run out of blocks even though the nominal 10% app slack fits.
// This is the initial size estimate. App image publication can retry explicit
// filesystem allocation failures with more room, enforcing the same cap on
// every attempt and returning the completed image size.
func CheckCapForStaging(l api.Limits, stats SmallFileStats) (sizeMB int, err error) {
	return checkCapForStaging(l, stats, ext4ReservedPct)
}

// CheckCapForFullRootfsStaging is CheckCapForStaging for a full-rootfs
// image, which FullRootfsMkfsCommand builds without the root-only reserve.
func CheckCapForFullRootfsStaging(l api.Limits, stats SmallFileStats) (sizeMB int, err error) {
	return checkCapForStaging(l, stats, 0)
}

// checkCapForStaging admits a tree when the padded estimate or, for a tree
// that was tallied, the block-accurate one fits; reservedPct is the share
// of the image mkfs keeps for root.
func checkCapForStaging(l api.Limits, stats SmallFileStats, reservedPct int) (sizeMB int, err error) {
	capMB := l.EphemeralDiskMaxMB()
	// BasePaddedSizeMB protects trees dominated by small files. The app
	// estimate also keeps PaddedSizeMB's larger absolute slack floor so a
	// successfully populated image still has writable runtime headroom.
	padded := max(
		BasePaddedSizeMB(stats.ContentBytes, stats.SmallRatio),
		PaddedSizeMB(stats.ContentBytes),
	)
	if padded <= capMB {
		return padded, nil
	}
	// The padded estimate charges every byte the small-file slack, so a
	// tree whose bytes sit in one large binary beside many small files
	// reads far larger than it is: node:lts-alpine plus guest-init (a
	// 139 MB node binary, 1,583 small npm files) estimated 293 MB but fits
	// a 256 MB filesystem with 17.8 MB free (prod 2026-12-04: three Free
	// Dockerfile deploys refused at 297–299 MB). Both images are built at
	// capMB whatever this returns and mkfs refuses a tree that does not
	// fit, so a block-accurate estimate that fits admits the tree. It only
	// adds admissions: a tree the padded estimate admits stays admitted.
	// The block estimate needs the tree's tally: apparent bytes alone
	// undercount a tree of small files, so a caller that did not tally
	// gets the padded answer only.
	if stats.AllocatedBytes <= 0 {
		return padded, api.ErrAppLayerTooLarge(l, int64(padded)*mib)
	}
	blocks := BlockSizeMB(stats, capMB, reservedPct)
	if blocks <= capMB && stats.Entries+inodeHeadroom <= ext4InodeCount(capMB) {
		return blocks, nil
	}
	sizeMB = min(padded, blocks)
	return sizeMB, api.ErrAppLayerTooLarge(l, int64(sizeMB)*mib)
}

// BlockSizeMB is the size in whole MB a tree needs inside an ext4 image of
// fsMB: its files and directories in whole blocks, the filesystem's own
// metadata at that size, the reservedPct of it mkfs keeps for root, and
// blockHeadroomMB of writable room. The tally already rounds every file it
// counts up to whole blocks and counts a hard-linked file once, so it can
// sit below ContentBytes; stats without a tally fall back to ContentBytes.
func BlockSizeMB(stats SmallFileStats, fsMB, reservedPct int) int {
	allocated := stats.AllocatedBytes
	if allocated <= 0 {
		allocated = stats.ContentBytes
	}
	reserved := int64(max(fsMB, 0)) * mib * int64(reservedPct) / 100
	total := allocated + ext4MetadataBytes(fsMB) + reserved + int64(blockHeadroomMB)*mib
	return max(int((total+mib-1)/mib), MinLayerMB)
}

// ext4InodeCount is the inodes mkfs.ext4 gives an fsMB image at
// mke2fs.conf's inode_ratio.
func ext4InodeCount(fsMB int) int64 {
	return int64(max(fsMB, 0)) * mib / ext4InodeRatio(fsMB)
}

// ext4InodeRatio is mke2fs.conf's bytes per inode: 4 KiB for the "small"
// type (below 512 MB), else 16 KiB.
func ext4InodeRatio(fsMB int) int64 {
	if fsMB < 512 {
		return 4096
	}
	return 16384
}

// ext4MetadataBytes is what mkfs.ext4 (e2fsprogs 1.47 defaults) keeps for
// itself in an fsMB image: inode tables at mke2fs.conf's inode_ratio (4 KiB
// below 512 MB, the "small" type, else 16 KiB), the default journal, and
// 1/256 of the image for bitmaps and group descriptors. For 256 MB that is
// 16 + 16 + 1 MB; measured 2026-12-04, node:lts-alpine plus guest-init used
// 32.3 MB beyond its file blocks.
func ext4MetadataBytes(fsMB int) int64 {
	fs := int64(max(fsMB, 0)) * mib
	blocks := fs / ext4BlockBytes
	var journalBlocks int64 // ext2fs_default_journal_size
	switch {
	case blocks < 2048:
		journalBlocks = 0
	case blocks < 32768:
		journalBlocks = 1024
	case blocks < 256*1024:
		journalBlocks = 4096
	case blocks < 512*1024:
		journalBlocks = 8192
	case blocks < 4096*1024:
		journalBlocks = 16384
	default:
		journalBlocks = 32768
	}
	return fs/ext4InodeRatio(fsMB)*ext4InodeBytes + journalBlocks*ext4BlockBytes + fs/256
}

// BasePmemLabel is the volume label of a base that can boot as a pmem root
// (ADR-908): it was built with this release's guest-init, which finds its
// root on /dev/pmem0. vmmd attaches only bases with this label as pmem.
const BasePmemLabel = "faas-base-pmem"

// BaseMkfsCommand is MkfsCommand for a shared runtime base. Bases use
// 4 KiB blocks and a size that is a multiple of 2 MiB, so a node can attach
// them as a virtio-pmem root mounted with DAX (ADR-908): the kernel refuses
// DAX on any other block size, and Firecracker maps pmem in 2 MiB units.
// pmemReady stamps BasePmemLabel; pass it only when the build installed
// this release's guest-init.
func BaseMkfsCommand(stagingDir, outImage string, sizeMB int, pmemReady bool) []string {
	sizeMB += sizeMB % 2
	cmd := MkfsCommand(stagingDir, outImage, sizeMB)
	if pmemReady {
		cmd[3] = BasePmemLabel
	}
	return append(cmd[:2:2], append([]string{"-b", "4096"}, cmd[2:]...)...)
}

// FullRootfsMkfsCommand is MkfsCommand for a full-rootfs image, with no
// root-only block reserve (`-m 0`). mke2fs keeps 5% of a filesystem for
// root so system daemons can still write on a full disk; a full-rootfs
// image is one workload's root, and on a 256 MB image the reserve hid
// 12.8 MB from a non-root workload. Two-drive app layers, where guest-init
// and the overlay write beside the app, and shared bases keep MkfsCommand,
// so their bytes do not change.
func FullRootfsMkfsCommand(stagingDir, outImage string, sizeMB int) []string {
	cmd := MkfsCommand(stagingDir, outImage, sizeMB)
	return append(cmd[:2:2], append([]string{"-m", "0"}, cmd[2:]...)...)
}

// MkfsCommand builds the argv that creates a populated ext4 image from a staging
// directory WITHOUT mounting it — mke2fs's `-d` feature, so no root/loop device
// is needed (spec §4.6). `-F` forces creation over a non-block-device file.
func MkfsCommand(stagingDir, outImage string, sizeMB int) []string {
	return []string{
		"mkfs.ext4",
		"-F",
		"-L", "applayer",
		"-d", stagingDir,
		outImage,
		fmt.Sprintf("%dM", sizeMB),
	}
}
