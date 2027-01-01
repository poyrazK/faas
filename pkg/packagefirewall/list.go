package packagefirewall

import (
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// Advisory is one malicious-package report, cut down to what a check needs.
type Advisory struct {
	ID       string     `json:"id"`
	Modified time.Time  `json:"m"`
	Packages []Affected `json:"p"`
}

// Affected is the versions of one package an advisory names.
type Affected struct {
	Ecosystem Ecosystem `json:"e"`
	Name      string    `json:"n"`
	// All is every version, published or to come.
	All      bool     `json:"a,omitempty"`
	Versions []string `json:"v,omitempty"`
	// Ranges are npm version ranges.
	Ranges []Range `json:"r,omitempty"`
}

// Range is the versions from Introduced up to, not including, Fixed, or up to
// and including Last. An empty bound is open.
type Range struct {
	Introduced string `json:"i,omitempty"`
	Fixed      string `json:"f,omitempty"`
	Last       string `json:"l,omitempty"`
}

func (r Range) holds(version string) bool {
	v := "v" + version
	if !semver.IsValid(v) {
		return false
	}
	return (r.Introduced == "" || semver.Compare(v, "v"+r.Introduced) >= 0) &&
		(r.Fixed == "" || semver.Compare(v, "v"+r.Fixed) < 0) &&
		(r.Last == "" || semver.Compare(v, "v"+r.Last) <= 0)
}

type listed struct {
	id       string
	all      bool
	versions map[string]bool
	ranges   []Range
}

// List is the malware list, ready to ask. It never changes once made.
type List struct {
	pkgs map[string][]listed
	// Updated is when the list was last known to match its source.
	Updated time.Time
}

// NewList indexes advisories.
func NewList(advisories []Advisory, updated time.Time) *List {
	l := &List{pkgs: make(map[string][]listed, len(advisories)), Updated: updated}
	for _, a := range advisories {
		l.add(a)
	}
	return l
}

func (l *List) add(a Advisory) {
	for _, p := range a.Packages {
		e := listed{id: a.ID, all: p.All, ranges: p.Ranges}
		if len(p.Versions) > 0 {
			e.versions = make(map[string]bool, len(p.Versions))
			for _, v := range p.Versions {
				e.versions[normalizeVersion(p.Ecosystem, v)] = true
			}
		}
		name := p.Name
		if p.Ecosystem == PyPI {
			name = normalizePyPIName(name)
		}
		k := pkgKey(p.Ecosystem, name)
		l.pkgs[k] = append(l.pkgs[k], e)
	}
}

// Len is how many packages the list names.
func (l *List) Len() int {
	if l == nil {
		return 0
	}
	return len(l.pkgs)
}

// names reports whether any version of the package is listed.
func (l *List) names(eco Ecosystem, name string) bool {
	return l != nil && len(l.pkgs[pkgKey(eco, name)]) > 0
}

// find is the advisory that lists a version; version "" asks for one that
// lists every version.
func (l *List) find(eco Ecosystem, name, version string) (string, bool) {
	if l == nil {
		return "", false
	}
	version = strings.TrimSpace(version)
	for _, e := range l.pkgs[pkgKey(eco, name)] {
		if e.all {
			return e.id, true
		}
		if version == "" {
			continue
		}
		v := normalizeVersion(eco, version)
		if e.versions[v] {
			return e.id, true
		}
		for _, r := range e.ranges {
			if r.holds(v) {
				return e.id, true
			}
		}
	}
	return "", false
}
