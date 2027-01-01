// Command docs-links-check validates the source-side customer documentation
// contract. It extracts Gregale documentation URLs from code/specs and checks
// each route against docs/customer-pages.json. Dynamic error and CLI routes
// are matched by their longest registered prefix, while explicitly marked
// operator/security assets are recorded as external routes.
//
// A route may be marked unpublished, with the reason, when the docs site
// deliberately does not serve it: the page documents only preview or internal
// capabilities (#5709). The page of a GA or beta capability may not be.
//
// A published page may not carry operator or engineering material
// (ADR-20261028200304): decision-record references, installation flags,
// daemon names, repository paths or spec sections. That material lives in
// docs/ops/<page>-operator-notes.md. Every GA or beta capability's docs page
// must also be a registered route.
//
// Go links built from the docsBase constant and a path are static, so they must name a
// registered route exactly: the live site serves only registered routes, and
// production-us answered 404 for /docs/errors/app-startup-timeout and 40 more
// such links that the prefix rule accepted (Hunt 14 H14-90).
//
// A link's #anchor must name a heading on the published page, as the site
// renders heading ids: 189 production links pointed at sections no page had
// (plans#apps, orgs#members), so they opened at the top of the page.
package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/docsmarkers"
	"github.com/onebox-faas/faas/pkg/productcap"
)

const catalogPath = "docs/customer-pages.json"

var docsURLRE = regexp.MustCompile(`https://gregale\.dev/docs(/[A-Za-z0-9._~/%-]*)?(?:#([A-Za-z0-9._~%-]+))?`)

// docsBaseRE finds Go links built from pkg/api's docsBase constant.
var docsBaseRE = regexp.MustCompile(`docsBase\s*\+\s*"(/[A-Za-z0-9._~/%-]*)(?:#([A-Za-z0-9._~%-]+))?`)

// Keep the obsolete origin split in source so the checker does not match its
// own guard. pkg/wire retains the bare host solely to normalize responses from
// older servers; no production surface may emit this URL anymore.
const legacyDocsURL = "https://docs." + "gregale.dev"

type catalog struct {
	Version int     `json:"version"`
	Routes  []route `json:"routes"`
}

type route struct {
	Path     string `json:"path"`
	Source   string `json:"source,omitempty"`
	External bool   `json:"external,omitempty"`
	// Unpublished is why the docs site does not serve this page.
	Unpublished string `json:"unpublished,omitempty"`
	// Capabilities is what unlocks an unpublished page (pkg/docsindex).
	Capabilities []string `json:"capabilities,omitempty"`
}

type link struct {
	Path string
	File string
	// Exact links must name a registered route; the prefix rule does not
	// apply to them.
	Exact bool
	// Anchor is the #fragment, without the #.
	Anchor string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "docs-links-check:", err)
		os.Exit(1)
	}
	fmt.Println("docs-links-check: OK")
}

func run() error {
	cat, err := loadCatalog()
	if err != nil {
		return err
	}
	if err := validateCatalog(cat); err != nil {
		return err
	}
	capabilities, err := productcap.Load()
	if err != nil {
		return err
	}
	if err := checkUnpublished(cat, capabilities.Capabilities); err != nil {
		return err
	}
	if err := checkCapabilityRoutes(cat, capabilities.Capabilities); err != nil {
		return err
	}
	if err := checkPublishedContent(cat, os.ReadFile); err != nil {
		return err
	}
	if err := checkRelativeLinks(cat, os.ReadFile, fileExists); err != nil {
		return err
	}
	links, err := collectLinks()
	if err != nil {
		return err
	}
	if err := checkExactLinks(cat, links); err != nil {
		return err
	}
	if err := checkAnchors(cat, links, os.ReadFile); err != nil {
		return err
	}
	seen := map[string]link{}
	for _, l := range links {
		if _, ok := seen[l.Path]; !ok {
			seen[l.Path] = l
		}
	}
	paths := make([]string, 0, len(seen))
	for path := range seen {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		r, ok := matchRoute(cat.Routes, path)
		if !ok {
			l := seen[path]
			return fmt.Errorf("%s references undocumented route %q", l.File, path)
		}
		if r.External {
			continue
		}
		if _, err := os.Stat(r.Source); err != nil {
			return fmt.Errorf("route %q source %q: %w", path, r.Source, err)
		}
	}
	return nil
}

// checkExactLinks requires every exact link to name a registered route.
func checkExactLinks(cat catalog, links []link) error {
	routes := make(map[string]bool, len(cat.Routes))
	for _, r := range cat.Routes {
		routes[r.Path] = true
	}
	for _, l := range links {
		if l.Exact && !routes[l.Path] {
			return fmt.Errorf("%s links docsBase + %q, which is no registered route; link an existing page (an #anchor may follow)", l.File, "/"+l.Path)
		}
	}
	return nil
}

func loadCatalog() (catalog, error) {
	b, err := os.ReadFile(catalogPath)
	if err != nil {
		return catalog{}, fmt.Errorf("read %s: %w", catalogPath, err)
	}
	var cat catalog
	if err := json.Unmarshal(b, &cat); err != nil {
		return catalog{}, fmt.Errorf("decode %s: %w", catalogPath, err)
	}
	return cat, nil
}

func validateCatalog(cat catalog) error {
	if cat.Version < 1 {
		return fmt.Errorf("%s version must be positive", catalogPath)
	}
	seen := map[string]bool{}
	for i, r := range cat.Routes {
		if r.Path == "" && i != 0 {
			return fmt.Errorf("%s routes[%d] root route must be first", catalogPath, i)
		}
		if seen[r.Path] {
			return fmt.Errorf("%s has duplicate route %q", catalogPath, r.Path)
		}
		seen[r.Path] = true
		if r.External == (r.Source != "") {
			return fmt.Errorf("%s route %q must have either source or external=true", catalogPath, r.Path)
		}
		if r.External && r.Unpublished != "" {
			return fmt.Errorf("%s route %q is external and cannot be unpublished", catalogPath, r.Path)
		}
	}
	return nil
}

// checkUnpublished refuses an unpublished route that is the docs page of a GA
// or beta capability: customers can use those, so their page must be served.
func checkUnpublished(cat catalog, capabilities []productcap.Capability) error {
	for _, capability := range capabilities {
		if capability.Maturity != productcap.MaturityGA && capability.Maturity != productcap.MaturityBeta {
			continue
		}
		path, ok := strings.CutPrefix(capability.DocsURL, "/docs/")
		if !ok {
			continue
		}
		path, _, _ = strings.Cut(path, "#")
		if r, ok := matchRoute(cat.Routes, strings.TrimSuffix(path, "/")); ok && r.Unpublished != "" {
			return fmt.Errorf("%s route %q is unpublished (%s) but documents %s capability %s; publish the page",
				catalogPath, r.Path, r.Unpublished, capability.Maturity, capability.ID)
		}
	}
	return nil
}

func matchRoute(routes []route, path string) (route, bool) {
	var best route
	matched := false
	for _, r := range routes {
		if path != r.Path && (r.Path == "" || !strings.HasPrefix(path, r.Path+"/")) {
			continue
		}
		if !matched || len(r.Path) > len(best.Path) {
			best, matched = r, true
		}
	}
	return best, matched
}

func collectLinks() ([]link, error) {
	var links []link
	for _, root := range []string{"api", "cmd", "pkg", "docs", "deploy", "sdk"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if path == "docs/ops/evidence" || strings.HasPrefix(path, "docs/ops/evidence/") {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(path)
			switch ext {
			case ".go", ".yaml", ".yml", ".md", ".json", ".mjs", ".js", ".ts", ".py", ".html", ".service", ".toml", ".txt":
			default:
				return nil
			}
			b, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if isProductionSurface(path) && strings.Contains(string(b), legacyDocsURL) {
				return fmt.Errorf("%s emits obsolete documentation origin %q", path, legacyDocsURL)
			}
			for _, match := range docsURLRE.FindAllStringSubmatch(string(b), -1) {
				route := strings.Trim(match[1], "/")
				route = strings.TrimRight(route, ".,;:!?)]}'\"")
				links = append(links, link{Path: route, File: path, Anchor: strings.TrimRight(match[2], ".,;:!?)]}'\"")})
			}
			if ext == ".go" && isProductionSurface(path) {
				for _, match := range docsBaseRE.FindAllStringSubmatch(string(b), -1) {
					links = append(links, link{Path: strings.Trim(match[1], "/"), File: path, Exact: true, Anchor: match[2]})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return links, nil
}

func isProductionSurface(path string) bool {
	if path == "pkg/wire/docs.go" || strings.HasSuffix(path, "_test.go") {
		return false
	}
	if strings.HasPrefix(path, "docs/") || strings.Contains(path, "/testdata/") {
		return false
	}
	return true
}

// checkCapabilityRoutes requires the docs page of every GA or beta capability
// to be a registered route: the CLI and API errors link customers there.
func checkCapabilityRoutes(cat catalog, capabilities []productcap.Capability) error {
	for _, capability := range capabilities {
		if capability.Maturity != productcap.MaturityGA && capability.Maturity != productcap.MaturityBeta {
			continue
		}
		path, ok := strings.CutPrefix(strings.TrimPrefix(capability.DocsURL, "https://gregale.dev"), "/docs")
		if !ok {
			continue
		}
		path, _, _ = strings.Cut(path, "#")
		path = strings.Trim(path, "/")
		if _, ok := matchRoute(cat.Routes, path); !ok {
			return fmt.Errorf("%s capability %s documents %s, which is no route in %s; add the route",
				capability.Maturity, capability.ID, capability.DocsURL, catalogPath)
		}
	}
	return nil
}

// checkAnchors requires the #anchor of every production link to a published
// page to name one of the page's headings. Links to unpublished, external or
// prefix-matched routes are not judged.
func checkAnchors(cat catalog, links []link, read func(string) ([]byte, error)) error {
	sources := map[string]string{}
	for _, r := range cat.Routes {
		if r.Source != "" && !r.External && r.Unpublished == "" {
			sources[r.Path] = r.Source
		}
	}
	anchors := map[string]map[string]bool{}
	var findings []string
	seen := map[string]bool{}
	for _, l := range links {
		source, ok := sources[l.Path]
		if l.Anchor == "" || !ok || !isProductionSurface(l.File) {
			continue
		}
		if anchors[source] == nil {
			b, err := read(source)
			if err != nil {
				return fmt.Errorf("route %q source %q: %w", l.Path, source, err)
			}
			anchors[source] = headingAnchors(string(b))
		}
		if anchors[source][l.Anchor] {
			continue
		}
		if f := fmt.Sprintf("%s links %s#%s, but %s has no such heading", l.File, l.Path, l.Anchor, source); !seen[f] {
			seen[f] = true
			findings = append(findings, f)
		}
	}
	if len(findings) > 0 {
		sort.Strings(findings)
		return fmt.Errorf("links open at the top of the page instead of their section; link an existing heading or the page itself:\n  %s",
			strings.Join(findings, "\n  "))
	}
	return nil
}

var (
	fenceRE       = regexp.MustCompile("^\\s*(`{3,}|~{3,})")
	headingRE     = regexp.MustCompile(`^#{2,4}\s+(.+?)\s*#*\s*$`)
	mdLinkRE      = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	anchorDropRE  = regexp.MustCompile(`[^A-Za-z0-9_\s-]`)
	anchorSpaceRE = regexp.MustCompile(`\s+`)
)

// headingAnchors returns the ids the docs site gives a page's level 2 to 4
// headings outside fenced code: the heading's text, lowercased, without
// punctuation, with spaces as hyphens (slugifyHeading in the site).
func headingAnchors(markdown string) map[string]bool {
	out := map[string]bool{}
	fence := ""
	for _, line := range strings.Split(markdown, "\n") {
		if m := fenceRE.FindStringSubmatch(line); m != nil {
			if fence == "" {
				fence = m[1]
			} else if m[1][0] == fence[0] && len(m[1]) >= len(fence) {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		m := headingRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		text := mdLinkRE.ReplaceAllString(m[1], "$1")
		text = strings.NewReplacer("`", "", "*", "").Replace(text)
		text = anchorDropRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(text)), "")
		out[anchorSpaceRE.ReplaceAllString(text, "-")] = true
	}
	return out
}

// checkPublishedContent refuses internal material on every page the docs
// site serves.
func checkPublishedContent(cat catalog, read func(string) ([]byte, error)) error {
	var findings []string
	seen := map[string]bool{}
	for _, r := range cat.Routes {
		if r.Source == "" || r.Unpublished != "" || seen[r.Source] {
			continue
		}
		seen[r.Source] = true
		b, err := read(r.Source)
		if err != nil {
			return fmt.Errorf("route %q source %q: %w", r.Path, r.Source, err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, m := range docsmarkers.Internal(line) {
				findings = append(findings, fmt.Sprintf("%s:%d: published page %q mentions internal %q", r.Source, i+1, r.Path, m))
			}
		}
	}
	if len(findings) > 0 {
		return fmt.Errorf("move operator material to docs/ops/<page>-operator-notes.md (ADR-20261028200304):\n  %s",
			strings.Join(findings, "\n  "))
	}
	return nil
}

// markdownLinkRE matches an inline Markdown link target.
var markdownLinkRE = regexp.MustCompile(`\]\(([^)\s]+)`)

// fencedCodeRE and inlineCodeRE match code, whose text is not links.
var (
	fencedCodeRE = regexp.MustCompile("(?s)```.*?```")
	inlineCodeRE = regexp.MustCompile("`+[^`]*`+")
)

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// checkRelativeLinks requires every relative link on a published page to name
// a file that exists. The docs site maps a link to a published page's source
// onto that page and any other file onto GitHub, so `[Jobs](jobs)` (no `.md`)
// shipped as a GitHub 404 in llms-full.txt from crons.md, event-driven.md and
// edge-rules.md.
func checkRelativeLinks(cat catalog, read func(string) ([]byte, error), exists func(string) bool) error {
	var findings []string
	seen := map[string]bool{}
	for _, r := range cat.Routes {
		if r.Source == "" || r.Unpublished != "" || seen[r.Source] {
			continue
		}
		seen[r.Source] = true
		b, err := read(r.Source)
		if err != nil {
			return fmt.Errorf("route %q source %q: %w", r.Path, r.Source, err)
		}
		text := fencedCodeRE.ReplaceAllStringFunc(string(b), func(block string) string {
			return strings.Repeat("\n", strings.Count(block, "\n"))
		})
		for i, line := range strings.Split(text, "\n") {
			line = inlineCodeRE.ReplaceAllString(line, "")
			for _, m := range markdownLinkRE.FindAllStringSubmatch(line, -1) {
				target, _, _ := strings.Cut(m[1], "#")
				if target == "" || strings.HasPrefix(target, "/") || strings.Contains(target, ":") {
					continue
				}
				if p := filepath.Join(filepath.Dir(r.Source), target); !exists(p) {
					findings = append(findings, fmt.Sprintf("%s:%d: link %q names no file (%s)", r.Source, i+1, m[1], p))
				}
			}
		}
	}
	if len(findings) > 0 {
		return fmt.Errorf("published pages link to missing files; link the source file, e.g. jobs.md:\n  %s",
			strings.Join(findings, "\n  "))
	}
	return nil
}
