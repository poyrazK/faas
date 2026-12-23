package agentcontext

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// Importing agent instructions a repository already has
// (ADR-20261218233807 amendment 10). A coding agent's always-loaded files
// become instructions/, which injection pins; files it loads for some paths
// only become knowledge/; Agent Skills keep their layout.

// ImportOptions names the package and the extra documents to take.
type ImportOptions struct {
	// Name is the package name written to the manifest.
	Name string
	// Docs are files or directories, relative to the root, copied to
	// knowledge/. Only text documents of a directory are taken.
	Docs []string
	// Skip are directories, relative to the root, that are not read.
	Skip []string
}

// ImportedFile says where one file of the package came from. Always is true
// when the source is loaded into every conversation.
type ImportedFile struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Always bool   `json:"always"`
	Tokens int    `json:"tokens"`
}

// ImportSkip is a file that was found and left out.
type ImportSkip struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// Import is the package built from a repository.
type Import struct {
	Bundle       Bundle
	Files        []ImportedFile
	Skipped      []ImportSkip
	PinnedTokens int
	PinnedBytes  int
}

// importHidden are the hidden directories that hold agent instructions, and
// the parts of each that are read. Everything else hidden is left alone:
// .claude alone can hold worktrees, settings and transcripts.
var importHidden = map[string][]string{
	".agents": {"skills"},
	".claude": {"rules", "skills"},
	".codex":  {"skills"},
	".cursor": {"rules", "skills"},
	".github": {"instructions", "skills", "copilot-instructions.md"},
}

// importIgnored are directories of installed or generated files.
var importIgnored = []string{"node_modules", "vendor", "dist", "build", "target", "venv", "__pycache__", "testdata"}

// importAlways are files an agent loads into every conversation when they
// are at the repository root, and the name each gets under instructions/.
var importAlways = map[string]string{
	"AGENTS.md":                       "agents.md",
	"CLAUDE.md":                       "claude.md",
	"GEMINI.md":                       "gemini.md",
	".cursorrules":                    "cursorrules.md",
	".windsurfrules":                  "windsurfrules.md",
	".github/copilot-instructions.md": "copilot-instructions.md",
}

type importer struct {
	fsys   fs.FS
	opts   ImportOptions
	out    Import
	files  []File
	byPath map[string]string
	bySum  map[[32]byte]string
	total  int64
}

// ImportRepository builds a package from the agent instructions in fsys. It
// refuses a repository that has none, and what a push would refuse.
func ImportRepository(fsys fs.FS, opts ImportOptions) (Import, error) {
	if !ValidName(opts.Name) {
		return Import{}, problem("agent_context_invalid_name", "", "package name %q must be a DNS label", opts.Name)
	}
	im := &importer{fsys: fsys, opts: opts, byPath: map[string]string{}, bySum: map[[32]byte]string{}}
	found, err := im.find()
	if err != nil {
		return Import{}, err
	}
	for _, src := range found {
		if err := im.take(src); err != nil {
			return Import{}, err
		}
	}
	if err := im.docs(); err != nil {
		return Import{}, err
	}
	if len(im.files) == 0 {
		return Import{}, problem("agent_context_nothing_to_import", "",
			"found no AGENTS.md, CLAUDE.md, .cursor/rules, copilot instructions or skills to import")
	}
	m, err := parseManifest(opts.Name, nil)
	if err != nil {
		return Import{}, err
	}
	if im.out.Bundle, err = checkBundle(m, im.files); err != nil {
		return Import{}, err
	}
	for _, f := range im.out.Bundle.Files {
		if MatchAny(PinnedGlobs(m), f.Path) {
			im.out.PinnedTokens += f.Tokens
			im.out.PinnedBytes += len(f.Data)
		}
	}
	return im.out, nil
}

// find lists the instruction and skill files, root files first so that a
// copy in a tool's own directory is the one reported as a duplicate.
func (im *importer) find() ([]string, error) {
	var found []string
	err := fs.WalkDir(im.fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." {
				return err
			}
			im.skip(p, "it could not be read")
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != "." && im.skipDir(p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if isImportSource(p) {
			found = append(found, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the repository: %w", err)
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := strings.Count(found[i], "/"), strings.Count(found[j], "/")
		if a != b {
			return a < b
		}
		return found[i] < found[j]
	})
	return found, nil
}

func (im *importer) skipDir(p, name string) bool {
	if slices.Contains(im.opts.Skip, p) || slices.Contains(importIgnored, name) && skillDir(p) == "" {
		return true
	}
	// A directory with a manifest is a package already.
	if _, err := fs.Stat(im.fsys, path.Join(p, ManifestPath)); err == nil {
		return true
	}
	if parts, ok := importHidden[path.Base(path.Dir(p))]; ok {
		return !slices.Contains(parts, name)
	}
	if strings.HasPrefix(name, ".") {
		_, ok := importHidden[name]
		return !ok
	}
	return false
}

// ImportCandidate reports a file an import may read: an instruction, rule or
// skill file, or a text document one of them can import.
func ImportCandidate(p string) bool {
	dir := path.Dir(p)
	for _, seg := range strings.Split(dir, "/") {
		if slices.Contains(importIgnored, seg) && skillDir(p) == "" {
			return false
		}
	}
	return isImportSource(p) || isDocument(p)
}

func isDocument(p string) bool {
	return slices.Contains([]string{".md", ".mdx", ".markdown", ".txt", ".rst", ".adoc"}, path.Ext(p))
}

func isImportSource(p string) bool {
	base := path.Base(p)
	if _, ok := importAlways[p]; ok {
		return true
	}
	return base == "AGENTS.md" || base == "CLAUDE.md" || base == "GEMINI.md" || ruleName(p) != "" || skillDir(p) != ""
}

// ruleName returns a rule file's name without its directory and suffix:
// .cursor/rules/api/errors.mdc is api/errors.
func ruleName(p string) string {
	for _, r := range []struct{ dir, suffix string }{
		{".cursor/rules/", ".mdc"}, {".claude/rules/", ".md"}, {".github/instructions/", ".instructions.md"},
	} {
		prefix, rest, ok := cutDir(p, r.dir)
		if ok && strings.HasSuffix(rest, r.suffix) {
			return path.Join(prefix, strings.TrimSuffix(rest, r.suffix))
		}
	}
	return ""
}

// skillDir returns a skill file's path from the skill's name on, for a path
// under a skills directory that holds Agent Skills.
func skillDir(p string) string {
	for _, dir := range []string{".agents/skills/", ".claude/skills/", ".codex/skills/", ".cursor/skills/", ".github/skills/"} {
		if _, rest, ok := cutDir(p, dir); ok {
			return rest
		}
	}
	if rest, ok := strings.CutPrefix(p, "skills/"); ok {
		return rest
	}
	return ""
}

// cutDir splits p around dir, which must start a path segment.
func cutDir(p, dir string) (before, after string, ok bool) {
	if rest, ok := strings.CutPrefix(p, dir); ok {
		return "", rest, true
	}
	return strings.Cut(p, "/"+dir)
}

// take adds one found file where its meaning puts it.
func (im *importer) take(src string) error {
	if rest := skillDir(src); rest != "" {
		return im.takeSkill(src, rest)
	}
	data, ok := im.read(src)
	if !ok {
		return nil
	}
	if name := ruleName(src); name != "" {
		if ruleAlways(data) {
			return im.add(src, "instructions/rules/"+name+".md", data, true)
		}
		return im.add(src, "knowledge/rules/"+name+".md", data, false)
	}
	if name, ok := importAlways[src]; ok {
		return im.takeAlways(src, "instructions/"+name, data, 0)
	}
	// A nested file applies to its directory only.
	return im.add(src, "knowledge/directories/"+strings.ToLower(src), data, false)
}

// importDepthMax is how far @path imports are followed, as Claude Code does.
const importDepthMax = 5

// takeAlways adds a root file and the files it imports with @path, which are
// loaded with it. A file that is only an import adds nothing of its own.
func (im *importer) takeAlways(src, dst string, data []byte, depth int) error {
	refs, only := importRefs(data)
	if !only {
		if err := im.add(src, dst, data, true); err != nil {
			return err
		}
	}
	for _, ref := range refs {
		target := path.Join(path.Dir(src), ref)
		if strings.HasPrefix(ref, "~") || strings.HasPrefix(ref, "/") || !fs.ValidPath(target) {
			im.skip(ref, src+" imports it from outside the repository")
			continue
		}
		if _, root := importAlways[target]; root {
			continue
		}
		if depth >= importDepthMax {
			im.skip(target, fmt.Sprintf("imports are followed %d deep", importDepthMax))
			continue
		}
		if info, err := fs.Stat(im.fsys, target); err != nil || !info.Mode().IsRegular() {
			// Not every @word is an import: @types/node is a package.
			if strings.HasSuffix(ref, ".md") {
				im.skip(target, src+" imports it, and it does not exist")
			}
			continue
		}
		body, ok := im.read(target)
		if !ok {
			continue
		}
		if err := im.takeAlways(target, "instructions/imported/"+target, body, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// importRefs finds @path imports outside code, and whether the file holds
// nothing else.
func importRefs(data []byte) (refs []string, only bool) {
	only, fence := true, false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence, only = !fence, false
			continue
		}
		if fence || trimmed == "" {
			continue
		}
		for i, part := range strings.Split(trimmed, "`") {
			for _, word := range strings.Fields(part) {
				ref, ok := strings.CutPrefix(word, "@")
				ref = strings.TrimRight(ref, ".,;:)")
				if i%2 == 1 || !ok || !strings.ContainsAny(ref, "./") {
					only = false
					continue
				}
				if !slices.Contains(refs, ref) {
					refs = append(refs, ref)
				}
			}
		}
	}
	return refs, only && len(refs) > 0
}

// ruleAlways reports whether a rule file applies to every conversation.
// Cursor says so with alwaysApply, Copilot with applyTo "**", and Claude
// Code by leaving out paths.
func ruleAlways(data []byte) bool {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	front, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return true
	}
	front, _, ok = strings.Cut(front, "\n---")
	if !ok {
		return true
	}
	var fm map[string]any
	if yaml.Unmarshal([]byte(front), &fm) != nil {
		// Cursor writes globs: *.ts, which is not YAML.
		return strings.Contains(front, "alwaysApply: true")
	}
	if v, ok := fm["alwaysApply"]; ok {
		return v == true
	}
	if v, ok := fm["applyTo"]; ok {
		return v == "**" || v == "**/*"
	}
	return fm["paths"] == nil && fm["globs"] == nil && fm["description"] == nil
}

func (im *importer) takeSkill(src, rest string) error {
	name, _, nested := strings.Cut(rest, "/")
	root := strings.TrimSuffix(src, rest) + name
	if _, err := fs.Stat(im.fsys, path.Join(root, "SKILL.md")); !nested || err != nil {
		return nil //nolint:nilerr // Without a SKILL.md it is not an Agent Skill.
	}
	data, ok := im.read(src)
	if !ok {
		return nil
	}
	return im.add(src, "skills/"+rest, data, false)
}

func (im *importer) docs() error {
	for _, doc := range im.opts.Docs {
		p := path.Clean(strings.TrimPrefix(doc, "./"))
		if !fs.ValidPath(p) {
			return problem("agent_context_invalid_path", doc, "%s is not inside the repository", doc)
		}
		info, err := fs.Stat(im.fsys, p)
		if err != nil {
			return problem("agent_context_invalid_path", doc, "%s does not exist", doc)
		}
		if !info.IsDir() {
			if data, ok := im.read(p); ok {
				if err := im.add(p, "knowledge/"+p, data, false); err != nil {
					return err
				}
			}
			continue
		}
		err = fs.WalkDir(im.fsys, p, func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if f != p && (strings.HasPrefix(d.Name(), ".") || slices.Contains(im.opts.Skip, f)) {
					return fs.SkipDir
				}
				return nil
			}
			if !isDocument(f) {
				return nil
			}
			data, ok := im.read(f)
			if !ok {
				return nil
			}
			return im.add(f, "knowledge/"+f, data, false)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (im *importer) skip(src, reason string) {
	im.out.Skipped = append(im.out.Skipped, ImportSkip{Source: src, Reason: reason})
}

// read returns a file's text, or records why it was left out.
func (im *importer) read(src string) ([]byte, bool) {
	info, err := fs.Stat(im.fsys, src)
	if err != nil {
		im.skip(src, "it could not be read")
		return nil, false
	}
	if !info.Mode().IsRegular() {
		im.skip(src, "it is not a regular file")
		return nil, false
	}
	if info.Size() > api.AgentContextVersionBytesMax {
		im.skip(src, "it is larger than a package may be")
		return nil, false
	}
	data, err := fs.ReadFile(im.fsys, src)
	switch {
	case err != nil:
		im.skip(src, "it could not be read")
	case !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0:
		im.skip(src, "it is not UTF-8 text")
	case len(bytes.TrimSpace(data)) == 0:
		im.skip(src, "it is empty")
	default:
		return data, true
	}
	return nil, false
}

func (im *importer) add(src, dst string, data []byte, always bool) error {
	p, err := cleanPath(dst)
	if err != nil {
		return err
	}
	// Tools often carry the same instructions or skill twice, by copy or link.
	sum := sha256.Sum256(append([]byte(importKind(p)+"\x00"), data...))
	if first, ok := im.bySum[sum]; ok {
		if first != src {
			im.skip(src, "same content as "+first)
		}
		return nil
	}
	if first, ok := im.byPath[p]; ok {
		im.skip(src, fmt.Sprintf("%s already gives %s", first, p))
		return nil
	}
	if len(im.files) >= api.AgentContextFilesMax {
		return problem("agent_context_too_large", src, "a package version holds at most %d files", api.AgentContextFilesMax)
	}
	if im.total += int64(len(data)); im.total > api.AgentContextVersionBytesMax {
		return problem("agent_context_too_large", src, "the files exceed %d bytes", api.AgentContextVersionBytesMax)
	}
	im.bySum[sum], im.byPath[p] = src, src
	f := newFile(p, data)
	im.files = append(im.files, f)
	im.out.Files = append(im.out.Files, ImportedFile{Source: src, Path: p, Always: always, Tokens: f.Tokens})
	return nil
}

// importKind scopes duplicate detection: two skills may ship the same
// license, and each needs its own copy.
func importKind(p string) string {
	if rest, ok := strings.CutPrefix(p, "skills/"); ok {
		return rest
	}
	return "text"
}

// ManifestYAML renders a manifest as context.yaml.
func ManifestYAML(m Manifest) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(m), enc.Close()); err != nil {
		return nil, fmt.Errorf("write %s: %w", ManifestPath, err)
	}
	return buf.Bytes(), nil
}

// PackageName turns a directory or repository name into a package name.
func PackageName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	name := b.String()
	return strings.Trim(name[:min(len(name), 63)], "-")
}
