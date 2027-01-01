package agentcontext

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Packages that follow a branch (ADR-20261218233807 amendment 10): reading a
// package from a repository's tree, and describing what a pull request
// changes in it.

// Kinds of tree a repository can hold.
const (
	TreePackage = "package"
	TreeImport  = "import"
)

// NormalizeGitSource checks and completes a git source declaration.
func NormalizeGitSource(req api.PutAgentContextGitSourceRequest) (api.PutAgentContextGitSourceRequest, error) {
	req.Repository, req.Branch, req.Path = strings.TrimSpace(req.Repository), strings.TrimSpace(req.Branch), strings.Trim(strings.TrimSpace(req.Path), "/")
	if req.Branch == "" {
		req.Branch = "main"
	}
	if req.Path == "." {
		req.Path = ""
	}
	if !api.ValidAgentRepository(req.Repository) {
		return req, problem("agent_context_invalid_source", "", "repository must be a GitHub repository as owner/name")
	}
	if !branchPattern.MatchString(req.Branch) || strings.Contains(req.Branch, "..") || strings.HasPrefix(req.Branch, "/") || strings.HasSuffix(req.Branch, "/") {
		return req, problem("agent_context_invalid_source", "", "branch %q is not a branch name", req.Branch)
	}
	if req.InstallationID < 0 {
		return req, problem("agent_context_invalid_source", "", "installation_id must be a GitHub installation ID, or omitted")
	}
	if req.Path != "" {
		p, ok := cleanRelative(req.Path)
		if !ok {
			return req, problem("agent_context_invalid_source", "", "path %q must be a relative path inside the repository", req.Path)
		}
		req.Path = p
	}
	return req, nil
}

// Tree is a package read from a repository's tree. Reads are the files an
// import looked up beyond those ImportCandidate names. Sources says where the
// tree keeps each file of the bundle.
type Tree struct {
	Bundle  Bundle
	Kind    string
	Reads   []string
	Sources map[string]SourceFile
}

// ReadTree reads fsys as package name. A tree with a manifest is the
// package, read as `package push` packs a directory; any other has its
// agent instructions imported. Kind and Reads are set on an error too.
func ReadTree(name string, fsys fs.FS) (Tree, error) {
	manifest, err := fs.ReadFile(fsys, ManifestPath)
	if err != nil {
		im, err := ImportRepository(fsys, ImportOptions{Name: name})
		out := Tree{Bundle: im.Bundle, Kind: TreeImport, Reads: im.Reads, Sources: map[string]SourceFile{}}
		for _, f := range im.Files {
			src := SourceFile{Path: f.Source}
			for _, p := range im.Copies[f.Source] {
				src.Copies = append(src.Copies, SourceFile{Path: p})
			}
			out.Sources[f.Path] = src
		}
		return out, err
	}
	b, err := readPackageTree(name, fsys, manifest)
	out := Tree{Bundle: b, Kind: TreePackage, Sources: map[string]SourceFile{}}
	for _, f := range b.Files {
		out.Sources[f.Path] = SourceFile{Path: f.Path}
	}
	return out, err
}

func readPackageTree(name string, fsys fs.FS, manifest []byte) (Bundle, error) {
	m, err := parseManifest(name, manifest)
	if err != nil {
		return Bundle{}, err
	}
	var files []File
	total := int64(len(manifest))
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case p == "." || p == ManifestPath:
			return nil
		case strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return problem("agent_context_invalid_path", p, "%s is not a regular file; links and devices are not allowed", p)
		}
		clean, err := cleanPath(p)
		if err != nil {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return problem("agent_context_binary_file", p, "%s is not UTF-8 text; packages hold text files only", p)
		}
		if len(files) >= api.AgentContextFilesMax {
			return problem("agent_context_too_large", p, "a package version holds at most %d files", api.AgentContextFilesMax)
		}
		if total += int64(len(data)); total > api.AgentContextVersionBytesMax {
			return problem("agent_context_too_large", p, "the files exceed %d bytes", api.AgentContextVersionBytesMax)
		}
		files = append(files, newFile(clean, data))
		return nil
	})
	if err != nil {
		return Bundle{}, err
	}
	return checkBundle(m, files)
}

// TreeTouched reports whether a change to repository path p can change the
// package read from dir of a tree of the given kind and reads; kind "" is
// unknown.
func TreeTouched(dir, kind string, reads []string, p string) bool {
	if dir != "" {
		return p == dir || strings.HasPrefix(p, dir+"/")
	}
	return kind != TreeImport || ImportCandidate(p) || slices.Contains(reads, p)
}

// FileChange is one file two bundles differ in, with its tokens in each;
// a side without the file has zero.
type FileChange struct {
	Path          string
	Status        string
	Before, After int
	Pinned        bool
}

// BundleChange is what a new bundle changes against an old one.
type BundleChange struct {
	Files                     []FileChange
	ManifestChanged           bool
	PinnedBefore, PinnedAfter int
	TotalBefore, TotalAfter   int
}

// Empty reports whether the bundles are the same.
func (c BundleChange) Empty() bool { return len(c.Files) == 0 && !c.ManifestChanged }

// CompareBundles lists the files that differ between two bundles of one
// package; the zero Bundle stands for no package yet.
func CompareBundles(before, after Bundle) BundleChange {
	out := BundleChange{ManifestChanged: len(before.Files) > 0 && digest(before.Manifest, nil) != digest(after.Manifest, nil)}
	old := map[string]File{}
	oldPins, newPins := PinnedGlobs(before.Manifest), PinnedGlobs(after.Manifest)
	for _, f := range before.Files {
		old[f.Path] = f
		out.TotalBefore += f.Tokens
		if MatchAny(oldPins, f.Path) {
			out.PinnedBefore += f.Tokens
		}
	}
	for _, f := range after.Files {
		pinned := MatchAny(newPins, f.Path)
		out.TotalAfter += f.Tokens
		if pinned {
			out.PinnedAfter += f.Tokens
		}
		was, ok := old[f.Path]
		delete(old, f.Path)
		switch {
		case !ok:
			out.Files = append(out.Files, FileChange{Path: f.Path, Status: "added", After: f.Tokens, Pinned: pinned})
		case was.SHA256 != f.SHA256:
			out.Files = append(out.Files, FileChange{Path: f.Path, Status: "changed", Before: was.Tokens, After: f.Tokens, Pinned: pinned})
		}
	}
	for p, f := range old {
		out.Files = append(out.Files, FileChange{Path: p, Status: "removed", Before: f.Tokens, Pinned: MatchAny(oldPins, p)})
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	return out
}

// PullRequestComment is the Markdown comment for a pull request that
// changes package name.
func PullRequestComment(name, dir string, live bool, c BundleChange, warnings []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Agent context %s\n\n", code(name))
	if c.Empty() {
		b.WriteString("This pull request no longer changes the package.")
		return b.String()
	}
	b.WriteString("| | Before | After | Change |\n|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| In every injected call | ~%d | ~%d | %s |\n", c.PinnedBefore, c.PinnedAfter, signed(c.PinnedAfter-c.PinnedBefore))
	fmt.Fprintf(&b, "| Whole package | ~%d | ~%d | %s |\n\n", c.TotalBefore, c.TotalAfter, signed(c.TotalAfter-c.TotalBefore))
	if len(c.Files) > 0 {
		b.WriteString("| File | | Tokens |\n|---|---|---:|\n")
	}
	for i, f := range c.Files {
		if i == api.AgentContextGitCommentFilesMax {
			fmt.Fprintf(&b, "| … and %d more | | |\n", len(c.Files)-i)
			break
		}
		status := f.Status
		if f.Pinned {
			status += ", always read"
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", code(f.Path), status, signed(f.After-f.Before))
	}
	if c.ManifestChanged {
		fmt.Fprintf(&b, "\n%s changed.\n", code(ManifestPath))
	}
	for i, w := range warnings {
		if i == 5 {
			break
		}
		fmt.Fprintf(&b, "\n**Warning:** %s\n", code(w))
	}
	from := "the repository's agent instructions"
	if dir != "" {
		from = code(dir)
	}
	then := "stores a draft version. Make it live with `gregale agent package promote " + name + " <version>`."
	if live {
		then = "stores a version and makes it live."
	}
	fmt.Fprintf(&b, "\nToken counts are estimates. Merging reads %s and %s", from, then)
	return b.String()
}

// PullRequestProblem is the comment for a pull request whose package could
// not be stored.
func PullRequestProblem(name string, p *Problem) string {
	return fmt.Sprintf("### Agent context %s\n\nMerging this would not store a version: %s", code(name), code(p.Message))
}

func signed(n int) string {
	if n == 0 {
		return "0"
	}
	return fmt.Sprintf("%+d", n)
}

// code shows text from a pull request as a code span, so it cannot format
// the comment, link, or mention anyone.
func code(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case r == '|':
			return '¦'
		case r < ' ' || r == 0x7f:
			return ' '
		}
		return r
	}, s)
	return "`" + s + "`"
}

// TreePath is the repository path below dir, or false when p is outside.
func TreePath(dir, p string) (string, bool) {
	if dir == "" {
		return p, p != "" && path.Clean(p) == p
	}
	rest, ok := strings.CutPrefix(p, dir+"/")
	return rest, ok && rest != ""
}
