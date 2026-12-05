package api

// adr: 20261205152258

import (
	"regexp"
	"strings"
	"time"
)

// UpstreamBase is one popular public base image that imaged may keep as a
// shared read-only drive0 (ADR-20261205152258). A customer image whose layer
// chain starts with one of its indexed digests is stored as the layers above
// it, like an image built on a Gregale runner base, instead of a full rootfs.
type UpstreamBase struct {
	// Name is the catalog id. It is part of the drive0 storage key, so it is
	// short, lowercase and stable.
	Name string
	// Repository is the fully qualified public repository.
	Repository string
	// Tags are the moving tags imaged polls; every digest they point at is
	// indexed for UpstreamBaseIndexRetention after it was last seen.
	Tags []string
}

// UpstreamBaseCatalog is the curated list (owner decision 2026-12-05): the
// Node and Python images customers build on most. Only linux/amd64 is indexed.
var UpstreamBaseCatalog = []UpstreamBase{
	{Name: "node22-alpine", Repository: "docker.io/library/node", Tags: []string{"22-alpine"}},
	{Name: "node24-alpine", Repository: "docker.io/library/node", Tags: []string{"24-alpine", "lts-alpine"}},
	{Name: "python312-slim", Repository: "docker.io/library/python", Tags: []string{"3.12-slim"}},
	{Name: "python313-slim", Repository: "docker.io/library/python", Tags: []string{"3.13-slim"}},
}

const (
	// UpstreamBaseRuntimePrefix starts every upstream base runtime id, the
	// value deployments.runtime_base records and storagekey.BaseForArch maps
	// to base/<id>-<arch>.ext4.
	UpstreamBaseRuntimePrefix = "upstream-"
	// upstreamBaseDigestHexLen is how much of the selected manifest digest a
	// runtime id keeps: 96 bits, unique across a catalog of a few hundred
	// digests, short enough for keys and log lines.
	upstreamBaseDigestHexLen = 24
	// UpstreamBaseIndexRetention is how long a digest stays matchable after a
	// polled tag last pointed at it (owner decision 2026-12-05: ~90 days).
	UpstreamBaseIndexRetention = 90 * 24 * time.Hour
	// UpstreamBaseIndexRefresh is how often imaged polls the catalog tags.
	UpstreamBaseIndexRefresh = 6 * time.Hour
	// UpstreamBaseUnusedRetention is how long a staged upstream base no
	// deployment records is kept before imaged's GC removes it.
	UpstreamBaseUnusedRetention = 7 * 24 * time.Hour
)

var upstreamBaseRuntimeRE = regexp.MustCompile(`^upstream-([a-z0-9]+(?:-[a-z0-9]+)*)-([a-f0-9]{24})$`)

// UpstreamBaseRuntime is the runtime id of catalog entry name at the
// linux/amd64 manifest digest ("sha256:<hex>"), or "" when either is invalid.
func UpstreamBaseRuntime(name, digest string) string {
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hex) != 64 || UpstreamBaseByName(name) == nil {
		return ""
	}
	id := UpstreamBaseRuntimePrefix + name + "-" + hex[:upstreamBaseDigestHexLen]
	if !upstreamBaseRuntimeRE.MatchString(id) {
		return ""
	}
	return id
}

// ParseUpstreamBaseRuntime splits an upstream base runtime id into its
// catalog entry and digest prefix. ok is false for any other value, including
// an id whose entry has left the catalog: such a base is never staged again.
func ParseUpstreamBaseRuntime(runtime string) (base UpstreamBase, digestPrefix string, ok bool) {
	m := upstreamBaseRuntimeRE.FindStringSubmatch(runtime)
	if m == nil {
		return UpstreamBase{}, "", false
	}
	entry := UpstreamBaseByName(m[1])
	if entry == nil {
		return UpstreamBase{}, "", false
	}
	return *entry, m[2], true
}

// IsUpstreamBaseRuntime reports whether runtime names an upstream base by
// shape alone. Validation of stored rows uses it, so an id stays bootable
// after its catalog entry is removed; staging uses ParseUpstreamBaseRuntime.
func IsUpstreamBaseRuntime(runtime string) bool {
	return upstreamBaseRuntimeRE.MatchString(runtime)
}

// UpstreamBaseByName returns the catalog entry called name, or nil.
func UpstreamBaseByName(name string) *UpstreamBase {
	for i := range UpstreamBaseCatalog {
		if UpstreamBaseCatalog[i].Name == name {
			return &UpstreamBaseCatalog[i]
		}
	}
	return nil
}
