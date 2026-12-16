package prefixmatch

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Glob matches a key relative to the run's prefix. `*` and `?` stay within
// one `/` segment; `**` matches any run of characters, slashes included; a
// `**/` prefix also matches no directory at all.
type Glob struct {
	re *regexp.Regexp
}

// CompileGlob compiles one include glob.
func CompileGlob(pattern string) (Glob, error) {
	if pattern == "" || len(pattern) > MaxGlobBytes || !utf8.ValidString(pattern) || strings.ContainsAny(pattern, "\x00\r\n") {
		return Glob{}, invalid("each include glob must be 1-%d bytes of UTF-8", MaxGlobBytes)
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i += 2
		case pattern[i] == '*':
			b.WriteString("[^/]*")
			i++
		case pattern[i] == '?':
			b.WriteString("[^/]")
			i++
		case pattern[i] == '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 0 {
				return Glob{}, invalid("include glob %q has an unclosed [", pattern)
			}
			class := pattern[i+1 : i+1+end]
			if class == "" || strings.ContainsAny(class, "/[\\") {
				return Glob{}, invalid("include glob %q has an invalid [] class", pattern)
			}
			if class[0] == '!' {
				class = "^" + class[1:]
			}
			b.WriteString("[" + class + "]")
			i += end + 2
		default:
			r, size := utf8.DecodeRuneInString(pattern[i:])
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return Glob{}, invalid("include glob %q is invalid", pattern)
	}
	return Glob{re: re}, nil
}

// Match reports whether rel matches.
func (g Glob) Match(rel string) bool { return g.re != nil && g.re.MatchString(rel) }

// Template is a parsed skip_if_exists output key template.
type Template struct {
	parts   []string // literal and placeholder parts in order
	literal string   // literal text before the first placeholder
}

var placeholders = map[string]bool{"{key}": true, "{dir}": true, "{name}": true, "{stem}": true, "{ext}": true}

// ParseTemplate parses an output key template. It must start with at least
// one literal character before its first placeholder, so the outputs can be
// found with one listing of that literal prefix.
func ParseTemplate(t string) (Template, error) {
	if t == "" || len(t) > MaxTemplateBytes || !utf8.ValidString(t) || strings.HasPrefix(t, "/") || strings.ContainsAny(t, "\x00\r\n") {
		return Template{}, invalid("skip_if_exists must be 1-%d bytes of UTF-8, without a leading /", MaxTemplateBytes)
	}
	var out Template
	rest := t
	seenPlaceholder := false
	for rest != "" {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			out.parts = append(out.parts, rest)
			if !seenPlaceholder {
				out.literal += rest
			}
			break
		}
		if open > 0 {
			out.parts = append(out.parts, rest[:open])
			if !seenPlaceholder {
				out.literal += rest[:open]
			}
		}
		close := strings.IndexByte(rest[open:], '}')
		if close < 0 {
			return Template{}, invalid("skip_if_exists has an unclosed {")
		}
		name := rest[open : open+close+1]
		if !placeholders[name] {
			return Template{}, invalid("skip_if_exists uses unknown placeholder %s; use {key} {dir} {name} {stem} {ext}", name)
		}
		out.parts = append(out.parts, name)
		seenPlaceholder = true
		rest = rest[open+close+1:]
	}
	if !seenPlaceholder {
		return Template{}, invalid("skip_if_exists must use a placeholder such as {key}")
	}
	if out.literal == "" {
		return Template{}, invalid("skip_if_exists must start with a literal prefix, such as thumbs/{key}")
	}
	return out, nil
}

// LiteralPrefix is the template's text before its first placeholder.
func (t Template) LiteralPrefix() string { return t.literal }

// Render renders the output key for an object whose key relative to the
// run's prefix is rel.
func (t Template) Render(rel string) string {
	dir, name := path.Split(rel)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	var b strings.Builder
	for _, p := range t.parts {
		switch p {
		case "{key}":
			b.WriteString(rel)
		case "{dir}":
			b.WriteString(dir)
		case "{name}":
			b.WriteString(name)
		case "{stem}":
			b.WriteString(stem)
		case "{ext}":
			b.WriteString(ext)
		default:
			b.WriteString(p)
		}
	}
	return b.String()
}
