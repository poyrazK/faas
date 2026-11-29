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

// noteSize records a kept entry's size in keptSizes. A whiteout removes the
// file it names, and a later layer's file replaces an earlier one.
func (r *appLayerReport) noteSize(hdr *tar.Header) {
	name := pathpkg.Clean(hdr.Name)
	if dir, base := pathpkg.Split(name); strings.HasPrefix(base, ".wh.") {
		if r.keptSizes != nil && base != ".wh..wh..opq" {
			delete(r.keptSizes, pathpkg.Join(dir, strings.TrimPrefix(base, ".wh.")))
		}
		return
	}
	if hdr.Typeflag != tar.TypeReg {
		return
	}
	if r.keptSizes == nil {
		r.keptSizes = map[string]int64{}
	}
	r.keptSizes[name] = hdr.Size
}

// appLayerLimitsFor is api.LimitsFor; tests set a small cap.
var appLayerLimitsFor = api.LimitsFor

// appLayerReserveBytes is what an app layer holds beyond the kept files and
// guest-init: the directories and small files above /app.
const appLayerReserveBytes = 4 << 20

// overAppLayerCap reports whether the kept files, with guest-init, would be
// over the plan's app layer cap: the check rootfs.Build makes on the staged
// tree. Without a plan it reports false, so the layer ships as filtered.
func (s sharedRuntimeSplit) overAppLayerCap(r *appLayerReport) bool {
	if s.plan == "" || r == nil {
		return false
	}
	limits, ok := appLayerLimitsFor(s.plan)
	if !ok {
		return false
	}
	files, small := int64(1), int64(0) // guest-init
	if s.guestInitBytes < 4096 {
		small++
	}
	bytes := s.guestInitBytes + appLayerReserveBytes
	for _, size := range r.keptSizes {
		files++
		bytes += size
		if size < 4096 {
			small++
		}
	}
	_, err := rootfs.CheckCapForStaging(limits, rootfs.SmallFileStats{ContentBytes: bytes, SmallRatio: float64(small) / float64(files)})
	return err != nil
}
