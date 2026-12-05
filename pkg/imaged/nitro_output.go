package imaged

import (
	"archive/tar"
	pathpkg "path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// nitroOutputEntry reports whether a filtered /app entry belongs in a Nitro
// output app layer (ADR-20261129100000): the output tree, the directories
// above it, and package.json.
func nitroOutputEntry(name string) bool {
	prefix := sharedruntime.NitroOutputPrefix
	return name == "app" || name == "app/package.json" || name == prefix || strings.HasPrefix(name, prefix+"/")
}

// noteSize records a kept entry in keptSizes the way the staged tree will
// hold it: a later layer's file replaces an earlier one, a whiteout removes
// a file or a whole directory, an opaque whiteout removes what earlier
// layers put in its directory, and a hardlink is one more file of its
// target's size (rootfs.InspectStaging's ContentBytes counts every link;
// its block tally counts each inode once, and a further link as one more
// directory entry). Extraction replaces a file rather than writing through
// it, so a link made before its target was replaced keeps the old inode.
func (r *appLayerReport) noteSize(hdr *tar.Header) {
	if !r.trackSizes {
		return
	}
	if r.keptSizes == nil {
		r.keptSizes = map[string]keptFile{}
	}
	name := pathpkg.Clean(hdr.Name)
	dir, base := pathpkg.Split(name)
	dir = strings.TrimSuffix(dir, "/")
	switch {
	case base == ".wh..wh..opq":
		for kept, f := range r.keptSizes {
			if f.layer < r.layer && strings.HasPrefix(kept, dir+"/") {
				delete(r.keptSizes, kept)
			}
		}
	case strings.HasPrefix(base, ".wh."):
		gone := pathpkg.Join(dir, strings.TrimPrefix(base, ".wh."))
		for kept := range r.keptSizes {
			if kept == gone || strings.HasPrefix(kept, gone+"/") {
				delete(r.keptSizes, kept)
			}
		}
	case hdr.Typeflag == tar.TypeReg:
		r.inodes++
		r.keptSizes[name] = keptFile{size: hdr.Size, layer: r.layer, inode: r.inodes}
	case hdr.Typeflag == tar.TypeLink:
		if target, ok := r.keepName(hdr.Linkname); ok {
			if f, ok := r.keptSizes[pathpkg.Clean(target)]; ok {
				r.keptSizes[name] = keptFile{size: f.size, layer: r.layer, inode: f.inode}
			}
		}
	}
}

// appLayerReserveBytes and appLayerReserveEntries are what an app layer
// holds beyond the kept files and guest-init: the directories and small
// files above /app, in blocks and in inodes.
const (
	appLayerReserveBytes   = 4 << 20
	appLayerReserveEntries = 256
)

// overAppLayerCap reports whether the kept files, with guest-init, would be
// over the plan's app layer cap: the check rootfs.Build makes on the staged
// tree. Without a plan it reports false, so the layer ships as filtered.
func (s sharedRuntimeSplit) overAppLayerCap(r *appLayerReport) bool {
	if s.plan == "" || r == nil {
		return false
	}
	limitsFor := s.limitsFor
	if limitsFor == nil {
		limitsFor = api.LimitsFor
	}
	limits, ok := limitsFor(s.plan)
	if !ok {
		return false
	}
	files, small := int64(1), int64(0) // guest-init
	if s.guestInitBytes < 4096 {
		small++
	}
	bytes := s.guestInitBytes + appLayerReserveBytes
	// The same block tally InspectStaging makes of the staged tree, so the
	// split and the build admit the same layers.
	var tally rootfs.BlockTally
	tally.File("sbin/init", s.guestInitBytes)
	tallied := map[int]bool{}
	for name, f := range r.keptSizes {
		files++
		bytes += f.size
		if tallied[f.inode] {
			tally.Link(name)
		} else {
			tallied[f.inode] = true
			tally.File(name, f.size)
		}
		if f.size < 4096 {
			small++
		}
	}
	_, err := rootfs.CheckCapForStaging(limits, rootfs.SmallFileStats{
		ContentBytes:   bytes,
		SmallRatio:     float64(small) / float64(files),
		AllocatedBytes: tally.AllocatedBytes() + appLayerReserveBytes,
		Entries:        tally.Entries() + appLayerReserveEntries,
	})
	return err != nil
}
