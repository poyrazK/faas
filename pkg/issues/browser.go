// adr: 20261230093736
package issues

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// ErrBrowserFiltered marks an error that is not the page's own: it came from
// a browser extension, or the browser hid it because another site's script
// raised it.
var ErrBrowserFiltered = errors.New("not an error of the page")

var (
	// Firefox and Safari write name@address:line:column; Chrome's format is
	// Node's.
	geckoFrame     = regexp.MustCompile(`^\s*(.*?)@(.+?):([0-9]+):([0-9]+)$`)
	browserAddress = regexp.MustCompile(`(?i)\b(?:https?|wss?|blob|file):[^\s"'<>]+`)
	addressLine    = regexp.MustCompile(`(?::[0-9]+){1,2}\)*$`)
	addressScheme  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	browserMethod  = regexp.MustCompile(`^[A-Z]{1,16}$`)
	viteHash       = regexp.MustCompile(`-[A-Za-z0-9_-]{8}(\.(?:js|mjs|cjs)|$)`)
	scriptToken    = regexp.MustCompile(`[A-Za-z0-9]+`)
)

// NormalizeBrowser turns a page's report into a sanitized event. Everything
// the owner decided to leave out is removed here, whatever the page sent.
// load may be nil; its error is returned as it is.
func NormalizeBrowser(in api.IssueBrowserEvent, userAgent string, now time.Time, limits api.IssueLimits, load BrowserMapLoader) (api.IssueEvent, string, string, error) {
	stack := stripAddressQueries(in.StackTrace)
	frames, gaps := parseBrowserStack(stack)
	if browserNoise(in.Message, stack, frames) {
		return api.IssueEvent{}, "", "", ErrBrowserFiltered
	}
	// The maps are read before the event is sanitized: a script's content
	// hash can look like a secret.
	frames, symbolication, err := mapBrowserFrames(frames, gaps, load)
	if err != nil {
		return api.IssueEvent{}, "", "", err
	}
	name, version := browserFromUserAgent(userAgent)
	event := api.IssueEvent{
		EventID: in.EventID, OccurredAt: in.OccurredAt,
		// A page cannot be asked to shorten its errors, so long text is cut.
		ExceptionType: safetext.Truncate(in.ExceptionType, api.IssueMaxTypeBytes),
		Message:       safetext.Truncate(stripAddressQueries(in.Message), api.IssueMessageMaxBytes),
		StackTrace:    safetext.Truncate(stack, api.IssueStackMaxBytes), Frames: frames, FrameOrder: "newest-first",
		Route: browserPath(in.Page), Symbolication: symbolication,
		SourceKind: api.IssueSourceBrowser, GroupingStrategy: BrowserStrategy, Tags: in.Tags,
		Browser: &api.IssueBrowserContext{Name: name, Version: version, UserID: in.UserID},
	}
	for _, a := range in.Activity {
		if crumb, ok := browserBreadcrumb(a); ok {
			event.Breadcrumbs = append(event.Breadcrumbs, crumb)
		} else {
			event.BreadcrumbsDropped++
		}
	}
	return normalizeEvent(event, now, limits)
}

// browserPath keeps only the path of an address or a path. It does not need
// the address to be valid: a browser accepts ones url.Parse refuses.
func browserPath(value string) string {
	if cut := strings.IndexAny(value, "?#"); cut >= 0 {
		value = value[:cut]
	}
	if scheme := addressScheme.FindString(value); scheme != "" {
		value = value[len(scheme):]
		if !strings.HasPrefix(value, "//") {
			return "" // data:, about:, mailto: and the like have no path.
		}
	}
	if strings.HasPrefix(value, "//") {
		_, rest, _ := strings.Cut(value[2:], "/")
		value = "/" + rest
	}
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	return safetext.Truncate(value, api.IssueMaxTypeBytes)
}

// stripAddressQueries removes credentials, query strings and fragments from
// every address in the text, keeping a frame's line and column.
func stripAddressQueries(text string) string {
	return browserAddress.ReplaceAllStringFunc(text, func(address string) string {
		if cut := strings.IndexAny(address, "?#"); cut >= 0 {
			address = address[:cut] + addressLine.FindString(address[cut:])
		}
		scheme, rest, _ := strings.Cut(address, "//")
		if host, after, found := strings.Cut(rest, "/"); strings.Contains(host, "@") {
			host = host[strings.LastIndex(host, "@")+1:]
			address = scheme + "//" + host
			if found {
				address += "/" + after
			}
		}
		return address
	})
}

func browserBreadcrumb(a api.IssueBrowserActivity) (api.IssueBreadcrumb, bool) {
	where := browserPath(a.Path)
	switch a.Kind {
	case "navigation":
		return api.IssueBreadcrumb{OccurredAt: a.OccurredAt, Category: "custom", Level: "info", Message: "Page changed to " + where}, where != ""
	case "request":
		if where == "" || !browserMethod.MatchString(a.Method) || a.Status != 0 && (a.Status < 100 || a.Status > 599) {
			return api.IssueBreadcrumb{}, false
		}
		result := "no response"
		if a.Status != 0 {
			result = strconv.Itoa(a.Status)
		}
		return api.IssueBreadcrumb{OccurredAt: a.OccurredAt, Category: "http", Level: "error", Message: fmt.Sprintf("%s %s: %s", a.Method, where, result)}, true
	default:
		return api.IssueBreadcrumb{}, false
	}
}

// parseBrowserStack also reports after which frames a line was left out.
func parseBrowserStack(stack string) ([]api.IssueFrame, []bool) {
	var out []api.IssueFrame
	var gaps []bool
	for _, line := range strings.Split(stack, "\n") {
		m := nodeFrame.FindStringSubmatch(line)
		if m == nil {
			m = geckoFrame.FindStringSubmatch(line)
		}
		if m == nil {
			if len(gaps) > 0 && strings.TrimSpace(line) != "" {
				gaps[len(gaps)-1] = true
			}
			continue
		}
		f := api.IssueFrame{File: m[2], Function: strings.TrimPrefix(m[1], "async "), InApp: browserAppFile(m[2])}
		f.Line, _ = strconv.Atoi(m[3])
		f.Column, _ = strconv.Atoi(m[4])
		if f.Line > api.IssueFrameCoordinateMax || f.Column > api.IssueFrameCoordinateMax {
			f.Line, f.Column = 0, 0
		}
		gaps = append(gaps, false)
		if out = append(out, f); len(out) == api.IssueMaxFrames {
			break
		}
	}
	return out, gaps
}

func browserAppFile(file string) bool {
	return !extensionFile(file) && !strings.HasPrefix(file, "<") && !strings.HasPrefix(file, "native") && !strings.Contains(file, "/node_modules/")
}

func extensionFile(file string) bool {
	scheme, _, ok := strings.Cut(file, "://")
	return ok && strings.HasSuffix(scheme, "-extension")
}

func browserNoise(message, stack string, frames []api.IssueFrame) bool {
	if strings.TrimSpace(stack) == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(message)), "script error") {
		return true
	}
	extension := false
	for _, f := range frames {
		if f.InApp {
			return false
		}
		extension = extension || extensionFile(f.File)
	}
	return extension
}

// browserFromUserAgent returns the browser's name and major version. The rest
// of the header narrows down a person and is never stored.
func browserFromUserAgent(header string) (string, string) {
	// Browsers built on another one also carry its token, so the order matters.
	for _, b := range []struct{ token, name string }{
		{"Edg/", "Edge"}, {"EdgA/", "Edge"}, {"EdgiOS/", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser/", "Samsung Internet"},
		{"FxiOS/", "Firefox"}, {"Firefox/", "Firefox"}, {"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Version/", "Safari"},
	} {
		_, rest, ok := strings.Cut(header, b.token)
		if !ok || b.name == "Safari" && !strings.Contains(rest, "Safari/") {
			continue
		}
		end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
		if end < 0 {
			end = len(rest)
		}
		return b.name, rest[:min(end, 6)]
	}
	return "", ""
}

// decideBrowserGrouping uses the original file and function once source maps
// named them, and the message too when they could not name the function. A
// minified name means nothing and changes on every build, so without maps the
// message and the script's stable path decide.
func decideBrowserGrouping(in api.IssueEvent) groupingDecision {
	out := groupingDecision{
		parts: []string{fmt.Sprint(BrowserGroupingVersion), in.SourceKind, in.ExceptionType},
		explanation: api.IssueGroupingExplanation{
			GroupingVersion: BrowserGroupingVersion, Strategy: BrowserStrategy, SourceKind: in.SourceKind,
			ExceptionType: in.ExceptionType, Basis: "fallback", DiscriminatorKind: "none",
		},
	}
	for i, f := range in.Frames {
		if !f.InApp || f.File == "" {
			continue
		}
		if in.Symbolication != nil && in.Symbolication.MappedFrames > 0 && !browserAddress.MatchString(f.File) {
			file := groupingPath(f.File)
			out.parts = append(out.parts, "frame", file, f.Function)
			out.explanation.Basis = "failure-site"
			out.explanation.Frames = []api.IssueGroupingFrame{{FrameIndex: i, File: file, Function: f.Function}}
			if f.Function == "<anonymous>" {
				break
			}
			return out
		}
		file := stableScriptPath(f.File)
		out.parts = append(out.parts, "script", file)
		out.explanation.Basis = "browser-script"
		out.explanation.Frames = []api.IssueGroupingFrame{{FrameIndex: i, File: file}}
		break
	}
	message := strings.Join(strings.Fields(unstableValue.ReplaceAllString(in.Message, "<value>")), " ")
	out.parts = append(out.parts, "message", message)
	out.explanation.DiscriminatorKind, out.explanation.DiscriminatorValue = "message", message
	return out
}

// stableScriptPath is a script's path without the parts bundlers derive from
// its content, so the same script keeps its group across builds.
func stableScriptPath(file string) string {
	if u, err := url.Parse(strings.TrimPrefix(file, "blob:")); err == nil && u.Path != "" {
		file = u.Path
	}
	dir, base := path.Split(file)
	base = viteHash.ReplaceAllStringFunc(base, func(match string) string {
		if hash := strings.TrimSuffix(match[1:], path.Ext(match)); bundlerSuffix(hash) {
			return "-*" + path.Ext(match)
		}
		return match
	})
	return dir + scriptToken.ReplaceAllStringFunc(base, func(token string) string {
		if len(token) >= 8 && contentHash(token) {
			return "*"
		}
		return token
	})
}

// bundlerSuffix tells Vite's eight random characters from a word of a file
// name: about 1 in 500 has no digit, underscore or capital after the first.
func bundlerSuffix(suffix string) bool {
	return strings.ContainsFunc(suffix[1:], func(r rune) bool { return r == '_' || unicode.IsDigit(r) || unicode.IsUpper(r) }) || unicode.IsDigit(rune(suffix[0]))
}

// contentHash tells a hash from a word: it has a digit, or a capital after
// its first letter in a run no camel-case word has.
func contentHash(token string) bool {
	capitals := 0
	for i, r := range token {
		if unicode.IsDigit(r) {
			return true
		}
		if i > 0 && unicode.IsUpper(r) {
			capitals++
		}
	}
	return capitals >= 3
}
