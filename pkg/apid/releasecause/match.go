package releasecause

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var hunkStart = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// patchTouches reports whether a unified diff added line, or removed
// something right next to it. Line numbers are those after the change.
func patchTouches(patch string, line int) bool {
	at := 0
	for _, text := range strings.Split(patch, "\n") {
		if m := hunkStart.FindStringSubmatch(text); m != nil {
			at, _ = strconv.Atoi(m[1]) // The pattern allows digits only.
			continue
		}
		switch {
		case at == 0 || text == "" || text[0] == '\\':
		case text[0] == '+':
			if at == line {
				return true
			}
			at++
		case text[0] == '-':
			if at == line || at-1 == line {
				return true
			}
		default:
			at++
		}
	}
	return false
}

// framePath is a stack frame's file without the scheme, query and bundler
// prefixes that are not in a repository.
func framePath(file string) []string {
	file = strings.ReplaceAll(file, `\`, "/")
	if u, err := url.Parse(file); err == nil && u.Scheme != "" && len(u.Scheme) > 1 {
		file = u.Path
	}
	file, _, _ = strings.Cut(file, "?")
	return parts(file)
}

func parts(file string) []string {
	return slices.DeleteFunc(strings.Split(file, "/"), func(p string) bool { return p == "" || p == "." || p == ".." })
}

// genericNames are files most projects have several of.
var genericNames = []string{"index", "main", "app", "server", "page", "route", "layout", "handler", "utils", "util", "helpers", "types", "config", "__init__", "mod", "lib", "models", "views"}

// sameFile reports whether a stack frame names the repository file, and
// whether the two are the same source, so that line numbers agree. A build
// that turns TypeScript into JavaScript keeps the path but not the lines.
func sameFile(frame []string, repoFile, root string) (same, exact bool) {
	file := parts(strings.TrimPrefix(repoFile, strings.Trim(root, "/")+"/"))
	if len(frame) == 0 || len(file) == 0 {
		return false, false
	}
	a, b := frame[len(frame)-1], file[len(file)-1]
	if a != b && (stem(a) != stem(b) || !javaScript(a) || !javaScript(b)) {
		return false, false
	}
	n := 1
	for n < len(frame) && n < len(file) && frame[len(frame)-1-n] == file[len(file)-1-n] {
		n++
	}
	switch {
	case n >= 2:
	case len(file) == 1: // in the app's root, which the guest mounts at /app
		if len(frame) > 2 {
			return false, false
		}
	case slices.Contains(genericNames, strings.ToLower(stem(b))):
		return false, false
	}
	return true, a == b
}

func stem(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }

func javaScript(name string) bool {
	return slices.Contains([]string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx"}, path.Ext(name))
}

// notServed are files that cannot break a request.
func notServed(file string) bool {
	lower := strings.ToLower(file)
	base := path.Base(lower)
	if slices.Contains([]string{".md", ".mdx", ".txt", ".png", ".svg"}, path.Ext(base)) || strings.Contains(base, "_test.") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.HasPrefix(base, "test_") {
		return true
	}
	return slices.ContainsFunc(parts(path.Dir(lower)), func(dir string) bool {
		return slices.Contains([]string{"test", "tests", "__tests__", "docs", ".github", "e2e"}, dir)
	})
}

// routeWord is the last fixed part of a route, which usually names its code:
// "orders" in "GET /v1/orders/{id}".
func routeWord(route string) string {
	if _, after, ok := strings.Cut(route, " "); ok {
		route = after
	}
	for _, part := range slices.Backward(parts(route)) {
		word := singular(part)
		if strings.ContainsAny(part, "{}:*[]") || len(word) < 3 || word == "api" || strings.Trim(word, "0123456789") == "v" || strings.HasPrefix(part, "__") {
			continue
		}
		return word
	}
	return ""
}

// namesRoute reports whether a file or one of its directories is named after
// the route.
func namesRoute(file, word string) bool {
	if word == "" || notServed(file) {
		return false
	}
	words := strings.FieldsFunc(splitCamel(strings.TrimSuffix(file, path.Ext(file))), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	want := strings.FieldsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i := 0; i+len(want) <= len(words) && len(want) > 0; i++ {
		if slices.EqualFunc(words[i:i+len(want)], want, func(a, b string) bool { return singular(a) == singular(b) }) {
			return true
		}
	}
	return false
}

func singular(s string) string {
	s = strings.ToLower(s)
	if len(s) > 3 && !strings.HasSuffix(s, "ss") {
		s = strings.TrimSuffix(s, "s")
	}
	return s
}

// splitCamel puts a space before each capital that follows a small letter.
func splitCamel(s string) string {
	var b strings.Builder
	small := false
	for _, r := range s {
		if small && unicode.IsUpper(r) {
			b.WriteByte(' ')
		}
		small = unicode.IsLower(r)
		b.WriteRune(r)
	}
	return b.String()
}
