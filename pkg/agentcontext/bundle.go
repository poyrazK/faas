// Package agentcontext holds the pure rules of agent context packages
// (ADR-20261218233807 §1–§2): reading a pushed archive, checking its files and
// manifest, resolving dependencies to an immutable resolution, and building
// the index and search answers agents read. It has no storage and no I/O
// beyond the archive reader it is handed.
package agentcontext

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

// ManifestPath is the package manifest at the archive root.
const ManifestPath = "context.yaml"

// DefaultPinned is what injection renders when the manifest names nothing.
var DefaultPinned = []string{"instructions/**"}

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	refPattern  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)@(live|[1-9][0-9]{0,8})$`)
)

// Problem is a refusal with a stable code, mapped by the caller to an API
// problem. Path names the offending file when there is one.
type Problem struct {
	Code    string
	Message string
	Path    string
}

func (p *Problem) Error() string { return p.Message }

// NewProblem is a request problem a caller outside this package found.
func NewProblem(code, path, format string, args ...any) *Problem {
	return problem(code, path, format, args...)
}

func problem(code, path, format string, args ...any) *Problem {
	return &Problem{Code: code, Path: path, Message: fmt.Sprintf(format, args...)}
}

// Manifest is context.yaml.
type Manifest = api.AgentContextManifest

// File is one checked file of a bundle.
type File struct {
	Path        string
	Data        []byte
	SHA256      string
	Tokens      int
	Title       string
	Description string
}

// Bundle is a checked archive: its manifest, files sorted by path, the
// digest that identifies its content, and secret-scan warnings that did not
// refuse it.
type Bundle struct {
	Manifest Manifest
	Files    []File
	Digest   string
	Warnings []string
}

// Ref is a parsed requires entry. Version 0 means live.
type Ref struct {
	Name    string
	Version int
}

func (r Ref) String() string {
	if r.Version == 0 {
		return r.Name + "@live"
	}
	return fmt.Sprintf("%s@%d", r.Name, r.Version)
}

// ParseRef parses name@N or name@live.
func ParseRef(s string) (Ref, error) {
	m := refPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Ref{}, problem("agent_context_invalid_manifest", ManifestPath, "requires entry %q must be name@N or name@live", s)
	}
	if m[3] == "live" {
		return Ref{Name: m[1]}, nil
	}
	v, err := strconv.Atoi(m[3])
	if err != nil {
		return Ref{}, problem("agent_context_invalid_manifest", ManifestPath, "requires entry %q must be name@N or name@live", s)
	}
	return Ref{Name: m[1], Version: v}, nil
}

// ValidName reports whether name is a package name (a DNS label).
func ValidName(name string) bool { return namePattern.MatchString(name) }

// EstimateTokens is the four-bytes-per-token estimate the ADR uses
// everywhere before a provider reports a count.
func EstimateTokens(n int) int { return (n + 3) / 4 }

// ReadArchive reads a tar archive, gzip-compressed or not, into a checked
// bundle for package name. It refuses anything ADR-20261218233807 §1 does not
// allow: links, devices, unsafe or duplicate paths, binary files, too many
// files or bytes, a bad manifest, and high-severity secrets.
func ReadArchive(name string, r io.Reader) (Bundle, error) {
	if !ValidName(name) {
		return Bundle{}, problem("agent_context_invalid_name", "", "package name %q must be a DNS label", name)
	}
	br := &limitedReader{r: r, left: api.AgentContextArchiveMaxBytes}
	head := make([]byte, 2)
	n, _ := io.ReadFull(br, head)
	src := io.MultiReader(bytes.NewReader(head[:n]), br)
	if n == 2 && head[0] == 0x1f && head[1] == 0x8b {
		gz, err := gzip.NewReader(src)
		if err != nil {
			return Bundle{}, problem("agent_context_invalid_archive", "", "the archive is not valid gzip: %v", err)
		}
		defer func() { _ = gz.Close() }()
		src = gz
	}
	tr := tar.NewReader(src)
	var (
		files    []File
		manifest []byte
		total    int64
		seen     = map[string]bool{}
	)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if br.exceeded {
			return Bundle{}, problem("agent_context_too_large", "", "the archive exceeds %d bytes", api.AgentContextArchiveMaxBytes)
		}
		if err != nil {
			return Bundle{}, problem("agent_context_invalid_archive", "", "the archive is not a valid tar file: %v", err)
		}
		switch h.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg:
		default:
			return Bundle{}, problem("agent_context_invalid_path", h.Name, "%s is not a regular file; links and devices are not allowed", h.Name)
		}
		p, err := cleanPath(h.Name)
		if err != nil {
			return Bundle{}, err
		}
		if seen[p] {
			return Bundle{}, problem("agent_context_invalid_path", p, "%s appears twice in the archive", p)
		}
		seen[p] = true
		total += h.Size
		if total > api.AgentContextVersionBytesMax {
			return Bundle{}, problem("agent_context_too_large", p, "the files exceed %d bytes", api.AgentContextVersionBytesMax)
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil || int64(len(data)) != h.Size {
			if br.exceeded {
				return Bundle{}, problem("agent_context_too_large", "", "the archive exceeds %d bytes", api.AgentContextArchiveMaxBytes)
			}
			return Bundle{}, problem("agent_context_invalid_archive", p, "could not read %s", p)
		}
		if p == ManifestPath {
			manifest = data
			continue
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return Bundle{}, problem("agent_context_binary_file", p, "%s is not UTF-8 text; packages hold text files only", p)
		}
		if len(files) >= api.AgentContextFilesMax {
			return Bundle{}, problem("agent_context_too_large", p, "a package version holds at most %d files", api.AgentContextFilesMax)
		}
		files = append(files, newFile(p, data))
	}
	if br.exceeded {
		return Bundle{}, problem("agent_context_too_large", "", "the archive exceeds %d bytes", api.AgentContextArchiveMaxBytes)
	}
	m, err := parseManifest(name, manifest)
	if err != nil {
		return Bundle{}, err
	}
	return checkBundle(m, files)
}

// checkBundle sorts files and refuses an empty bundle or a high-severity
// secret; lower findings become warnings.
func checkBundle(m Manifest, files []File) (Bundle, error) {
	if len(files) == 0 {
		return Bundle{}, problem("agent_context_empty", "", "the package has no files besides %s", ManifestPath)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	b := Bundle{Manifest: m, Files: files}
	for _, f := range files {
		for _, finding := range secretscan.ScanFile(f.Path, f.Data) {
			where := fmt.Sprintf("%s:%d", finding.File, finding.Line)
			if finding.Severity == secretscan.SeverityHigh {
				return Bundle{}, problem("agent_context_secret_found", f.Path, "%s looks like a %s secret; remove it and push again", where, finding.Provider)
			}
			b.Warnings = append(b.Warnings, fmt.Sprintf("%s may hold a secret (%s); it was kept", where, finding.Provider))
		}
	}
	b.Warnings = append(b.Warnings, ruleWarnings(m, files)...)
	b.Digest = digest(m, files)
	return b, nil
}

func newFile(p string, data []byte) File {
	sum := sha256.Sum256(data)
	title, desc := describe(p, data)
	return File{Path: p, Data: data, SHA256: hex.EncodeToString(sum[:]), Tokens: EstimateTokens(len(data)), Title: title, Description: desc}
}

func cleanPath(name string) (string, error) {
	p := strings.TrimPrefix(name, "./")
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || path.Clean(p) != p || p == "." || strings.HasPrefix(p, "../") || p == ".." {
		return "", problem("agent_context_invalid_path", name, "%q is not a clean relative path", name)
	}
	if len(p) > api.AgentContextPathMaxLen || !utf8.ValidString(p) {
		return "", problem("agent_context_invalid_path", name, "%q is longer than %d bytes or not UTF-8", name, api.AgentContextPathMaxLen)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\x00\n\r") {
			return "", problem("agent_context_invalid_path", name, "%q is not a clean relative path", name)
		}
	}
	return p, nil
}

func parseManifest(name string, raw []byte) (Manifest, error) {
	var m Manifest
	if raw != nil {
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
			return m, problem("agent_context_invalid_manifest", ManifestPath, "%s: %v", ManifestPath, err)
		}
	}
	if m.Name == "" {
		m.Name = name
	}
	if m.Name != name {
		return m, problem("agent_context_invalid_manifest", ManifestPath, "%s names %q but the push is for %q", ManifestPath, m.Name, name)
	}
	if len(m.Description) > api.AgentContextDescriptionMaxLen {
		return m, problem("agent_context_invalid_manifest", ManifestPath, "description is longer than %d bytes", api.AgentContextDescriptionMaxLen)
	}
	if len(m.Requires) > api.AgentContextResolutionPackagesMax-1 {
		return m, problem("agent_context_invalid_manifest", ManifestPath, "requires lists more than %d packages", api.AgentContextResolutionPackagesMax-1)
	}
	seen := map[string]bool{}
	for _, s := range m.Requires {
		ref, err := ParseRef(s)
		if err != nil {
			return m, err
		}
		if ref.Name == name {
			return m, problem("agent_context_cycle", ManifestPath, "%s requires itself", name)
		}
		if seen[ref.Name] {
			return m, problem("agent_context_invalid_manifest", ManifestPath, "requires lists %s twice", ref.Name)
		}
		seen[ref.Name] = true
	}
	for _, list := range [][]string{m.Pinned, m.Overrides} {
		if len(list) > api.AgentContextGlobsMax {
			return m, problem("agent_context_invalid_manifest", ManifestPath, "pinned and overrides take at most %d entries each", api.AgentContextGlobsMax)
		}
		for _, g := range list {
			if _, err := cleanPath(strings.ReplaceAll(g, "*", "x")); err != nil {
				return m, problem("agent_context_invalid_manifest", ManifestPath, "%q is not a relative path or glob", g)
			}
		}
	}
	if m.BudgetTokens < 0 {
		return m, problem("agent_context_invalid_manifest", ManifestPath, "budget_tokens must not be negative")
	}
	return m, nil
}

// PinnedGlobs returns the manifest's pinned globs, or the default.
func PinnedGlobs(m Manifest) []string {
	if len(m.Pinned) == 0 {
		return DefaultPinned
	}
	return m.Pinned
}

// digest identifies a bundle's content: the manifest and every file's path
// and hash. Identical pushes have identical digests.
func digest(m Manifest, files []File) string {
	type entry struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	entries := make([]entry, len(files))
	for i, f := range files {
		entries[i] = entry{f.Path, f.SHA256}
	}
	raw, _ := json.Marshal(struct {
		Manifest Manifest `json:"manifest"`
		Files    []entry  `json:"files"`
	}{m, entries})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// describe takes a title and description from a file: SKILL.md-style front
// matter (name, description) first, else the first Markdown heading.
func describe(p string, data []byte) (title, desc string) {
	text := string(data)
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			var fm struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
			}
			if yaml.Unmarshal([]byte(text[4:4+end]), &fm) == nil {
				title, desc = fm.Name, fm.Description
			}
			text = text[4+end+4:]
		}
	}
	if title == "" && (strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".markdown")) {
		for _, line := range strings.SplitN(text, "\n", 64) {
			if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
				title = strings.TrimSpace(t)
				break
			}
		}
	}
	return clip(title, 120), clip(desc, api.AgentContextDescriptionMaxLen)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

type limitedReader struct {
	r        io.Reader
	left     int64
	exceeded bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		var one [1]byte
		if n, _ := l.r.Read(one[:]); n == 0 {
			return 0, io.EOF
		}
		l.exceeded = true
		return 0, io.ErrUnexpectedEOF
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}
