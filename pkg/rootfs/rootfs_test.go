// spec: §4.6
package rootfs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// --- tar helpers -----------------------------------------------------------

type entry struct {
	name     string
	body     string
	typeflag byte
	linkname string
	mode     int64
}

func gzLayer(t *testing.T, entries []entry) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: flag, Linkname: e.linkname}
		if e.mode != 0 {
			hdr.Mode = e.mode
		}
		if flag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if flag == tar.TypeDir {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if flag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

// --- layer application -----------------------------------------------------

func TestApplyLayerBasic(t *testing.T) {
	dst := t.TempDir()
	layer := gzLayer(t, []entry{
		{name: "app/", typeflag: tar.TypeDir},
		{name: "app/index.js", body: "console.log('hi')"},
		{name: "app/link", typeflag: tar.TypeSymlink, linkname: "index.js"},
	})
	if err := ApplyLayerGz(dst, layer); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "app", "index.js"))
	if err != nil || string(got) != "console.log('hi')" {
		t.Fatalf("file content = %q err=%v", got, err)
	}
	if fi, err := os.Lstat(filepath.Join(dst, "app", "link")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink not created: %v", err)
	}
}

func TestApplyLayerGzForAppDropsGuestRuntimeMountpoints(t *testing.T) {
	dst := t.TempDir()
	layer := gzLayer(t, []entry{
		{name: "proc/", typeflag: tar.TypeDir},
		{name: "proc/status", body: "builder view"},
		{name: "sys/", typeflag: tar.TypeDir},
		{name: "sys/kernel/value", body: "builder view"},
		{name: "dev/", typeflag: tar.TypeDir},
		{name: "dev/null", body: "not a device"},
		{name: "tmp/", typeflag: tar.TypeDir},
		{name: "tmp/cache", body: "not persistent"},
		{name: "app/server", body: "customer binary"},
		{name: "etc/mtab", typeflag: tar.TypeSymlink, linkname: "../proc/mounts"},
	})
	if err := applyLayerGzForApp(dst, layer, nil); err != nil {
		t.Fatalf("applyLayerGzForApp: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "app", "server")); err != nil || string(got) != "customer binary" {
		t.Fatalf("customer file = %q, err=%v", got, err)
	}
	for _, name := range []string{"proc", "sys", "dev", "tmp"} {
		if _, err := os.Lstat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Errorf("runtime mountpoint %q was materialized: err=%v", name, err)
		}
	}
	if info, err := os.Lstat(filepath.Join(dst, "etc", "mtab")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("non-runtime symlink was not preserved: info=%v err=%v", info, err)
	}
}

func TestApplyLayerStacking(t *testing.T) {
	dst := t.TempDir()
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: "f", body: "v1"}})); err != nil {
		t.Fatal(err)
	}
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: "f", body: "v2"}})); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "f"))
	if string(got) != "v2" {
		t.Errorf("upper layer should win: got %q", got)
	}
}

func TestApplyLayerWhiteout(t *testing.T) {
	dst := t.TempDir()
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: "a"}, {name: "b"}})); err != nil {
		t.Fatal(err)
	}
	// Upper layer whiteouts "a".
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: ".wh.a"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "a")); !os.IsNotExist(err) {
		t.Errorf("whiteout did not remove 'a': %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "b")); err != nil {
		t.Errorf("whiteout wrongly removed 'b': %v", err)
	}
}

func TestApplyLayerRejectsEmptyWhiteout(t *testing.T) {
	dst := t.TempDir()
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: ".wh."}})); err == nil {
		t.Fatal("empty whiteout should be rejected")
	}
}

// A ".wh..." entry passes the archive-name traversal guard as a literal
// basename, but stripping ".wh." leaves "..". It must be refused before it
// can delete the staging directory's parent (Codex finding, 2026-11-16).
func TestApplyLayerRejectsParentWhiteout(t *testing.T) {
	for _, name := range []string{".wh...", ".wh..", "sub/.wh...", "./.wh..."} {
		for _, preserve := range []bool{false, true} {
			parent := t.TempDir()
			sentinel := filepath.Join(parent, "shared-base")
			if err := os.WriteFile(sentinel, []byte("kernel"), 0o644); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(parent, "staging")
			if err := os.MkdirAll(filepath.Join(dst, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			var err error
			if preserve {
				var buf bytes.Buffer
				tw := tar.NewWriter(&buf)
				if werr := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg}); werr != nil {
					t.Fatal(werr)
				}
				if werr := tw.Close(); werr != nil {
					t.Fatal(werr)
				}
				err = ApplyLayerWithOverlayWhiteouts(dst, tar.NewReader(&buf))
			} else {
				err = ApplyLayerGz(dst, gzLayer(t, []entry{{name: name}}))
			}
			if err == nil {
				t.Errorf("%s (preserve=%v): whiteout of %q accepted", name, preserve, strings.TrimPrefix(filepath.Base(name), ".wh."))
			}
			if _, statErr := os.Stat(sentinel); statErr != nil {
				t.Fatalf("%s (preserve=%v): file beside staging was deleted: %v", name, preserve, statErr)
			}
			if _, statErr := os.Stat(filepath.Join(dst, "sub")); statErr != nil {
				t.Fatalf("%s (preserve=%v): staging subtree was deleted: %v", name, preserve, statErr)
			}
		}
	}
}

func TestValidateWhiteoutVictim(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", "a\x00b"} {
		if err := validateWhiteoutVictim(bad); err == nil {
			t.Errorf("validateWhiteoutVictim(%q) = nil, want error", bad)
		}
	}
	for _, good := range []string{"a", ".hidden", "...", "..a", "a\\b", ".wh.x"} {
		if err := validateWhiteoutVictim(good); err != nil {
			t.Errorf("validateWhiteoutVictim(%q) = %v, want nil", good, err)
		}
	}
}

func TestApplyLayerOpaqueWhiteout(t *testing.T) {
	dst := t.TempDir()
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{
		{name: "d/", typeflag: tar.TypeDir}, {name: "d/x"}, {name: "d/y"},
	})); err != nil {
		t.Fatal(err)
	}
	if err := ApplyLayerGz(dst, gzLayer(t, []entry{
		{name: "d/.wh..wh..opq"}, {name: "d/z", body: "new"},
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "d", "x")); !os.IsNotExist(err) {
		t.Error("opaque whiteout should have cleared d/x")
	}
	if _, err := os.Stat(filepath.Join(dst, "d", "z")); err != nil {
		t.Errorf("d/z from same layer should survive: %v", err)
	}
}

func TestApplyLayerRejectsPathEscape(t *testing.T) {
	dst := t.TempDir()
	for _, name := range []string{"../evil", "a/../../evil", "/abs/evil"} {
		err := ApplyLayerGz(dst, gzLayer(t, []entry{{name: name, body: "x"}}))
		if err == nil {
			t.Errorf("path %q should be rejected as escaping staging root", name)
		}
	}
	// Nothing should have been written outside dst.
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "evil")); !os.IsNotExist(err) {
		t.Error("an escaping entry wrote outside the staging root")
	}
}

// --- sizing / caps ---------------------------------------------------------

func TestPaddedSizeMB(t *testing.T) {
	if got := PaddedSizeMB(0); got != MinLayerMB {
		t.Errorf("empty content -> %d, want floor %d", got, MinLayerMB)
	}
	if got := PaddedSizeMB(100 * mib); got < 110 { // 100 + perAppSlackPct% slack
		t.Errorf("100MB content -> %d MB, want >= 110", got)
	}
	// Monotonic: more content never shrinks the image.
	prev := 0
	for c := int64(0); c <= 500*mib; c += 50 * mib {
		s := PaddedSizeMB(c)
		if s < prev {
			t.Fatalf("size not monotonic at %d bytes: %d < %d", c, s, prev)
		}
		prev = s
	}
}

func TestBasePaddedSizeMB(t *testing.T) {
	// Empty content still gets a floor — same as PaddedSizeMB.
	if got := BasePaddedSizeMB(0, 0); got != MinLayerMB {
		t.Errorf("empty content -> %d, want floor %d", got, MinLayerMB)
	}
	// Tree with NO small files: once percentage slack dominates both absolute
	// floors, BasePaddedSizeMB matches PaddedSizeMB (smallFileSlackPct
	// contributes 0 when smallRatio=0).
	for c := int64(200 * mib); c <= 500*mib; c += 50 * mib {
		legacy := PaddedSizeMB(c)
		new := BasePaddedSizeMB(c, 0)
		if legacy != new {
			t.Errorf("all-big-file tree: BasePaddedSizeMB(%d, 0) = %d, want %d (matches PaddedSizeMB)",
				c, new, legacy)
		}
	}
	// Tree with all-small files (smallRatio=1) — at the 76 MB
	// apparent-shape observed on the EX44 (run 30656504195,
	// 2026-07-31, base-debian-parent staging), BasePaddedSizeMB
	// must overshoot the empirical mkfs.ext4 -d floor (109 MB).
	// Empirical bisect at e2fsprogs 1.47.0 showed 109 MB passes and
	// 108 MB fails with "Could not allocate block in ext2 filesystem
	// while writing file 'Dakar'". 1 MB headroom protects against a
	// future mkfs rev tightening the bound.
	const debianApparentBytes = 75_518_000 // du -sb of debian:12-slim on Lima
	const empiricalMinMB = 109
	got := BasePaddedSizeMB(debianApparentBytes, 1)
	if got <= empiricalMinMB {
		t.Errorf("BasePaddedSizeMB(76 MB, all-small) = %d MB, want > %d MB (empirical mkfs -d floor at run 30656504195)",
			got, empiricalMinMB)
	}
	// Edge cases on smallRatio: clamped to [0, 1].
	if got := BasePaddedSizeMB(100*mib, -0.5); got != BasePaddedSizeMB(100*mib, 0) {
		t.Errorf("negative smallRatio should clamp to 0; got %d", got)
	}
	if got := BasePaddedSizeMB(100*mib, 2); got != BasePaddedSizeMB(100*mib, 1) {
		t.Errorf("smallRatio > 1 should clamp to 1; got %d", got)
	}
	// Monotonic in both arguments.
	prevContent := 0
	for c := int64(0); c <= 500*mib; c += 50 * mib {
		s := BasePaddedSizeMB(c, 0.8)
		if s < prevContent {
			t.Fatalf("not monotonic at c=%d: %d < %d", c, s, prevContent)
		}
		prevContent = s
	}
}

func TestCheckCapForStagingAccountsForSmallFiles(t *testing.T) {
	limits, ok := api.LimitsFor(api.PlanFree)
	if !ok {
		t.Fatal("free limits missing")
	}
	stats := SmallFileStats{ContentBytes: 76 * mib, SmallRatio: 1}
	sizeMB, err := CheckCapForStaging(limits, stats)
	if err != nil {
		t.Fatalf("CheckCapForStaging: %v", err)
	}
	if sizeMB <= PaddedSizeMB(stats.ContentBytes) {
		t.Fatalf("small-file-aware size %d MB did not exceed legacy size %d MB", sizeMB, PaddedSizeMB(stats.ContentBytes))
	}
}

func TestCheckCapForStagingKeepsWritableAppHeadroom(t *testing.T) {
	limits, ok := api.LimitsFor(api.PlanFree)
	if !ok {
		t.Fatal("free limits missing")
	}
	// This is the apparent size of the Go layer from the live ENOSPC
	// regression. The former 10%/4 MiB estimate produced a 30 MiB ext4 with
	// only 52 free blocks, which could not create /work during guest boot.
	const goFunctionBytes = 25_564_510
	sizeMB, err := CheckCapForStaging(limits, SmallFileStats{ContentBytes: goFunctionBytes})
	if err != nil {
		t.Fatal(err)
	}
	if sizeMB != 41 {
		t.Fatalf("Go function app image = %d MiB, want 41 MiB with runtime headroom", sizeMB)
	}
}

// A tree whose bytes sit in one large binary beside many small files reads
// far larger under the padded estimate than it is. node:lts-alpine plus
// guest-init (measured 2026-12-04 with e2fsprogs 1.47 at 4 KiB blocks:
// 199.8 MB in 2,488 files, 1,583 under 4 KiB, 206 MB in whole blocks)
// estimated 293 MB but fits a 256 MB image with 17.8 MB free; the
// block-accurate estimate admits it as a full-rootfs image on Free. A
// two-drive layer keeps mke2fs's 5% root reserve, so the same tree is
// refused there.
func TestCheckCapForStagingAdmitsLargeBinaryImages(t *testing.T) {
	limits := api.MustLimitsFor(api.PlanFree)
	stats := SmallFileStats{ContentBytes: 209_500_000, SmallRatio: 0.636, AllocatedBytes: 215_950_000, Entries: 3_422}
	if padded := max(BasePaddedSizeMB(stats.ContentBytes, stats.SmallRatio), PaddedSizeMB(stats.ContentBytes)); padded <= limits.EphemeralDiskMaxMB() {
		t.Fatalf("padded estimate %d MB already fits; the case no longer covers the gap", padded)
	}
	sizeMB, err := CheckCapForFullRootfsStaging(limits, stats)
	if err != nil {
		t.Fatalf("CheckCapForFullRootfsStaging: %v", err)
	}
	// 206 MB of blocks + 33 MB of ext4 metadata + 8 MB headroom.
	if sizeMB != 247 {
		t.Fatalf("sizeMB = %d, want 247", sizeMB)
	}
	// The same tree with 12.8 MB of root reserve on top no longer fits.
	if sizeMB, err := CheckCapForStaging(limits, stats); err == nil || sizeMB != 260 {
		t.Fatalf("two-drive: sizeMB = %d, err = %v, want a refusal at 260 MB", sizeMB, err)
	}
}

// A tree neither estimate fits is refused with the smaller of the two as
// the size it needs.
func TestCheckCapForStagingRefusesWithTheSmallerEstimate(t *testing.T) {
	limits := api.MustLimitsFor(api.PlanFree)
	stats := SmallFileStats{ContentBytes: 300 * mib, SmallRatio: 0.5, AllocatedBytes: 300 * mib, Entries: 100}
	sizeMB, err := CheckCapForFullRootfsStaging(limits, stats)
	if p := api.AsProblem(err); p == nil || p.Code != api.CodeAppLayerTooBig {
		t.Fatalf("err = %v, want %s", err, api.CodeAppLayerTooBig)
	}
	if want := BlockSizeMB(stats, limits.EphemeralDiskMaxMB(), 0); sizeMB != want || want != 300+33+8 {
		t.Fatalf("sizeMB = %d, want the block estimate %d (341)", sizeMB, want)
	}
}

// Without a tally (apparent bytes only, which undercount a tree of small
// files) only the padded estimate admits, so a caller that builds stats by
// hand cannot be more lenient than the build that walks the tree.
func TestCheckCapForStagingNeedsATallyForTheBlockEstimate(t *testing.T) {
	limits := api.MustLimitsFor(api.PlanFree)
	stats := SmallFileStats{ContentBytes: 200 * mib, SmallRatio: 0.9}
	sizeMB, err := CheckCapForFullRootfsStaging(limits, stats)
	if err == nil {
		t.Fatal("untallied stats were admitted by the block estimate")
	}
	if padded := max(BasePaddedSizeMB(stats.ContentBytes, stats.SmallRatio), PaddedSizeMB(stats.ContentBytes)); sizeMB != padded {
		t.Fatalf("sizeMB = %d, want the padded %d", sizeMB, padded)
	}
}

// A tree that fits by blocks but would leave the image almost out of
// inodes (65,536 at 256 MB) is not admitted by the block estimate.
func TestCheckCapForStagingKeepsInodeHeadroom(t *testing.T) {
	limits := api.MustLimitsFor(api.PlanFree)
	stats := SmallFileStats{ContentBytes: 200 * mib, SmallRatio: 0.9, AllocatedBytes: 180 * mib, Entries: 65_000}
	if _, err := CheckCapForFullRootfsStaging(limits, stats); err == nil {
		t.Fatal("a tree of 65,000 entries was admitted into a 65,536-inode image")
	}
	stats.Entries = 60_000
	if _, err := CheckCapForFullRootfsStaging(limits, stats); err != nil {
		t.Fatalf("60,000 entries: %v", err)
	}
}

// BlockTally charges a long symlink target a block and a directory the
// blocks its entries fill.
func TestBlockTally(t *testing.T) {
	var tally BlockTally
	tally.Symlink("bin/short", "busybox")
	tally.Symlink("bin/long", strings.Repeat("x", 60))
	// 200 entries of 20-byte names: 200 × 28 + 24 = 5,624 bytes, two
	// leaves of a 3 KiB fill under an htree root.
	for i := range 200 {
		tally.File(fmt.Sprintf("lib/%020d", i), 1)
	}
	// root, bin, lib, 2 links, 200 files.
	if got := tally.Entries(); got != 205 {
		t.Fatalf("Entries = %d, want 205", got)
	}
	// long symlink 1 + files 200 + root 1 + bin 1 + lib (1 + 2) blocks.
	if want := int64(1+200+1+1+3) * 4096; tally.AllocatedBytes() != want {
		t.Fatalf("AllocatedBytes = %d blocks, want %d", tally.AllocatedBytes()/4096, want/4096)
	}
}

// A hard link adds a directory entry and no inode or blocks.
func TestBlockTallyLink(t *testing.T) {
	var tally BlockTally
	tally.File("a/f", 8192)
	tally.Link("b/f-link")
	// root, a, b, f.
	if got := tally.Entries(); got != 4 {
		t.Fatalf("Entries = %d, want 4", got)
	}
	// f 2 blocks + root, a, b one each.
	if want := int64(2+3) * 4096; tally.AllocatedBytes() != want {
		t.Fatalf("AllocatedBytes = %d blocks, want %d", tally.AllocatedBytes()/4096, want/4096)
	}
}

// Past the leaves an htree root indexes, a second level of index blocks
// sits between the root and the leaves.
func TestDirBlocks(t *testing.T) {
	for _, tc := range []struct{ bytes, want int64 }{
		{24, 1},
		{4096, 1},
		{4097, 1 + 2},
		{dxRootLimit * 3072, 1 + dxRootLimit},
		{600 * 3072, 1 + 600 + 2}, // 600 leaves over 383 per index block
	} {
		if got := dirBlocks(tc.bytes); got != tc.want {
			t.Errorf("dirBlocks(%d) = %d, want %d", tc.bytes, got, tc.want)
		}
	}
}

func TestExt4MetadataBytesMatchesMke2fsDefaults(t *testing.T) {
	for _, tc := range []struct{ fsMB, wantMB int64 }{
		{256, 16 + 16 + 1},  // inode_ratio 4 KiB ("small"), 16 MiB journal
		{512, 8 + 16 + 2},   // inode_ratio 16 KiB, 16 MiB journal
		{2048, 32 + 64 + 8}, // 64 MiB journal
	} {
		if got := ext4MetadataBytes(int(tc.fsMB)); got != tc.wantMB*mib {
			t.Errorf("ext4MetadataBytes(%d) = %d MiB, want %d", tc.fsMB, got/mib, tc.wantMB)
		}
	}
}

// InspectStaging charges each file its whole blocks and each directory one.
func TestInspectStagingAllocatedBytes(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"a": 1, "d/b": 5000, "d/c": 8192} {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := InspectStaging(root)
	if err != nil {
		t.Fatal(err)
	}
	// root + d, then a 1 B file (1 block), 5000 B (2), 8192 B (2).
	if want := int64(2*4096 + 4096 + 2*4096 + 2*4096); stats.AllocatedBytes != want {
		t.Fatalf("AllocatedBytes = %d, want %d", stats.AllocatedBytes, want)
	}
	if stats.Entries != 5 {
		t.Fatalf("Entries = %d, want 5", stats.Entries)
	}
	if stats.ContentBytes != 1+5000+8192 {
		t.Fatalf("ContentBytes = %d", stats.ContentBytes)
	}
}

// A file's hard links share its inode and blocks, as mkfs.ext4 -d stores
// them; ContentBytes still counts each link, as DirSize does.
func TestInspectStagingHardLinks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "a"), filepath.Join(root, "d", "a2")); err != nil {
		t.Fatal(err)
	}
	stats, err := InspectStaging(root)
	if err != nil {
		t.Fatal(err)
	}
	// root + d, then a's 2 blocks once.
	if want := int64(2*4096 + 2*4096); stats.AllocatedBytes != want {
		t.Fatalf("AllocatedBytes = %d, want %d", stats.AllocatedBytes, want)
	}
	if stats.Entries != 3 {
		t.Fatalf("Entries = %d, want 3", stats.Entries)
	}
	if stats.ContentBytes != 2*8192 {
		t.Fatalf("ContentBytes = %d, want %d", stats.ContentBytes, 2*8192)
	}
	base, err := inspectBaseStaging(root)
	if err != nil {
		t.Fatal(err)
	}
	if base.AllocatedBytes != 0 || base.Entries != 0 || base.ContentBytes != stats.ContentBytes || base.SmallRatio != stats.SmallRatio {
		t.Fatalf("inspectBaseStaging = %+v, want %+v without the tally", base, stats)
	}
}

func TestInspectStaging(t *testing.T) {
	root := t.TempDir()
	must := func(p string, body []byte) {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("a/big1", bytes.Repeat([]byte{0}, 8192))    // 8 KB — at threshold
	must("a/big2", bytes.Repeat([]byte{0}, 16*1024)) // 16 KB — big
	must("a/small1", bytes.Repeat([]byte{0}, 100))   // 100 B — small
	must("a/small2", []byte("hi"))                   // 2 B — small
	if err := os.MkdirAll(filepath.Join(root, "a/empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	stats, err := InspectStaging(root)
	if err != nil {
		t.Fatalf("InspectStaging: %v", err)
	}
	// 8192 + 16*1024 + 100 + 2 = 24_678 bytes apparent.
	if want := int64(24_678); stats.ContentBytes != want {
		t.Errorf("ContentBytes = %d, want %d", stats.ContentBytes, want)
	}
	// 4 regular files: 2 below threshold (100, 2), 2 at-or-above (8192,
	// 16384). smallRatio = 2/4 = 0.5.
	if want := 0.5; stats.SmallRatio != want {
		t.Errorf("SmallRatio = %f, want %f", stats.SmallRatio, want)
	}
}

func TestCheckCapEnforcesPlanLimit(t *testing.T) {
	free := api.MustLimitsFor(api.PlanFree) // 256 MB cap
	if _, err := CheckCap(free, 10*mib); err != nil {
		t.Errorf("small app under Free cap should pass: %v", err)
	}
	_, err := CheckCap(free, 400*mib)
	if err == nil {
		t.Fatal("400 MB app should exceed Free 256 MB cap")
	}
	var prob *api.Problem
	if !errors.As(err, &prob) || prob.Code != api.CodeAppLayerTooBig {
		t.Errorf("expected app_layer_too_large problem, got %v", err)
	}
}

// --- full build ------------------------------------------------------------

type fakeRunner struct{ argv []string }

func (f *fakeRunner) Run(_ context.Context, argv []string) error { f.argv = argv; return nil }

// mkfsFakeRunner mimics mkfs.ext4's behaviour for tests that need the
// Storage-Put path to observe non-empty bytes. It writes a fixed
// payload to the path mkfs argv's "outImage" arg points at, so the
// downstream Storage.Put copies real bytes through.
//
// Production wiring uses wire.ExecRunner{}.Run with the real mkfs
// binary; this fake exists so unit tests don't require e2fsprogs.
type mkfsFakeRunner struct {
	fill []byte
	argv []string
}

func (f *mkfsFakeRunner) Run(_ context.Context, argv []string) error {
	f.argv = argv
	// Mkfs argv is {mkfs.ext4, -F, -L, label, -d, staging, outImage, sizeM}.
	// outImage is the second-to-last arg.
	out := argv[len(argv)-2]
	return os.WriteFile(out, f.fill, 0o644)
}

func TestBuildProducesSizedLayer(t *testing.T) {
	// A fake guest-init binary on disk.
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, bytes.Repeat([]byte{0}, 1024), 0o755); err != nil {
		t.Fatal(err)
	}
	run := &mkfsFakeRunner{fill: []byte("FAKE-EXT4")}
	b := NewBuilder(run)
	be := newTestStorage(t)

	res, err := b.Build(context.Background(), BuildInput{
		Layers: []io.Reader{gzLayer(t, []entry{
			{name: "app/", typeflag: tar.TypeDir},
			{name: "app/server.js", body: "require('http')"},
		})},
		Manifest:      api.AppManifest{Entrypoint: []string{"node", "app/server.js"}},
		GuestInitPath: gi,
		Plan:          api.PlanFree,
		Storage:       be,
		StorageKey:    "apps/slug/dep.ext4",
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if res.SizeMB < MinLayerMB {
		t.Errorf("size %d below floor", res.SizeMB)
	}
	if run.argv[0] != "mkfs.ext4" {
		t.Errorf("expected mkfs.ext4, got %v", run.argv)
	}
	// The Storage path mkfs-es into a tmp file, NOT directly to OutImage;
	// the published key is what callers observe. Storage must hold the
	// produced ext4 at the requested key.
	if _, err := be.Get(context.Background(), "apps/slug/dep.ext4"); err != nil {
		t.Fatalf("storage Get after build: %v", err)
	}
}

func TestBuildReportsFunctionRunnerDigest(t *testing.T) {
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := []byte("function runner bytes")
	runnerPath := filepath.Join(t.TempDir(), "faas-runner")
	if err := os.WriteFile(runnerPath, runner, 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := NewBuilder(&mkfsFakeRunner{fill: []byte("FAKE-EXT4")}).Build(context.Background(), BuildInput{
		Manifest:           api.AppManifest{Entrypoint: []string{"/usr/local/bin/faas-runner"}},
		GuestInitPath:      gi,
		FunctionRunnerPath: runnerPath,
		Plan:               api.PlanFree,
		Storage:            newTestStorage(t),
		StorageKey:         "apps/slug/function.ext4",
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	sum := sha256.Sum256(runner)
	want := "sha256:" + hex.EncodeToString(sum[:])
	if res.RunnerDigest != want {
		t.Fatalf("RunnerDigest = %q, want %q", res.RunnerDigest, want)
	}
}

func TestBuildRejectsOversizeApp(t *testing.T) {
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, []byte{0}, 0o755); err != nil {
		t.Fatal(err)
	}
	// A layer bigger than the cap. Free's production cap is 256 MB; the
	// check is size-agnostic, so shrink it to 1 MiB and overshoot with 2 MiB
	// instead of gzipping and unpacking 300 MiB per run.
	withAppLayerCapMB(t, api.PlanFree, 1)
	big := make([]byte, 2*mib)
	run := &fakeRunner{}
	b := NewBuilder(run)
	_, err := b.Build(context.Background(), BuildInput{
		Layers:        []io.Reader{gzLayer(t, []entry{{name: "blob", body: string(big)}})},
		Manifest:      api.AppManifest{Entrypoint: []string{"x"}},
		GuestInitPath: gi,
		Plan:          api.PlanFree,
		Storage:       newTestStorage(t),
		StorageKey:    "apps/slug/dep.ext4",
	})
	if err == nil {
		t.Fatal("oversize app should fail the build")
	}
	if run.argv != nil {
		t.Error("mkfs must not run when the cap check fails")
	}
}

func TestBuildInjectsManifestAndInit(t *testing.T) {
	// Verify injection by intercepting the staging dir via a runner that reads
	// the mkfs `-d <dir>` argument.
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}

	var staging string
	capture := runnerFunc(func(_ context.Context, argv []string) error {
		for i, a := range argv {
			if a == "-d" && i+1 < len(argv) {
				staging = argv[i+1]
			}
		}
		// Read injected files before Build's deferred cleanup removes them.
		manifest, err := os.ReadFile(filepath.Join(staging, "upper", "etc", "faas", "app.json"))
		if err != nil {
			t.Errorf("app.json not injected: %v", err)
		}
		if !bytes.Contains(manifest, []byte(`"node"`)) {
			t.Errorf("manifest missing entrypoint: %s", manifest)
		}
		init, err := os.ReadFile(filepath.Join(staging, "upper", "sbin", "init"))
		if err != nil || string(init) != "INIT" {
			t.Errorf("guest-init not injected as /sbin/init: %v", err)
		}
		passwdTable, err := os.ReadFile(filepath.Join(staging, "upper", "etc", "faas", "app_passwd"))
		if err != nil {
			t.Errorf("optimized app_passwd not injected: %v", err)
		} else if !bytes.Contains(passwdTable, []byte("nonroot")) {
			t.Errorf("optimized app_passwd missing nonroot entry: %x", passwdTable)
		}
		return os.WriteFile(argv[len(argv)-2], []byte("FAKE-EXT4"), 0o644)
	})

	b := NewBuilder(capture)
	_, err := b.Build(context.Background(), BuildInput{
		Layers: []io.Reader{gzLayer(t, []entry{
			{name: "etc/", typeflag: tar.TypeDir},
			{name: "etc/passwd", body: "root:x:0:0:root:/root:/sbin/nologin\nnonroot:x:65532:65532:nonroot:/home/nonroot:/sbin/nologin\n"},
			{name: "x", body: "y"},
		})},
		Manifest:      api.AppManifest{Entrypoint: []string{"node", "x"}, User: "nonroot", WorkingDir: "/home/nonroot"},
		GuestInitPath: gi,
		Plan:          api.PlanHobby,
		Storage:       newTestStorage(t),
		StorageKey:    "apps/slug/dep.ext4",
	})
	if err != nil {
		t.Fatal(err)
	}
}

type runnerFunc func(context.Context, []string) error

func (f runnerFunc) Run(ctx context.Context, argv []string) error { return f(ctx, argv) }
