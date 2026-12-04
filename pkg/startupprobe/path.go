package startupprobe

import (
	"net/url"
	"strings"
	"unicode"
)

// DiagnosticPath returns a bounded path, without query data.
// Do not include an authority, a fragment, or decoded control characters.
func DiagnosticPath(target string) string {
	if len(target) > 4096 || !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return ""
	}
	target, _, _ = strings.Cut(target, "#")
	u, err := url.ParseRequestURI(target)
	if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(u.Path, "//") ||
		strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return ""
	}
	path := u.EscapedPath()
	if len(path) > 256 {
		return ""
	}
	return path
}
