package agentcontext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrNotFound is what a Lookup returns for a package or version the
// owner does not have.
var ErrNotFound = errors.New("agentcontext: not found")

// FileInfo is a stored file's metadata, without its bytes.
type FileInfo = api.AgentContextFile

// Infos returns the bundle's files as metadata.
func (b Bundle) Infos() []FileInfo {
	out := make([]FileInfo, len(b.Files))
	for i, f := range b.Files {
		out[i] = FileInfo{Path: f.Path, SHA256: f.SHA256, Size: len(f.Data), Tokens: f.Tokens, Title: f.Title, Description: f.Description}
	}
	return out
}

// VersionInfo is one stored package version as resolution needs it.
type VersionInfo struct {
	Name     string
	Version  int
	Manifest Manifest
	Files    []FileInfo
}

// Lookup finds a package version of the same owner. A Ref with Version 0
// asks for the live version.
type Lookup func(Ref) (VersionInfo, error)

// ResolvedPackage is one exact package version in a resolution.
type ResolvedPackage = api.AgentContextPackageRef

// ResolvedFile is one file of a resolution, with the package that supplies it.
type ResolvedFile = api.AgentContextResolvedFile

// Resolution is a package and its dependencies pinned to exact versions,
// with the merged file list (ADR-20261218233807 §1). Packages are in
// resolution order: dependencies before the packages that require them, the
// root last. Files are sorted by path.
type Resolution struct {
	Root     ResolvedPackage   `json:"root"`
	Packages []ResolvedPackage `json:"packages"`
	Files    []ResolvedFile    `json:"files"`
	Digest   string            `json:"digest"`
}

// Resolve walks root's requires to exact versions and merges the files.
func Resolve(root VersionInfo, lookup Lookup) (Resolution, error) {
	r := resolver{lookup: lookup, chosen: map[string]VersionInfo{}, state: map[string]int{}}
	if err := r.visit(root, 0, nil); err != nil {
		return Resolution{}, err
	}
	res := Resolution{Root: ResolvedPackage{Name: root.Name, Version: root.Version}}
	for _, v := range r.order {
		res.Packages = append(res.Packages, ResolvedPackage{Name: v.Name, Version: v.Version})
	}
	owners := map[string][]ResolvedFile{}
	for _, v := range r.order {
		pinned := PinnedGlobs(v.Manifest)
		for _, f := range v.Files {
			owners[f.Path] = append(owners[f.Path], ResolvedFile{AgentContextFile: f, Package: v.Name, Version: v.Version, Pinned: MatchAny(pinned, f.Path)})
		}
	}
	for p, list := range owners {
		if len(list) == 1 {
			res.Files = append(res.Files, list[0])
			continue
		}
		if !MatchAny(root.Manifest.Overrides, p) {
			return Resolution{}, problem("agent_context_path_conflict", p, "%s is supplied by both %s@%d and %s@%d; list it under overrides in %s to replace it",
				p, list[0].Package, list[0].Version, list[1].Package, list[1].Version, root.Name)
		}
		supplied := false
		for _, f := range list {
			if f.Package == root.Name {
				res.Files, supplied = append(res.Files, f), true
			}
		}
		if !supplied {
			// An override replaces the path with the root's own file; with
			// none, keeping no file would drop the path without a word.
			return Resolution{}, problem("agent_context_path_conflict", p, "%s is supplied by both %s@%d and %s@%d and listed under overrides, but %s has no file at that path to replace them with",
				p, list[0].Package, list[0].Version, list[1].Package, list[1].Version, root.Name)
		}
	}
	sort.Slice(res.Files, func(i, j int) bool { return res.Files[i].Path < res.Files[j].Path })
	res.Digest = resolutionDigest(res)
	return res, nil
}

type resolver struct {
	lookup Lookup
	chosen map[string]VersionInfo
	state  map[string]int // 1 visiting, 2 done
	order  []VersionInfo
}

func (r *resolver) visit(v VersionInfo, depth int, stack []string) error {
	stack = append(stack, fmt.Sprintf("%s@%d", v.Name, v.Version))
	if prev, ok := r.chosen[v.Name]; ok {
		if prev.Version != v.Version {
			return problem("agent_context_version_conflict", "", "%s is required at both version %d and version %d (%s)", v.Name, prev.Version, v.Version, strings.Join(stack, " → "))
		}
		if r.state[v.Name] == 1 {
			return problem("agent_context_cycle", "", "requires form a cycle: %s", strings.Join(stack, " → "))
		}
		return nil
	}
	if depth > api.AgentContextResolutionDepthMax {
		return problem("agent_context_too_deep", "", "requires nest deeper than %d (%s)", api.AgentContextResolutionDepthMax, strings.Join(stack, " → "))
	}
	if len(r.chosen) >= api.AgentContextResolutionPackagesMax {
		return problem("agent_context_too_many_packages", "", "a resolution holds at most %d packages", api.AgentContextResolutionPackagesMax)
	}
	r.chosen[v.Name] = v
	r.state[v.Name] = 1
	for _, s := range v.Manifest.Requires {
		ref, err := ParseRef(s)
		if err != nil {
			return err
		}
		if r.state[ref.Name] == 1 {
			return problem("agent_context_cycle", "", "requires form a cycle: %s → %s", strings.Join(stack, " → "), ref)
		}
		dep, err := r.lookup(ref)
		if errors.Is(err, ErrNotFound) {
			return problem("agent_context_dependency_not_found", "", "%s requires %s, which does not exist or has no live version", v.Name, ref)
		}
		if err != nil {
			return err
		}
		if err := r.visit(dep, depth+1, stack); err != nil {
			return err
		}
	}
	r.state[v.Name] = 2
	r.order = append(r.order, v)
	return nil
}

func resolutionDigest(res Resolution) string {
	type entry struct {
		Path    string `json:"p"`
		Package string `json:"k"`
		Version int    `json:"v"`
		SHA256  string `json:"h"`
		Pinned  bool   `json:"n"`
	}
	files := make([]entry, len(res.Files))
	for i, f := range res.Files {
		files[i] = entry{f.Path, f.Package, f.Version, f.SHA256, f.Pinned}
	}
	raw, _ := json.Marshal(struct {
		Packages []ResolvedPackage `json:"packages"`
		Files    []entry           `json:"files"`
	}{res.Packages, files})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// MatchAny reports whether p matches any glob. A glob is a slash path whose
// segments follow path.Match; a "**" segment matches any number of
// segments, none included.
func MatchAny(globs []string, p string) bool {
	for _, g := range globs {
		if matchSegments(strings.Split(g, "/"), strings.Split(p, "/")) {
			return true
		}
	}
	return false
}

func matchSegments(glob, segs []string) bool {
	for len(glob) > 0 {
		if glob[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegments(glob[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, err := path.Match(glob[0], segs[0]); err != nil || !ok {
			return false
		}
		glob, segs = glob[1:], segs[1:]
	}
	return len(segs) == 0
}
