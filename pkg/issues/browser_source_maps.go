// adr: 20261230093736
package issues

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// ErrBrowserMapsUnavailable means the maps could not be read now. The page
// retries the batch, so the error is not filed under a minified name.
var ErrBrowserMapsUnavailable = errors.New("browser source maps are unavailable")

var (
	errBrowserMap     = errors.New("not a Source Map v3 file within the limits")
	callableName      = regexp.MustCompile(`^[\p{L}_$#][\p{L}\p{N}_$]*$`)
	bundleHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// BrowserMapLoader returns the decoded maps of the scripts served at paths,
// and a digest naming the maps it used. A script without a map is left out.
type BrowserMapLoader func(paths []string) (map[string]*BrowserSourceMap, string, error)

// browserMapPart is one section of a map: a plain map is one part at 0:0.
type browserMapPart struct {
	Line     int      `json:"line"`
	Column   int      `json:"column"`
	Sources  []string `json:"sources"`
	Names    []string `json:"names"`
	Mappings string   `json:"mappings"`
}

type browserMapSegment struct{ line, column, source, originalLine, originalColumn, name int32 }

// BrowserSourceMap is a decoded map. It never holds source text.
type BrowserSourceMap struct {
	parts    []browserMapPart
	sources  []string
	names    []string
	segments []browserMapSegment
}

// ParseBrowserSourceMap reads a map as bundlers write it, plain or in
// sections, and drops the source text.
func ParseBrowserSourceMap(raw []byte) (*BrowserSourceMap, error) {
	type flat struct {
		Version    int       `json:"version"`
		SourceRoot string    `json:"sourceRoot"`
		Sources    []*string `json:"sources"`
		Names      []string  `json:"names"`
		Mappings   string    `json:"mappings"`
	}
	var in struct {
		flat
		Sections []struct {
			Offset struct{ Line, Column int } `json:"offset"`
			Map    *flat                      `json:"map"`
		} `json:"sections"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Version != 3 {
		return nil, errBrowserMap
	}
	part := func(line, column int, m flat) browserMapPart {
		out := browserMapPart{Line: line, Column: column, Sources: make([]string, len(m.Sources)), Names: m.Names, Mappings: m.Mappings}
		for i, source := range m.Sources {
			if source != nil {
				out.Sources[i] = browserSourcePath(m.SourceRoot, *source)
			}
		}
		return out
	}
	var parts []browserMapPart
	for _, s := range in.Sections {
		if s.Map == nil || s.Map.Version != 3 {
			return nil, errBrowserMap
		}
		parts = append(parts, part(s.Offset.Line, s.Offset.Column, *s.Map))
	}
	if in.Sections == nil {
		parts = append(parts, part(0, 0, in.flat))
	}
	return compileBrowserMap(parts)
}

// Encode returns the map as it is stored; DecodeBrowserSourceMap reads it.
func (m *BrowserSourceMap) Encode() ([]byte, error) { return json.Marshal(m.parts) }

// DecodeBrowserSourceMap reads a stored map.
func DecodeBrowserSourceMap(stored []byte) (*BrowserSourceMap, error) {
	var parts []browserMapPart
	if json.Unmarshal(stored, &parts) != nil {
		return nil, errBrowserMap
	}
	return compileBrowserMap(parts)
}

// Bytes estimates the memory a decoded map holds.
func (m *BrowserSourceMap) Bytes() int64 {
	size := int64(1024 + cap(m.segments)*24)
	for _, text := range [][]string{m.sources, m.names} {
		for _, value := range text {
			size += int64(16 + len(value))
		}
	}
	for _, p := range m.parts {
		size += int64(96 + len(p.Mappings) + 16*(len(p.Sources)+len(p.Names)))
	}
	return size
}

func compileBrowserMap(parts []browserMapPart) (*BrowserSourceMap, error) {
	total := 0
	for _, p := range parts {
		total += strings.Count(p.Mappings, ",") + strings.Count(p.Mappings, ";") + 1
	}
	if total > api.IssueBrowserSourceMapSegmentsMax {
		return nil, errBrowserMap
	}
	out := &BrowserSourceMap{parts: parts, segments: make([]browserMapSegment, 0, total)}
	for i := range parts {
		p := &parts[i]
		if !browserCoordinate(p.Line) || !browserCoordinate(p.Column) ||
			i > 0 && (p.Line < parts[i-1].Line || p.Line == parts[i-1].Line && p.Column < parts[i-1].Column) {
			return nil, errBrowserMap
		}
		// Next.js writes sections that run a little into the next one, which wins.
		start := len(out.segments)
		for start > 0 && !out.segments[start-1].before(int32(p.Line), int32(p.Column)) {
			start--
		}
		out.segments = out.segments[:start]
		sources, names := len(out.sources), len(out.names)
		for j := range p.Names {
			p.Names[j] = safetext.Truncate(p.Names[j], api.IssueMaxFrameBytes)
		}
		out.sources, out.names = append(out.sources, p.Sources...), append(out.names, p.Names...)
		if err := out.decode(*p, sources, names); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *BrowserSourceMap) decode(p browserMapPart, sources, names int) error {
	line, column := p.Line, p.Column
	var fields [5]int
	var source, originalLine, originalColumn, name int
	start, sorted := len(m.segments), true
	for offset := 0; offset < len(p.Mappings); {
		switch p.Mappings[offset] {
		case ';':
			line, column = line+1, 0
			offset++
			continue
		case ',':
			offset++
			continue
		}
		n := 0
		for ; offset < len(p.Mappings) && p.Mappings[offset] != ',' && p.Mappings[offset] != ';'; n++ {
			if n == len(fields) {
				return errBrowserMap
			}
			var err error
			if fields[n], err = sourceVLQ(p.Mappings, &offset); err != nil {
				return errBrowserMap
			}
		}
		column += fields[0]
		segment := browserMapSegment{line: int32(line), column: int32(column), source: -1, name: -1}
		if n >= 4 {
			source, originalLine, originalColumn = source+fields[1], originalLine+fields[2], originalColumn+fields[3]
			if source < 0 || source >= len(p.Sources) || !browserCoordinate(originalLine) || !browserCoordinate(originalColumn) {
				return errBrowserMap
			}
			segment.source, segment.originalLine, segment.originalColumn = int32(sources+source), int32(originalLine), int32(originalColumn)
		}
		if n == 5 {
			if name += fields[4]; name < 0 || name >= len(p.Names) {
				return errBrowserMap
			}
			segment.name = int32(names + name)
		}
		if n == 2 || n == 3 || !browserCoordinate(column) || !browserCoordinate(line) {
			return errBrowserMap
		}
		sorted = sorted && (len(m.segments) == start || !segment.before(m.segments[len(m.segments)-1].line, m.segments[len(m.segments)-1].column))
		m.segments = append(m.segments, segment)
	}
	if !sorted {
		slices.SortStableFunc(m.segments[start:], func(a, b browserMapSegment) int {
			return cmp.Or(cmp.Compare(a.line, b.line), cmp.Compare(a.column, b.column))
		})
	}
	return nil
}

func browserCoordinate(value int) bool { return value >= 0 && value < api.IssueFrameCoordinateMax }

func (s browserMapSegment) before(line, column int32) bool {
	return s.line < line || s.line == line && s.column < column
}

// at returns the segment covering a frame's 1-based position.
func (m *BrowserSourceMap) at(f api.IssueFrame) (browserMapSegment, bool) {
	if f.Line < 1 || f.Column < 1 {
		return browserMapSegment{}, false
	}
	line, column := int32(f.Line-1), int32(f.Column-1)
	i := sort.Search(len(m.segments), func(i int) bool { return !m.segments[i].before(line, column+1) }) - 1
	if i < 0 || m.segments[i].line != line || m.segments[i].source < 0 || m.sources[m.segments[i].source] == "" {
		return browserMapSegment{}, false
	}
	for m.segments[i].column == column && i > 0 && m.segments[i-1].line == line && m.segments[i-1].column == column {
		i-- // Of several mappings of this very position, the first counts.
	}
	return m.segments[i], m.segments[i].source >= 0
}

// browserSourcePath reduces the address a bundler gives a source to its path
// in the project. Bundles sit at different depths, so leading "../" says
// nothing about the project.
func browserSourcePath(root, source string) string {
	if root != "" && !addressScheme.MatchString(source) && !strings.HasPrefix(source, "/") {
		source = strings.TrimSuffix(root, "/") + "/" + source
	}
	source = strings.ReplaceAll(strings.ToValidUTF8(source, ""), "\x00", "")
	if cut := strings.IndexByte(source, '?'); cut >= 0 {
		source = source[:cut] // webpack appends the loader's hash
	}
	if _, rest, ok := strings.Cut(source, "://"); ok {
		_, source, _ = strings.Cut(rest, "/") // webpack://<package>/./src/a.js
	}
	source = strings.TrimPrefix(source, "[project]/")
	source = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(source, "\\", "/")), "/")
	return safetext.Truncate(source, api.IssueMaxFrameBytes)
}

// browserLibrarySource tells a dependency's or the bundler's own code from
// the app's.
func browserLibrarySource(source string) bool {
	if strings.Contains("/"+source, "/node_modules/") {
		return true
	}
	return slices.ContainsFunc([]string{"webpack/", "(webpack)", "vite/", "[turbopack]/", "[next]/", "[externals]/"}, func(prefix string) bool {
		return strings.HasPrefix(source, prefix)
	})
}

// BrowserScriptPath is the path a script or a frame's file is served at, with
// escapes resolved, or "" when it has none.
func BrowserScriptPath(file string) string {
	file = browserPath(file)
	if plain, err := url.PathUnescape(file); err == nil {
		file = plain
	}
	if file == "" || strings.HasSuffix(file, "/") {
		return ""
	}
	return path.Clean(file)
}

// ValidBrowserBundle reports whether a published map names a script.
func ValidBrowserBundle(script, sha256 string) bool {
	return script != "" && len(script) <= api.IssueMaxTypeBytes && BrowserScriptPath(script) == script &&
		!strings.ContainsRune(script, 0) && bundleHashPattern.MatchString(sha256)
}

// mapBrowserFrames replaces the frames the maps know. gaps[i] is set when the
// stack has a line without a position after frame i, such as Array.map.
func mapBrowserFrames(frames []api.IssueFrame, gaps []bool, load BrowserMapLoader) ([]api.IssueFrame, *api.IssueSymbolicationResult, error) {
	files := make([]string, len(frames))
	var wanted []string
	for i, f := range frames {
		if !f.InApp || f.Line < 1 || f.Column < 1 {
			continue
		}
		if files[i] = BrowserScriptPath(f.File); files[i] != "" && !slices.Contains(wanted, files[i]) && len(wanted) < api.IssueBrowserSourceMapsPerEvent {
			wanted = append(wanted, files[i])
		}
	}
	if load == nil || len(wanted) == 0 {
		return frames, nil, nil
	}
	maps, digest, err := load(wanted)
	if err != nil || len(maps) == 0 {
		return frames, nil, err
	}
	result := &api.IssueSymbolicationResult{ManifestSHA256: digest}
	out, called := slices.Clone(frames), make([]string, len(frames))
	for i, f := range frames {
		m := maps[files[i]]
		if m == nil {
			if f.InApp {
				result.UnmappedFrames++
			}
			continue
		}
		segment, ok := m.at(f)
		if !ok {
			result.UnmappedFrames++
			continue
		}
		source := m.sources[segment.source]
		out[i] = api.IssueFrame{File: source, Function: "<anonymous>", Line: int(segment.originalLine) + 1, Column: int(segment.originalColumn) + 1, InApp: !browserLibrarySource(source)}
		if segment.name >= 0 && out[i].InApp {
			called[i] = m.names[segment.name]
		}
		result.MappedFrames++
	}
	// A map names what is at a position, not the function around it. The
	// function of a frame is what its caller names where it calls. A library
	// calls the app through a name of its own, such as "listener", so only
	// the app's frames count.
	for i := range len(out) - 1 {
		if files[i] != "" && maps[files[i]] != nil && out[i].File != frames[i].File && !gaps[i] && callableName.MatchString(called[i+1]) {
			out[i].Function = called[i+1]
		}
	}
	return out, result, nil
}

// BrowserMapFile returns the map file a script names, or its own name with
// .map added. Both are relative to the build output.
func BrowserMapFile(script []byte, name string) (string, error) {
	file, _, err := sourceMapBuildReference(script, name)
	return file, err
}

// WithoutSourceText drops the source text and what mapping does not need.
func WithoutSourceText(raw []byte) ([]byte, error) {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil, errBrowserMap
	}
	out := map[string]json.RawMessage{}
	for _, key := range []string{"version", "sourceRoot", "sources", "names", "mappings"} {
		if value, ok := in[key]; ok {
			out[key] = value
		}
	}
	if in["sections"] == nil {
		return json.Marshal(out)
	}
	var sections []struct {
		Offset json.RawMessage `json:"offset"`
		Map    json.RawMessage `json:"map"`
	}
	if json.Unmarshal(in["sections"], &sections) != nil {
		return nil, errBrowserMap
	}
	for i := range sections {
		var err error
		if sections[i].Map, err = WithoutSourceText(sections[i].Map); err != nil {
			return nil, err
		}
	}
	packed, err := json.Marshal(sections)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]json.RawMessage{"version": out["version"], "sections": packed})
}
