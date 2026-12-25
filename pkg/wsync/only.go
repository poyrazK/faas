package wsync

import (
	"slices"
	"strings"
)

// Selection picks the paths a sync may change (ADR-20261218140941 amendment
// 15): each a file, or a directory with everything under it. A nil Selection
// picks every path.
type Selection []Selected

// Selected is one picked path. Version, when set, is the sandbox's version
// of the file that was reviewed.
type Selected struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

// Has reports whether p is picked. The copy keep-both makes of a picked
// path is too.
func (s Selection) Has(p string) bool {
	if s == nil {
		return true
	}
	in := func(p string) bool {
		return slices.ContainsFunc(s, func(o Selected) bool {
			return o.Path == "." || p == o.Path || strings.HasPrefix(p, o.Path+"/")
		})
	}
	return in(p) || in(strings.TrimSuffix(p, ConflictCopySuffix))
}

// ChangedSince are the picked paths whose sandbox version is no longer the
// reviewed one.
func (s Selection) ChangedSince(remote Index) []string {
	var out []string
	for _, o := range s {
		if o.Version != "" && remote.get(o.Path).Version() != o.Version {
			out = append(out, o.Path)
		}
	}
	return out
}

// LeftOut are the paths a selection did not pick that differ. Agreed counts
// those the last sync agreed on, which a narrowed plan takes for in sync.
type LeftOut struct {
	Paths  []string
	Agreed int
}

// Narrow answers both sides' manifests with every path that is not picked as
// it was after the last sync, so that a plan leaves it alone and NextBase
// still sees it as changed.
func (s Selection) Narrow(base, local, remote Index) (l, r Index, out LeftOut) {
	if s == nil {
		return local, remote, out
	}
	l, r = Index{}, Index{}
	for _, p := range unionPaths(base, local, remote) {
		if s.Has(p) {
			if e, ok := local[p]; ok {
				l[p] = e
			}
			if e, ok := remote[p]; ok {
				r[p] = e
			}
			continue
		}
		b, agreed := base[p]
		if agreed {
			l[p], r[p] = b, b
		}
		if local.get(p).Version() != remote.get(p).Version() {
			out.Paths = append(out.Paths, p)
			if agreed {
				out.Agreed++
			}
		}
	}
	return l, r, out
}
