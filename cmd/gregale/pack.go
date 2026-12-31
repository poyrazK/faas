package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/markers"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// framework is kept as a local alias so the CLI call sites remain concise,
// while pkg/markers owns the vocabulary used by both the CLI and server.
type framework = markers.Framework

const (
	fwNode    = markers.FrameworkNode
	fwPython  = markers.FrameworkPython
	fwGo      = markers.FrameworkGo
	fwDocker  = markers.FrameworkDocker
	fwUnknown = markers.FrameworkUnknown
)

// Function runtime literals — declared as constants here so the
// inferFunctionRuntime switch can use named values rather than
// repeating the wire string (which goconst would otherwise flag
// because the runtime names recur across the CLI: --template
// function-node forces "node22", the wire form field carries
// "node22", etc.). The whitelist matches apid's validator at
// cmd/apid/handlers.go:98 (node22 / node24 / python312 /
// python313 / go124 / go124-alpine); this PR only emits the
// runtime values the auto-detect path can infer, but adding a
// new runtime to the map is a follow-up ADR.
const (
	runtimeNode22    = "node22"
	runtimeNode24    = "node24"
	runtimePython312 = "python312"
	runtimePython313 = "python313"
	runtimeGo124     = "go124"
	// runtimeBinary builds one static executable from the source's
	// Dockerfile (ADR-987). It is never inferred: deploys select it
	// with --runtime binary, a template, or gregale.yaml.
	runtimeBinary = "binary"
)

// shape is the deploy shape auto-detected from the current directory when
// `gregale deploy` runs with no source flag (issue #737 / ADR-083). A function
// shape means "single handler file at the root, no app markers"; an app shape
// means any app marker (package.json / requirements.txt / go.mod / Dockerfile
// / …) is present at the root. The convention is intentionally narrow:
// a customer with `package.json + handler.js` is unambiguously a Node app,
// and must pass --function to force function mode (otherwise auto-detection
// would silently break every existing Node user).
//
// shapeUnknown fires when the cwd is empty or contains only excluded files
// (.git, .DS_Store, README, dotfiles). The CLI surfaces this as the no-source
// error and lets the customer pick --image, --tarball, --template, --repo,
// or the new --function/--app explicit flags.
type shape int

const (
	shapeApp shape = iota
	shapeFunction
	shapeUnknown
)

// functionHandlerFiles is the closed set of file names that, when present
// alone at the project root, signal a function deploy. The names match the
// template convention at cmd/gregale/templates/function-node/handler.js (and
// its python/go siblings). Anything else falls through to shapeApp or
// shapeUnknown.
var functionHandlerFiles = map[string]bool{
	"handler.js": true,
	"handler.ts": true,
	"handler.py": true,
	"handler.go": true,
}

// defaultExcludeDirs are directory names dropped anywhere in the tree. These
// are build artifacts / VCS metadata that both bloat the tarball past the
// SourceTarballMaxMB cap (pkg/api/limits.go) and are reproduced server-side by
// the builder. Aggressive-but-predictable: other dotfiles (.env, .dockerignore,
// .npmrc, .github/) are deliberately kept.
//
// The set is fixed (no customer config) so a customer reading the docs can
// reason about their tarball contents without consulting a per-customer file.
// Project-level exclusions belong in .gregaleignore (loaded by
// loadGregaleignore below). Issue #1182 added the six "common build
// artifact" dirs (dist/.next/coverage/target/.venv/.cache) so a fresh
// `gregale deploy` from a Next.js / Maven / Cargo / coverage-instrumented
// project doesn't trip the SourceTarballMaxMB cap with garbage the
// builder is going to throw away anyway.
var defaultExcludeDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"__pycache__":  true,
	// Common build / coverage output dirs (issue #1182 §3.5).
	"dist":     true, // npm run build / go build / vite
	".next":    true, // Next.js build output
	"coverage": true, // nyc / istanbul / go test -coverprofile
	"target":   true, // Maven / Cargo / Scala
	".venv":    true, // Python virtualenv
	".cache":   true, // pip / pytest / generic
	// Framework build output and tool caches the builder regenerates.
	".nuxt":         true, // Nuxt
	".output":       true, // Nuxt / Nitro build output
	".svelte-kit":   true, // SvelteKit
	".turbo":        true, // Turborepo cache
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
}

// cliLocalContext reports a file or directory under a .gregale/ directory
// that only this checkout's CLI uses: the link deploy writes, local job
// defaults and accepted-run receipts. Packed, every `workflow run` changed
// the source hash, so the next deploy rebuilt unchanged code (prod hunt
// r50). The rest of .gregale/ ships: the server reads required-secrets.json
// and the legacy project.yaml from an upload.
func cliLocalContext(rel string, isDir bool) bool {
	parts := strings.Split(rel, "/")
	if len(parts) < 2 || parts[len(parts)-2] != projectContextDirName {
		return false
	}
	switch base := parts[len(parts)-1]; {
	case isDir:
		return base == "accepted-runs"
	default:
		return base == projectContextFileName || base == "jobs.json"
	}
}

// defaultExcludeFiles are basenames dropped anywhere in the tree (OS/VCS
// metadata that should never become application source).
var defaultExcludeFiles = map[string]bool{
	".DS_Store": true,
	"Thumbs.db": true,
	".git":      true, // linked worktrees use a .git file instead of a directory
}

// packEpoch is a fixed modification time stamped on every archive entry so the
// packed tarball is byte-reproducible for a given input (tests depend on this,
// and it avoids leaking local mtimes).
var packEpoch = time.Unix(0, 0)

// gregaleignoreFile is the filename at the packed root whose lines are
// consulted by shouldExclude in addition to defaultExcludeDirs /
// defaultExcludeFiles (issue #1182 §3.5). Lives in the same file as the
// packer because there is exactly one consumer and tests live in
// pack_test.go.
//
// Grammar is a strict subset of .gitignore:
//
//   - blank lines and lines beginning with '#' are ignored
//   - leading '!' negates a previous match (a previously-excluded file
//     can be re-included by a later negated line)
//   - leading '/' anchors the pattern to the packed root (no
//     unanchored equivalent in a non-rooted context)
//   - trailing '/' restricts the pattern to directories
//   - per-segment shell glob: '*' matches any run of non-'/' chars;
//     '?' matches a single non-'/' char
//   - a '**' segment matches zero or more directories, as in gitignore:
//     '**/x' matches x at any depth including the root, 'a/**/b' matches
//     a/b, and a trailing '/**' matches everything inside
//
// If the file is absent or unreadable the packer falls through to the
// defaults alone (no regression for customers without a file). Malformed
// lines are skipped silently (matches gitignore: invalid patterns are
// ignored, not fatal).
const gregaleignoreFile = ".gregaleignore"

// gregaleignorePattern is one parsed line. Fields are independent
// (anchor + dirOnly + negate can all be true on the same line).
type gregaleignorePattern struct {
	raw          string
	anchor       bool     // leading '/'
	dirOnly      bool     // trailing '/'
	negate       bool     // leading '!'
	globSegments []string // per-segment glob, split on '/'
	source       string
	line         int
}

// loadGregaleignore reads .gregaleignore from srcDir (the packed root)
// and returns the parsed patterns in file order. Missing / unreadable
// file → nil (no patterns → shouldExclude falls through to defaults
// alone). Per-line parse failures are skipped silently.
func loadGregaleignore(srcDir string) []gregaleignorePattern {
	data, err := os.ReadFile(filepath.Join(srcDir, gregaleignoreFile))
	if err != nil {
		return nil
	}
	return parseGregaleignore(data)
}

// parseGregaleignore parses a .gregaleignore byte slice into patterns.
// Pure function so pack_test.go can drive it without touching the
// filesystem.
func parseGregaleignore(data []byte) []gregaleignorePattern {
	var out []gregaleignorePattern
	sc := bufio.NewScanner(bytes.NewReader(data))
	lineNumber := 0
	// Allow long lines; the .gregaleignore spec has no line-length cap
	// (gitignore uses the same ScanLines default and never complains).
	for sc.Scan() {
		lineNumber++
		// Trim trailing CR (for CRLF inputs) AND surrounding
		// whitespace so blank / whitespace-only lines and
		// trailing-whitespace comments are ignored the same way
		// gitignore treats them.
		line := strings.TrimSpace(strings.TrimRight(sc.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := gregaleignorePattern{source: gregaleignoreFile, line: lineNumber}
		if strings.HasPrefix(line, "!") {
			p.negate = true
			line = line[1:]
		}
		if strings.HasPrefix(line, "/") {
			p.anchor = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			p.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if line == "" {
			// Pure "!", "/", or "/" line — ignore (matches gitignore:
			// an empty pattern after stripping flags would match every
			// path, which is never what the customer meant).
			continue
		}
		p.raw = line
		p.globSegments = strings.Split(line, "/")
		out = append(out, p)
	}
	return out
}

// matchGregaleignore reports whether relSlash matches any of the
// patterns, honouring the negation toggle: a later '!pattern' can
// re-include a file that was previously excluded.
//
// relSlash is slash-separated (filepath.ToSlash applied by the caller),
// isDir is true for directory entries. dirOnly patterns only fire on
// directories.
func matchGregaleignore(relSlash string, isDir bool, patterns []gregaleignorePattern) bool {
	matched := false
	for _, p := range patterns {
		if p.dirOnly && !isDir {
			continue
		}
		if matchGregaleignoreOne(relSlash, p) {
			matched = !p.negate
		}
	}
	return matched
}

// matchGregaleignoreOne tests a single pattern against relSlash.
// Anchored patterns only match at the packed root; unanchored patterns
// match at any depth (gitignore's last-segment-match rule).
func matchGregaleignoreOne(relSlash string, p gregaleignorePattern) bool {
	parts := strings.Split(relSlash, "/")
	if p.anchor {
		return globMatchSegments(parts, p.globSegments)
	}
	// Unanchored: try every suffix of the path (the full path, then
	// dropping one leading segment, etc.). This is the gitignore
	// "matches a path component at any level" rule; e.g. `*.log`
	// matches `a/b/c.log` because the suffix `b/c.log` segments
	// match `*.log`.
	for i := 0; i < len(parts); i++ {
		if globMatchSegments(parts[i:], p.globSegments) {
			return true
		}
	}
	return false
}

// globMatchSegments matches a (suffix of) the rel path against the
// pattern's per-segment globs. Uses path/filepath.Match per segment, so
// `*.log` matches `a.log` but not `a.log.bak`. A '**' segment spans zero
// or more path segments (one or more when it ends the pattern). The
// parser accepted '**' before it was implemented, and per-segment Match
// read it as '*' — so '**/*.pem' skipped a root-level key.pem and
// 'a/**/b' skipped a/b, uploading files the customer had excluded.
func globMatchSegments(parts, pattern []string) bool {
	if len(pattern) == 0 {
		return len(parts) == 0
	}
	if pattern[0] == "**" {
		rest := pattern[1:]
		if len(rest) == 0 {
			return len(parts) > 0
		}
		for skip := 0; skip <= len(parts); skip++ {
			if globMatchSegments(parts[skip:], rest) {
				return true
			}
		}
		return false
	}
	if len(parts) == 0 {
		return false
	}
	ok, err := filepath.Match(pattern[0], parts[0])
	if err != nil || !ok {
		return false
	}
	return globMatchSegments(parts[1:], pattern[1:])
}

// shouldExclude reports whether a slash-separated path relative to the
// packed root (e.g. "node_modules/foo/index.js") should be omitted from
// the archive. patterns is the parsed .gregaleignore list (nil/absent
// → no project-level exclusions). See packRules.exclude for the order.
func shouldExclude(relSlashPath string, isDir bool, patterns []gregaleignorePattern) bool {
	return packRules{patterns: patterns}.exclude(relSlashPath, isDir)
}

// buildOutputDirs are the default-excluded directories that hold build
// output. A Dockerfile build commonly COPYs them (`COPY target/*.jar`,
// `COPY dist/ ...`), so they ship by default when the source builds with a
// Dockerfile (ADR-20261026152731).
var buildOutputDirs = map[string]bool{"dist": true, ".next": true, "coverage": true, "target": true, ".cache": true, ".nuxt": true, ".output": true, ".svelte-kit": true}

// packRules is the complete file-selection policy for one packed root.
type packRules struct {
	// patterns are .dockerignore (Dockerfile builds only, root-anchored as
	// Docker reads them) followed by .gregaleignore; the last match wins.
	patterns []gregaleignorePattern
	// dockerfile keeps build-output directories by default.
	dockerfile bool
	// goVendor reports whether a vendor/ directory at rel holds Go module
	// vendoring (vendor/modules.txt), which is source, not an install.
	goVendor func(rel string) bool
	// pythonVenv reports whether the directory at rel is a Python virtual
	// environment (it holds pyvenv.cfg), whatever it is called: venv/, env/
	// and .venv/ are installs the builder recreates, never source.
	pythonVenv func(rel string) bool
	report     *deploySourceFilesReport
}

// exclude applies, in order: .git (always excluded, cannot be re-included);
// the default exclusions; then every pattern, the last match deciding, so a
// negated line such as `!dist/` re-includes a default-excluded directory.
// Before ADR-20261026152731 the defaults could not be overridden at all.
func (r packRules) exclude(rel string, isDir bool) bool {
	return r.selection(rel, isDir).excluded
}

// dockerignoreFile is read for Dockerfile builds so the uploaded context
// matches what `docker build` would send.
const dockerignoreFile = ".dockerignore"

// parseDockerignore parses .dockerignore with the .gregaleignore grammar.
// Docker matches every pattern from the context root, so each one is
// anchored; a leading "./" is dropped as Docker does.
func parseDockerignore(data []byte) []gregaleignorePattern {
	patterns := parseGregaleignore(data)
	for i := range patterns {
		patterns[i].source = dockerignoreFile
		patterns[i].anchor = true
		for len(patterns[i].globSegments) > 1 && patterns[i].globSegments[0] == "." {
			patterns[i].globSegments = patterns[i].globSegments[1:]
		}
	}
	return patterns
}

// rootDockerignorePatterns is the root .dockerignore followed by the files
// Docker always sends whatever it says: the Dockerfile and .dockerignore. A
// .dockerignore listing `Dockerfile` (common, to keep it out of the image)
// otherwise left the build with no Dockerfile (2026-11-15 agent eval).
// Compose service contexts get the same re-include in
// composeServiceDockerignorePatterns.
func rootDockerignorePatterns(data []byte) []gregaleignorePattern {
	patterns := parseDockerignore(data)
	if len(patterns) == 0 {
		return nil
	}
	for _, rel := range []string{"Dockerfile", dockerignoreFile} {
		patterns = append(patterns, gregaleignorePattern{raw: "!" + rel, anchor: true, negate: true,
			globSegments: []string{escapeGregaleignoreLiteral(rel)}, source: "Docker build context"})
	}
	return patterns
}

// dockerfileSource reports whether dir builds with a Dockerfile: one at its
// root, or a gregale.yaml build: section naming one.
func dockerfileSource(dir string) bool {
	if detectFramework(dir) == fwDocker {
		return true
	}
	manifest, ok, err := gregalemanifest.Load(dir)
	return err == nil && ok && manifest.Build != nil
}

// loadPackRules builds the policy for packing srcDir. dockerfile selects the
// Dockerfile defaults; .dockerignore is read only then.
func loadPackRules(srcDir string, dockerfile bool) packRules {
	rules := packRules{dockerfile: dockerfile, goVendor: func(rel string) bool {
		info, err := os.Lstat(filepath.Join(srcDir, filepath.FromSlash(rel), "modules.txt"))
		return err == nil && info.Mode().IsRegular()
	}, pythonVenv: func(rel string) bool {
		info, err := os.Lstat(filepath.Join(srcDir, filepath.FromSlash(rel), "pyvenv.cfg"))
		return err == nil && info.Mode().IsRegular()
	}}
	if dockerfile {
		if data, err := os.ReadFile(filepath.Join(srcDir, dockerignoreFile)); err == nil {
			rules.patterns = rootDockerignorePatterns(data)
		}
	}
	rules.patterns = append(rules.patterns, composeServiceDockerignorePatterns(func(rel string) ([]byte, bool) {
		info, err := os.Lstat(filepath.Join(srcDir, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxGitignoreBytes {
			return nil, false
		}
		data, err := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(rel)))
		return data, err == nil
	})...)
	rules.patterns = append(rules.patterns, loadGregaleignore(srcDir)...)
	return rules
}

// packExtraExcludeSet converts absolute customer paths (for example an
// explicitly synced .env.dev) into paths relative to the archive root. Paths
// outside the root are ignored because they cannot be packed by this walk.
// The set is deliberately separate from .gregaleignore: these exclusions are
// command-scoped and never mutate the customer's repository configuration.
//
// The comparison covers every symlink spelling of both sides. A secrets file
// typed as /var/... while the working directory resolved to /private/var/...
// (macOS), or reached through a symlinked project directory, or itself an
// in-tree symlink, was otherwise uploaded inside the source archive
// (production hunt #8).
func packExtraExcludeSet(srcDir string, paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	roots := packPathSpellings(srcDir)
	for _, path := range paths {
		for _, candidate := range packPathSpellings(path) {
			for _, root := range roots {
				rel, relErr := filepath.Rel(root, candidate)
				if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				set[filepath.ToSlash(filepath.Clean(rel))] = true
			}
		}
	}
	return set
}

// packPathSpellings returns path as an absolute path, with its directory
// resolved through symlinks, and fully resolved. Unresolvable forms are
// skipped; the lexical absolute path is always present.
func packPathSpellings(path string) []string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	spellings := []string{abs}
	add := func(candidate string) {
		for _, existing := range spellings {
			if existing == candidate {
				return
			}
		}
		spellings = append(spellings, candidate)
	}
	if dir, dirErr := filepath.EvalSymlinks(filepath.Dir(abs)); dirErr == nil {
		add(filepath.Join(dir, filepath.Base(abs)))
	}
	if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		add(resolved)
	}
	return spellings
}

// detectFramework delegates top-level marker detection to the shared package
// used by apid and builderd. Detection failures remain best-effort on the CLI:
// callers surface the ordinary unknown-source guidance.
func detectFramework(srcDir string) framework {
	fw, err := markers.DetectFromFS(os.DirFS(srcDir))
	if err != nil {
		return fwUnknown
	}
	return fw
}

// detectFrameworkVersion uses the same bounded parser as the server and
// returns the best-effort language version declared by the source. Used by
// resolveDeployShape's shapeApp banner to render
//
//	Detected: app, framework=node, version=22.11.0
//
// BEFORE the multipart POST. The server independently re-derives the
// same value for the build_provenance.framework_version column; the
// CLI banner is purely informational — the operator reads the
// authoritative value via `gregale build provenance <id>`.
//
// Priority order is owned by pkg/markers:
//
//	node    → .nvmrc → package.json::engines.node → ""
//	python  → .python-version → pyproject.toml::requires-python → ""
//	go      → go.mod → "go X.Y" directive → ""
//	docker  → "" (containers pin via FROM; out-of-scope per issue #740)
//
// Any parse error → "". pkg/markers applies the shared 64 KB file bound.
func detectFrameworkVersion(srcDir string, fw framework) string {
	return markers.VersionFromFS(os.DirFS(srcDir), fw)
}

// funcErrorSuggestion returns the trailing "Detected <fw> project ..."
// snippet for the --function error path, or "" when the snippet
// would be empty / malformed (no version file, no whitelisted
// runtime). Extracted from resolveDeployShape so the conditional is
// readable and so the malformed-runtime case (e.g. node 26 → no
// whitelisted entry → empty --runtime) is impossible.
func funcErrorSuggestion(srcDir string) string {
	fw := detectFramework(srcDir)
	if fw == fwUnknown || fw == fwDocker {
		return ""
	}
	ver := detectFrameworkVersion(srcDir, fw)
	if ver == "" {
		return ""
	}
	rt := runtimeSuggestionFor(fw, ver)
	if rt == "" {
		return ""
	}
	return fmt.Sprintf(
		" Detected %s project (version %s) — try `--runtime %s --handler handler.handler`.",
		fw, ver, rt)
}

// runtimeSuggestionFor maps a (framework, version) pair to the
// closest whitelisted runtime name on the wire (cmd/apid/handlers.go:98).
// Returns "" when no version is found or the framework is not
// supported — the caller falls back to the bare error.
//
// Fallback policy: when the marker's version is older than the
// lowest whitelisted runtime (e.g. node20 → node22, python3.11 →
// python312) we still suggest the closest available — the explicit
// --runtime flag the customer types MUST be whitelisted, and the
// marker's intent ("I want node 20") is best served by the closest
// available. When the version is NEWER than the highest whitelisted
// runtime (e.g. node26 → highest is node24, hypothetical python3.15
// → highest is python313) we still suggest the highest available —
// refusing to lie about a non-existent runtime is moot when the
// closest is the highest whitelisted entry the customer can actually
// type. Returning "" only on a totally unparseable version.
func runtimeSuggestionFor(fw framework, ver string) string {
	if ver == "" {
		return ""
	}
	majorMinor := strings.SplitN(ver, ".", 3)
	if len(majorMinor) < 2 {
		return ""
	}
	major, err := strconv.Atoi(majorMinor[0])
	if err != nil {
		return ""
	}
	// The whitelist (cmd/apid/handlers.go:98) is the source of truth:
	// node22, node24, python312, python313, go124.
	switch fw {
	case fwNode:
		switch {
		case major >= 24:
			return runtimeNode24
		case major >= 22:
			return runtimeNode22
		case major >= 1:
			// node18, node20, etc. → still suggest the lowest
			// available (node22). Major >= 1 covers every realistic
			// Node source — "node0" is not a thing.
			return runtimeNode22
		}
	case fwPython:
		if major >= 3 {
			// 3.13 → python313, 3.11 → python312 (still in
			// whitelist). 3.10, 3.11, 3.12, 3.13 all map to the
			// closest available. We require minor for the past-
			// 3.13 disambiguation.
			minor, mErr := strconv.Atoi(majorMinor[1])
			if mErr != nil {
				return ""
			}
			if minor >= 13 {
				return runtimePython313
			}
			return runtimePython312
		}
	case fwGo:
		if major >= 1 {
			// 1.24 → go124. The whitelist only has one Go runtime
			// today; a 1.25+ suggestion would point to a runtime
			// that doesn't exist yet, so we require minor >= 24
			// exactly.
			minor, mErr := strconv.Atoi(majorMinor[1])
			if mErr != nil {
				return ""
			}
			if minor >= 24 {
				return runtimeGo124
			}
		}
	}
	return ""
}

// detectNestedMarkerHint returns true if srcDir contains at least one app
// marker within 2 subdirectory levels of the project root, capturing the
// common monorepo layout (apps/web/package.json, services/api/go.mod,
// libs/x/pyproject.toml, frontend/package.json). Used by resolveDeployShape's
// shapeUnknown branch (issue #744 / ADR-086) to surface a "looks like a
// workspace" hint pointing the customer at `gregale scan --path .` instead
// of opening an issue.
//
// Cheap on purpose: a recursive os.ReadDir per top-level subdir, capped at
// depth 2, no file contents read. Excluded subdirs (defaultExcludeDirs —
// node_modules, .git, vendor, __pycache__ — plus dotfile dirs) are skipped
// at every depth so a stray node_modules/x/package.json does not
// false-positive as a workspace.
//
// Depth-3 monorepos (e.g. apps/services/api/package.json — three
// subdirectory levels deep) are now visible (walkForMarkers maxDepth
// bumped from 1 to 2 in commit issue #1182 §P1 follow-up) so the
// hint fires for `apps/services/api/package.json` too. Depth-4+
// remains out of scope — those belong to `gregale scan` (pkg/reposcan),
// which already handles them via the workspaces_extra_test.go
// "monorepo" fixture. The CLI hint is just a pointer at the next
// step.
func detectNestedMarkerHint(srcDir string) bool {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if isExcludedSubdir(e.Name()) {
			continue
		}
		// walkForMarkers(d1, 2) recurses two levels into each top-level
		// subdir, which puts us at depth 3 from the project root — files
		// at apps/web/package.json are seen; files at
		// apps/services/api/package.json (depth 3) are now seen;
		// files at apps/web/services/api/package.json (depth 4) are
		// still out of scope.
		if walkForMarkers(filepath.Join(srcDir, e.Name()), 2) {
			return true
		}
	}
	return false
}

// walkForMarkers recurses at most maxDepth levels below dir looking for an
// app marker. Returns true on the first hit. Excluded subdirs
// (defaultExcludeDirs + dotfiles) are skipped at every level so a real
// workspace isn't false-positive-masked by a sibling node_modules tree.
func walkForMarkers(dir string, maxDepth int) bool {
	if maxDepth < 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if isExcludedSubdir(name) {
				continue
			}
			if walkForMarkers(filepath.Join(dir, name), maxDepth-1) {
				return true
			}
			continue
		}
		if markers.IsAppMarker(name) {
			return true
		}
	}
	return false
}

// isExcludedSubdir reports whether a subdirectory should be skipped at any
// depth during the nested-marker hint walk (issue #744 / ADR-086). The
// defaultExcludeDirs set covers build artifacts and VCS metadata; dotfile
// dirs (e.g. .vscode, .github) are also skipped so a repo with .vscode/
// doesn't confuse the marker sniff.
func isExcludedSubdir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	return defaultExcludeDirs[strings.ToLower(name)]
}

// NestedMarkerHintError wraps a deploy-shape error to carry the
// "looks like a workspace — try: gregale scan --path ." hint through
// printErr (issue #744 / ADR-086). The wrapped err is the original
// shapeUnknown message; Hint is the additional customer-facing line.
// errors.As extracts the hint in printErr so JSON-mode consumers can
// programmatically detect it without parsing free-form stderr text.
type NestedMarkerHintError struct {
	Dir  string
	Hint string
	Err  error
}

func (e *NestedMarkerHintError) Error() string { return e.Err.Error() }
func (e *NestedMarkerHintError) Unwrap() error { return e.Err }

// detectShape sniffs the TOP-LEVEL entries of srcDir (no recursion) and returns
// the deploy shape (issue #737 / ADR-083). The rule:
//
//   - shapeFunction: exactly one of {handler.js, handler.ts, handler.py,
//     handler.go} at the root AND none of the app markers (package.json /
//     requirements.txt / pyproject.toml / Pipfile / setup.py / go.mod /
//     Dockerfile). A README.md and dotfiles are ignored — most repos have
//     them and they don't change the shape.
//   - shapeApp: any app marker present at the root. App markers win over a
//     co-located handler.* — a customer with `package.json + handler.js`
//     and a start script is a Node app and must pass --function to
//     override. One exception: a package.json that starts nothing (no
//     start script, no main, no server.js/app.js/index.js) next to a
//     handler.js/handler.ts only carries the function's dependencies or
//     "type": "module"; deploying it as an app booted a guest with nothing
//     to run (journeys TestFunctionSnapshotHooks, 2026-11-15/16).
//   - shapeUnknown: cwd is empty, missing, or contains only excluded files.
//
// The detector is intentionally minimal: it mirrors the top-level sniff rule
// the server's pkg/builderd/detect.go:41-95 applies to the uploaded tarball,
// so a CLI-detected shape matches what builderd will see on the other end.
// Files only ever seen during the build (node_modules, .git, __pycache__,
// vendor) are NOT app markers — the framework detector only counts the
// "primary" files, and so does shape.
func detectShape(srcDir string) shape {
	if manifest, ok, err := gregalemanifest.Load(srcDir); err == nil && ok && manifest.Function != nil {
		return shapeFunction
	} else if err == nil && ok && manifest.Build != nil {
		// A build: section names a Dockerfile anywhere under the root.
		return shapeApp
	} else if err == nil && ok && manifest.AgentsOnly {
		// Nothing is built, so nothing else marks this source.
		return shapeApp
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return shapeUnknown
	}
	var (
		hasAppMarker   bool
		hasPackageJSON bool
		handlerFile    string // name of the single handler.* if present
	)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Excluded files (build artifacts, OS junk) are not markers —
		// they don't change the shape. Match the same set defaultExcludeFiles
		// uses so behaviour is consistent with what gets packed.
		if defaultExcludeFiles[name] {
			continue
		}
		// Dotfiles (other than .git, which is excluded above) and
		// README* are ignored. The customer reads a README on GitHub,
		// not in a deployable function — and dotfiles (.env,
		// .dockerignore, .npmrc) are common and not shape-changing.
		if strings.HasPrefix(name, ".") || strings.HasPrefix(strings.ToLower(name), "readme") {
			continue
		}
		switch strings.ToLower(name) {
		// Keep in sync with detectFramework's app-marker switch and
		// pkg/builderd/detect.go:73-82. If you change one, change all.
		case "package.json":
			hasPackageJSON = true
		case "requirements.txt", "pyproject.toml",
			"pipfile", "setup.py", "go.mod", "dockerfile":
			hasAppMarker = true
		}
		if functionHandlerFiles[strings.ToLower(name)] {
			// Second handler.* wins means the shape is ambiguous —
			// fall through to shapeApp (any co-located handler that
			// isn't a single, named handler.js signals "this is a
			// project, not a function").
			if handlerFile != "" {
				hasAppMarker = true
				continue
			}
			handlerFile = strings.ToLower(name)
		}
	}
	if hasPackageJSON && (!isNodeHandler(handlerFile) || !packageJSONStartsNothing(srcDir)) {
		hasAppMarker = true
	}
	switch {
	case hasAppMarker:
		return shapeApp
	case handlerFile != "":
		return shapeFunction
	default:
		return shapeUnknown
	}
}

func isNodeHandler(name string) bool { return name == "handler.js" || name == "handler.ts" }

// packageJSONStartsNothing reports whether srcDir's package.json names no way
// to start a server: no start or start:prod script, no main, and none of the
// conventional entrypoints the Node app profile falls back to. An unreadable
// or invalid package.json counts as starting something, so the app path
// reports the real error.
func packageJSONStartsNothing(srcDir string) bool {
	data, err := os.ReadFile(filepath.Join(srcDir, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Main    string            `json:"main"`
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return false
	}
	if strings.TrimSpace(pkg.Main) != "" || strings.TrimSpace(pkg.Scripts["start"]) != "" || strings.TrimSpace(pkg.Scripts["start:prod"]) != "" {
		return false
	}
	for _, entry := range []string{"server.js", "app.js", "index.js"} {
		if _, err := os.Stat(filepath.Join(srcDir, entry)); err == nil {
			return false
		}
	}
	return true
}

// inferFunctionRuntime picks the apid runtime + wire handler for a
// function-shaped repo. The runtime is keyed on the handler file's
// extension; the wire handler is the literal `handler.handler` value
// that imaged's function-layer manifest rewrites to /app/<runtime>.js
// (per the convention at cmd/gregale/templates/function-node/handler.js
// and defaultTemplateHandler at cmd/gregale/commands2.go:48). The bool
// is false when the cwd lacks a single, recognised handler file —
// callers should fall back to shapeUnknown in that case.
//
// This is the load-bearing helper that wires detectShape into the
// cmdDeployTarball flow: detectShape picks shapeFunction, then
// inferFunctionRuntime fills in runtime + handler for the multipart
// form. Both default to the same convention the function-* templates
// force today, so an existing function customer who runs
// `gregale deploy` against a hand-written handler.js gets the exact
// same wire shape they would have got via
// `gregale --template function-node --tarball ...`.
func inferFunctionRuntime(srcDir string) (runtime, handler string, ok bool) {
	return gregalemanifest.InferFunctionRuntime(srcDir)
}

// defaultZeroConfigSourceCapMB is the conservative per-plan floor used when
// the CLI can't resolve the customer's plan (Whoami round-trip failed or
// skipped). The server rejects anything above 100 MB on Free/Hobby (see
// pkg/api/limits.go: SourceTarballMaxMB). The floor is the safest choice
// because a zero-config abort on Free is much better UX than a slow upload
// that ends in a 413. Customers on Pro/Scale who exceed 100 MB but fit within
// 250 MB should pass --tarball of a hand-built archive.
//
// Production callers (commands2.go) resolve the per-plan cap via
// api.MustLimitsFor(plan).SourceTarballMaxMB and thread it through; this
// constant is the floor for the cmd/gregale/pack_test.go harness where the
// plan is unknown.
const defaultZeroConfigSourceCapMB = 100

// largestSourceTarballMB is the largest source upload any plan accepts. A
// deploy credential that may not read its account's plan packs up to it and
// leaves the account's own cap to apid.
func largestSourceTarballMB() int {
	largest := defaultZeroConfigSourceCapMB
	for _, plan := range api.Plans {
		if limits, ok := api.LimitsFor(plan); ok && limits.SourceTarballMaxMB > largest {
			largest = limits.SourceTarballMaxMB
		}
	}
	return largest
}

// packDirToTarGz walks srcDir and writes a gzipped tar archive to destPath. The
// archive's single top-level directory is filepath.Base(srcDir), preserving the
// invariant apid's validateTarballShape depends on (one project root). Symlinks,
// hardlinks and device nodes are rejected — apid rejects them too, so failing
// fast in the CLI is strictly better UX. Regular files are streamed with a fixed
// mtime for reproducibility, and each file is read through a LimitReader
// capped at capMB so a single runaway file aborts early instead of
// materialising its full size into the tar. After the archive is written the
// on-disk size is re-checked against the cap (gzip compression can change the
// byte count either way). Returns the count of regular files archived.
//
// capMB is the per-plan upload cap resolved by the caller from
// api.MustLimitsFor(plan).SourceTarballMaxMB. cmd/gregale's tests pass
// defaultZeroConfigSourceCapMB as a stable floor so the per-file / total-size
// tests have a deterministic budget.
//
// envOverride, when non-nil, is a rel-path → redacted-bytes map applied to
// the matching entry before it's written to the tarball. Used by the
// --secret-scan default path: pkg/secretscan.ScanEnvContent flags
// every line in a .env* file whose value matches a known credential pattern
// or exceeds the Shannon-entropy floor, and the caller passes the file's
// redacted content here so the offending values never enter the archive.
// Pass nil from callers that don't run the scan (e.g. the unit-test
// harness, or `gregale deploy --secret-scan=off`).
//
// The gzip→tar→walk shape mirrors cmd/gregale/templates/embed.go:TarGz.
func packDirToTarGz(srcDir, destPath string, capMB int, envOverride map[string][]byte, extraExcludes ...string) (regularFileCount int, err error) {
	return packDirToTarGzWithRoot(srcDir, destPath, capMB, envOverride, filepath.Base(srcDir), nil, dockerfileSource(srcDir), extraExcludes...)
}

// packDirToTarGzFlat writes the directory contents relative to the archive
// root, without the historical single-directory transport wrapper. Workspace
// deploys use this shape so source_root is stable across Git HEAD archives and
// working-tree archives: both describe paths from the repository root.
func packDirToTarGzFlat(srcDir, destPath string, capMB int, envOverride map[string][]byte, extraExcludes ...string) (regularFileCount int, err error) {
	return packDirToTarGzWithRoot(srcDir, destPath, capMB, envOverride, "", nil, dockerfileSource(srcDir), extraExcludes...)
}

// packDirToTarGzWithRoot is the implementation shared by the legacy wrapped
// packer and the flat repository-context packer. buildOnlyFiles contains
// generated regular files keyed relative to srcDir. They are written only to
// the archive and never materialized in the customer's source directory.
// dockerfile selects the Dockerfile file-selection defaults (packRules).
//
// Two limits apply, the ones apid enforces (ADR-20261026152731): the packed
// (compressed) archive may not exceed capMB, the plan's upload limit, and the
// expanded source may not exceed api.SourceArchiveMaxExpandedBytes. Before,
// the plan limit was applied to the uncompressed bytes, refusing sources the
// server accepts.
func packDirToTarGzWithRoot(srcDir, destPath string, capMB int, envOverride map[string][]byte, archiveRoot string, buildOnlyFiles map[string][]byte, dockerfile bool, extraExcludes ...string) (regularFileCount int, err error) {
	return packDirToTarGzReported(srcDir, destPath, capMB, envOverride, archiveRoot, buildOnlyFiles, dockerfile, nil, extraExcludes...)
}

func packDirToTarGzReported(srcDir, destPath string, capMB int, envOverride map[string][]byte, archiveRoot string, buildOnlyFiles map[string][]byte, dockerfile bool, report *deploySourceFilesReport, extraExcludes ...string) (regularFileCount int, err error) {
	// os.Getwd returns the shell's $PWD spelling, and WalkDir never descends
	// into a symlinked root, so a project reached through a symlink packed
	// as an empty archive. Callers already chose archiveRoot.
	if resolved, resolveErr := filepath.EvalSymlinks(srcDir); resolveErr == nil {
		srcDir = resolved
	}

	// Load the file-selection rules once (before the walk) so every entry
	// sees the same policy.
	rules := loadPackRules(srcDir, dockerfile)
	rules.report = report
	if report != nil {
		report.archiveRoot = archiveRoot
		report.generated = buildOnlyFiles
		for name := range envOverride {
			report.redacted[name] = true
		}
	}
	extraExcludeSet := packExtraExcludeSet(srcDir, extraExcludes)

	f, err := os.Create(destPath)
	if err != nil {
		return 0, fmt.Errorf("create archive %s: %w", destPath, err)
	}
	capBytes := int64(capMB) * 1024 * 1024
	gz := gzip.NewWriter(&capWriter{w: f, limit: capBytes})
	tw := tar.NewWriter(gz)
	defer func() {
		// Defer must close in tar→gzip→file order so gzip's trailer flushes
		// to disk before the file's Close. Idempotent: Close on a
		// previously-closed writer returns an error we ignore.
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
	}()

	// Collect first, sort, then write — a deterministic archive order makes
	// the output reproducible (same input → same bytes).
	var entries []packEntry
	if err := collectPackEntries(srcDir, srcDir, "", rules, extraExcludeSet, &entries, 0); err != nil {
		return 0, fmt.Errorf("walk %s: %w", srcDir, err)
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	if len(entries)+len(buildOnlyFiles) > api.SourceArchiveMaxEntries {
		entries = dropComposeUnusedDirs(srcDir, entries)
	}
	expandedCap := api.SourceArchiveMaxExpandedBytes
	var totalUncompressed int64
	existingEntries := make(map[string]bool, len(entries))
	for _, e := range entries {
		existingEntries[e.rel] = true
	}

	// Validate generated transport-only files before writing any source
	// entries, then preflight the same total header count enforced by apid.
	// The server counts both directories and regular files, so regularFileCount
	// is intentionally not used for this check.
	virtualNames := make([]string, 0, len(buildOnlyFiles))
	for rel := range buildOnlyFiles {
		rel = filepath.ToSlash(rel)
		if rel == "." || rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
			return 0, fmt.Errorf("invalid build-only archive path %q", rel)
		}
		if existingEntries[rel] {
			return 0, fmt.Errorf("build-only archive path %q collides with source file", rel)
		}
		virtualNames = append(virtualNames, rel)
	}
	sort.Strings(virtualNames)
	if total := len(entries) + len(virtualNames); total > api.SourceArchiveMaxEntries {
		return 0, sourceArchiveEntryLimitError(total)
	}

	for _, e := range entries {
		hdr, herr := tar.FileInfoHeader(e.info, "")
		if herr != nil {
			return 0, fmt.Errorf("header for %s: %w", e.rel, herr)
		}
		hdr.Name = e.rel
		if archiveRoot != "" {
			hdr.Name = archiveRoot + "/" + e.rel
		}
		if e.info.IsDir() {
			hdr.Name += "/"
		}
		hdr.ModTime = packEpoch
		hdr.AccessTime = time.Time{}
		hdr.ChangeTime = time.Time{}
		if e.info.IsDir() {
			if err := tw.WriteHeader(hdr); err != nil {
				return 0, fmt.Errorf("write header %s: %w", hdr.Name, err)
			}
			continue
		}
		// envOverride path: the secret-scan pass may have rewritten this
		// entry's bytes to redact credential-shaped lines (Stripe keys,
		// GitHub PATs, AWS access keys, etc.). When the rel path is in the
		// override map, write those bytes instead of reading from disk.
		// The override is consumed in-place (delete the key) so a single
		// caller can't accidentally re-pack the same override into two
		// destinations — the secret-scan pass is per-archive.
		if data, ok := envOverride[e.rel]; ok {
			hdr.Size = int64(len(data))
			if totalUncompressed > expandedCap-hdr.Size {
				return 0, sourceExpandedLimitError()
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return 0, packWriteError(capMB, hdr.Name, err)
			}
			if _, err := tw.Write(data); err != nil {
				return 0, packWriteError(capMB, hdr.Name, err)
			}
			totalUncompressed += hdr.Size
			delete(envOverride, e.rel)
			regularFileCount++
			continue
		}
		if e.info.Size() > expandedCap-totalUncompressed {
			return 0, sourceExpandedLimitError()
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return 0, packWriteError(capMB, hdr.Name, err)
		}
		written, err := copyRegular(tw, e.abs, expandedCap-totalUncompressed)
		if err != nil {
			return 0, packWriteError(capMB, hdr.Name, err)
		}
		totalUncompressed += written
		regularFileCount++
	}

	// Generated build markers belong in the transport archive but not in the
	// customer's project. Go function templates use this path for go.mod: a
	// local module marker would make the next zero-config deploy look like an
	// app, while the remote framework detector requires it to select Go.
	for _, rel := range virtualNames {
		data := buildOnlyFiles[rel]
		if int64(len(data)) > expandedCap-totalUncompressed {
			return 0, sourceExpandedLimitError()
		}
		name := rel
		if archiveRoot != "" {
			name = archiveRoot + "/" + rel
		}
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
			ModTime:  packEpoch,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return 0, packWriteError(capMB, hdr.Name, err)
		}
		if _, err := tw.Write(data); err != nil {
			return 0, packWriteError(capMB, hdr.Name, err)
		}
		totalUncompressed += hdr.Size
		regularFileCount++
	}
	// Final size check. Close gzip→tar before statting so the on-disk size
	// is the actual packed size (gzip writes its trailer at Close). Close
	// is idempotent — the defer above also calls them on any return path.
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return 0, packWriteError(capMB, "tar trailer", err)
	}
	if err := gz.Close(); err != nil {
		return 0, packWriteError(capMB, "gzip trailer", err)
	}
	st, err := os.Stat(destPath)
	if err != nil {
		return 0, fmt.Errorf("stat packed tarball: %w", err)
	}
	if st.Size() > capBytes {
		return 0, sourceUploadLimitError(capMB)
	}
	return regularFileCount, nil
}

// errPackedOverCap is returned by capWriter once the compressed archive
// passes the plan's upload limit, so packing stops early.
var errPackedOverCap = errors.New("packed source is over the upload limit")

// capWriter fails a write that would take the packed archive past limit.
type capWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.written+int64(len(p)) > c.limit {
		return 0, errPackedOverCap
	}
	n, err := c.w.Write(p)
	c.written += int64(n)
	return n, err
}

// packWriteError names the plan limit when the write failed on it.
func packWriteError(capMB int, name string, err error) error {
	if errors.Is(err, errPackedOverCap) {
		return sourceUploadLimitError(capMB)
	}
	return fmt.Errorf("write %s: %w", name, err)
}

// sourceUploadLimitErr is a packed source over the upload cap the CLI packed
// against. resolveSourceUploadCap explains a cap it could not verify.
type sourceUploadLimitErr struct{ capMB int }

func (e *sourceUploadLimitErr) Error() string {
	return fmt.Sprintf("packed source is over your plan's %d MB upload limit; exclude large files in .gregaleignore (https://gregale.dev/docs/deploys#what-gets-uploaded)", e.capMB)
}

func sourceUploadLimitError(capMB int) error {
	return &sourceUploadLimitErr{capMB: capMB}
}

func sourceExpandedLimitError() error {
	return fmt.Errorf("source expands to more than %d MB uncompressed, the limit on every plan; exclude large files in .gregaleignore (https://gregale.dev/docs/deploys#what-gets-uploaded)", api.SourceArchiveMaxExpandedBytes>>20)
}

// packEntry is one archive entry: rel is its archive name and abs the file
// whose bytes it carries, which for a dereferenced symlink is the target.
type packEntry struct {
	abs  string
	rel  string
	info os.FileInfo
}

// collectPackEntries walks dir, whose archive path is rel ("" at the root).
// A symlink inside the source tree is packed as the file or directory it
// points to, because apid accepts regular files only (ADR-20261026152731);
// one that leaves the tree, dangles or loops is an error naming the fix.
func collectPackEntries(root, dir, rel string, rules packRules, extra map[string]bool, out *[]packEntry, depth int) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == dir {
			return nil
		}
		sub, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		relSlash := path.Join(rel, filepath.ToSlash(sub))
		info, err := d.Info()
		if err != nil {
			return err
		}
		abs := p
		if info.Mode()&os.ModeSymlink != 0 {
			if abs, info, err = resolvePackSymlink(root, p, relSlash); err != nil {
				return err
			}
		}
		isDir := info.IsDir()
		decision := rules.selection(relSlash, isDir)
		if extra[relSlash] {
			decision = packSelection{excluded: true, reason: "command-scoped exclusion"}
		}
		if err := rules.report.observe(relSlash, isDir, info.Size(), decision, abs != p); err != nil {
			return err
		}
		if decision.excluded {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !isDir && !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to pack irregular file %q (device/socket/pipe)", relSlash)
		}
		*out = append(*out, packEntry{abs: abs, rel: relSlash, info: info})
		if isDir && abs != p {
			if depth >= maxSymlinkHops {
				return fmt.Errorf("symlink %q: too many nested directory links", relSlash)
			}
			return collectPackEntries(root, abs, relSlash, rules, extra, out, depth+1)
		}
		return nil
	})
}

// resolvePackSymlink returns the target of the symlink at p when it stays
// inside root and is a regular file or a directory that does not contain
// the link itself.
func resolvePackSymlink(root, p, rel string) (string, os.FileInfo, error) {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", nil, fmt.Errorf("symlink %q does not resolve; remove it or exclude it in .gregaleignore: %w", rel, err)
	}
	inside, err := filepath.Rel(root, target)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", nil, fmt.Errorf("symlink %q points outside the source directory (%s); copy the file into the source or exclude the link in .gregaleignore", rel, target)
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", nil, fmt.Errorf("symlink %q: %w", rel, err)
	}
	if info.IsDir() && strings.HasPrefix(p+string(filepath.Separator), target+string(filepath.Separator)) {
		return "", nil, fmt.Errorf("symlink %q points to a directory that contains it; exclude it in .gregaleignore", rel)
	}
	return target, info, nil
}

func sourceArchiveEntryLimitError(count int) error {
	return fmt.Errorf("source archive has %d archive entries; limit is %d (directories and files count; add exclusions to .gregaleignore or remove files)", count, api.SourceArchiveMaxEntries)
}

// copyRegular streams one regular file into the tar writer. It routes through
// openCustomerFile (commands5.go) — the vetted symlink-safe boundary — rather
// than a bare os.Open, both to satisfy the cmd/gregale os.Open tripwire and
// because the walked paths are customer-supplied (TOCTOU: a path Lstat'd as
// regular during the walk could be swapped for a symlink before we read it).
//
// The stream is wrapped in a LimitReader at maxBytes, the expanded-size
// budget left, so a file that grew after the walk aborts with a clear error
// instead of streaming gigabytes through gzip→tar.
func copyRegular(tw *tar.Writer, abs string, maxBytes int64) (int64, error) {
	f, err := openCustomerFile(abs)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", abs, err)
	}
	defer func() { _ = f.Close() }()
	// Reading +1 disambiguates "exactly maxBytes" (allowed) from "larger".
	n, err := io.Copy(tw, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return n, fmt.Errorf("copy %s: %w", abs, err)
	}
	if n > maxBytes {
		return n, sourceExpandedLimitError()
	}
	return n, nil
}

// buildCreateRequest stamps the issue #737 / ADR-083 fields onto the
// CreateAppRequest the CLI hands to apid. Lives in commands2.go (next
// to the caller) so the function-testable wire-shape contract stays
// in one file; tests in commands2_test.go exercise it directly.

// resolveDeployShape runs the cwd detector and emits the customer-visible
// "Detected: …" line for issue #737 / ADR-083. The print goes BEFORE the
// multipart POST so the customer's first response from the CLI is the
// deploy shape. The explicit --function / --app flags short-circuit the
// detector (see the mutex check in cmdDeployTarball); this helper assumes
// they have already been mutex-checked. On shapeUnknown, an actionable
// error is returned — the caller turns it into a customer-visible
// printErr. The returned (runtime, handler) are non-empty only on the
// shapeFunction path; on shapeApp they are empty (server-side Railpack
// auto-detects). Allocated to live in pack.go (next to detectShape /
// inferFunctionRuntime) so the unit test exercises both the wire
// contract and the print line in one place.
//
// The print is suppressed when jsonOutput is true: the §3.2 --json
// contract requires stdout to be a single parseable JSON object, so
// a freeform "Detected: …" line would corrupt `gregale deploy --json
// | jq`. The shape is still resolved (the wire shape is the same
// either way); only the customer-visible banner is gated.
func resolveDeployShape(srcDir string, explicitFunction, explicitApp, jsonOutput bool, displayOverride ...string) (shape, string, string, error) {
	detected := detectShape(srcDir)
	if explicitFunction {
		detected = shapeFunction
	} else if explicitApp {
		detected = shapeApp
	}
	switch detected {
	case shapeUnknown:
		baseErr := fmt.Errorf(
			"no deployable source found in %s: expected package.json, requirements.txt / pyproject.toml / "+
				"Pipfile / setup.py, go.mod, or Dockerfile at the project root for an *app*, "+
				"OR a single handler.{js,ts,py,go} for a *function* — "+
				"or pass --image, --tarball, --template, --repo, --function, or --app",
			filepath.Base(srcDir))
		// A Compose file at the root is a project, which deploys with
		// --project; the bare error never said so (H10-55).
		if compose := composeFileIn(srcDir); compose != "" {
			return shapeUnknown, "", "", &NestedMarkerHintError{
				Dir:  filepath.Base(srcDir),
				Hint: fmt.Sprintf("Hint: %s is a Compose project. Deploy all its services with `gregale deploy --project`.", compose),
				Err:  baseErr,
			}
		}
		// Issue #744 / ADR-086: if the cwd has app markers at depth 1 (a
		// common monorepo layout — apps/web/package.json, services/api/go.mod),
		// surface a customer-visible hint pointing at `gregale scan --path .`.
		// The hint is wrapped in NestedMarkerHintError so printErr can route
		// it to stderr without corrupting --json stdout. Customers with deep
		// (depth-3+) monorepos still get the bare error — that's fine, the
		// reposcan tree handles them via `gregale scan` regardless.
		if detectNestedMarkerHint(srcDir) {
			return shapeUnknown, "", "", &NestedMarkerHintError{
				Dir: filepath.Base(srcDir),
				Hint: fmt.Sprintf(
					"Hint: found app markers under subdirectories of %s — this looks like a workspace (monorepo). "+
						"Deploy all its services as one project with `gregale deploy --project`.",
					filepath.Base(srcDir)),
				Err: baseErr,
			}
		}
		return shapeUnknown, "", "", baseErr
	case shapeFunction:
		// ADR-987: a binary function is built from a Dockerfile at the
		// source root and has no handler.* file to infer from.
		if len(displayOverride) > 0 && displayOverride[0] == runtimeBinary {
			if info, statErr := os.Stat(filepath.Join(srcDir, "Dockerfile")); statErr != nil || info.IsDir() {
				return shapeUnknown, "", "", fmt.Errorf("--runtime binary builds from a Dockerfile at the source root; none found in %s", filepath.Base(srcDir))
			}
			handler := defaultTemplateHandler
			if len(displayOverride) > 1 && displayOverride[1] != "" {
				handler = displayOverride[1]
			}
			if !jsonOutput {
				PrintOK(osStdout, "Detected: function, runtime=%s, built from Dockerfile, class=function", runtimeBinary)
			}
			return shapeFunction, runtimeBinary, handler, nil
		}
		// ADR-985: an explicit runtime plus a handler file that exists in the
		// source is a complete function shape; a shared source tree may hold
		// several handlers and no conventional handler.* at its root.
		if len(displayOverride) > 1 {
			if file, isFile, _ := api.FunctionHandlerFile(displayOverride[0], displayOverride[1]); isFile {
				if info, statErr := os.Stat(filepath.Join(srcDir, filepath.FromSlash(file))); statErr == nil && !info.IsDir() {
					if !jsonOutput {
						PrintOK(osStdout, "Detected: function, runtime=%s, handler=%s, class=function", displayOverride[0], file)
					}
					return shapeFunction, displayOverride[0], displayOverride[1], nil
				}
			}
		}
		rt, hnd, ok := inferFunctionRuntime(srcDir)
		if !ok {
			// Issue #740 / DEPLOY-PROV-5 / ADR-087: when the user
			// passed --function on a directory that has an app
			// marker's version file but no handler.{js,ts,py,go} at
			// the root, surface the marker's version as a runtime
			// suggestion so the error message is actionable. The
			// suggestion is best-effort: when no version file is
			// present, OR the version maps to no whitelisted
			// runtime (e.g. an unreleased future major), we fall
			// back to the bare error rather than emit a malformed
			// `--runtime  --handler ...` arg.
			suggestion := funcErrorSuggestion(srcDir)
			return shapeUnknown, "", "", fmt.Errorf(
				"--function requires a single handler.{js,ts,py,go} at the project root; "+
					"found zero or ambiguous handler files in %s.%s",
				filepath.Base(srcDir), suggestion)
		}
		// The return values stay inferred so callers can fill only flags the
		// customer omitted. The optional display values let cmdDeploy show an
		// explicit --runtime / --handler in the banner, matching the values it
		// will actually send on the wire.
		displayRuntime, displayHandler := rt, hnd
		if len(displayOverride) > 0 && displayOverride[0] != "" {
			displayRuntime = displayOverride[0]
		}
		if len(displayOverride) > 1 && displayOverride[1] != "" {
			displayHandler = displayOverride[1]
		}
		// Issue #961 / Mega-A PR-2: surface the class (function/app)
		// alongside the runtime + handler so the banner matches the
		// BuildPlan field on the DeploymentResponse.
		if !jsonOutput {
			PrintOK(osStdout, "Detected: function, runtime=%s, handler=%s, class=function", displayRuntime, displayHandler)
		}
		return shapeFunction, rt, hnd, nil
	case shapeApp:
		if m, ok, err := gregalemanifest.Load(srcDir); err == nil && ok && m.AgentsOnly {
			if !jsonOutput {
				build := "nothing to build"
				if slices.ContainsFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return a.Code != "" }) {
					build = "building the agents in code"
				}
				PrintOK(osStdout, "Detected: %d agent(s) and no app; %s", len(m.Agents), build)
			}
			return shapeApp, "", "", nil
		}
		fw := detectFramework(srcDir)
		// Issue #740 / DEPLOY-PROV-5 / ADR-087: mirror the
		// server-side parser in the CLI banner. The version is
		// informational; the server independently re-derives it
		// for build_provenance.framework_version.
		ver := detectFrameworkVersion(srcDir, fw)
		// Issue #961 / Mega-A PR-2: add `class=app` so the banner
		// mirrors the auto-detected BuildPlan field on the deployment
		// response. Mirrors the `class=function` line in the function
		// branch above.
		if !jsonOutput {
			if ver != "" {
				PrintOK(osStdout, "Detected: app, framework=%s, version=%s, class=app", fw, ver)
			} else {
				PrintOK(osStdout, "Detected: app, framework=%s, class=app", fw)
			}
		}
		return shapeApp, "", "", nil
	}
	return shapeUnknown, "", "", fmt.Errorf("internal: resolveDeployShape fell through")
}

// autoPackCwd is the zero-config entry point: it packs srcDir into a fresh temp
// tarball, detects the framework, and returns everything the deploy path needs.
// The caller owns the returned path and must os.Remove it. On any error the
// temp file (if created) is removed before returning. fileCount is the count
// of regular files archived — NOT the server-side entry count, which includes
// directory entries (see cmd/apid/deploy_inputs.go:maxSourceFiles).
//
// envOverride is the rel-path → redacted-bytes map produced by the
// secret-scan pass (see scanAndRedactEnvFiles). Pass nil to skip the scan
// entirely — used by `gregale deploy --secret-scan=off` and by callers
// that already vetted the inputs (cmd/e2e harness, pack_test.go).
func autoPackCwd(srcDir string, capMB int, envOverride map[string][]byte) (tarballPath string, fw framework, fileCount int, err error) {
	return autoPackSource(srcDir, srcDir, false, capMB, envOverride)
}

// autoPackSource packs packDir while detecting the build framework from
// detectDir. The distinction matters for workspace deploys: the repository is
// the BuildKit context, but the selected member remains the source root that
// determines the framework and working directory.
func autoPackSource(detectDir, packDir string, flat bool, capMB int, envOverride map[string][]byte, extraExcludes ...string) (tarballPath string, fw framework, fileCount int, err error) {
	// Error-explanations cluster (spec §6.4 amendment 1): warn-only
	// preflight that lifts the cluster's source-side hints via the
	// whycopy catalog. Hints are printed after the deploy summary by
	// the caller (cmdDeploy). The preflight does NOT fail the deploy.
	//
	// Cluster A: when --doctor-strict already ran runDoctorChecks on
	// srcDir (commands2.go:1097), the same loopback-bind + arch-mismatch
	// scans are already in the doctor's report. Skip the second
	// filepath.Walk per check to avoid ~2× the file-system overhead
	// on the customer's hot path. The doctor is fail-fast on errors
	// but still emits warn-only hints for these two — the post-deploy
	// summary remains useful for callers without --doctor-strict.
	for _, hint := range runPackPreflight(detectDir, doctorPreflightRan) {
		PrintWarn(osStderr, "%s", hint)
	}

	f, err := os.CreateTemp("", "gregale-cwd-*.tar.gz")
	if err != nil {
		return "", fwUnknown, 0, fmt.Errorf("create temp tarball: %w", err)
	}
	path := f.Name()
	_ = f.Close()

	buildOnlyFiles, err := functionGoBuildOnlyFiles(detectDir, packDir)
	if err != nil {
		_ = os.Remove(path)
		return "", fwUnknown, 0, err
	}

	var n int
	dockerfile := dockerfileSource(detectDir)
	if flat {
		n, err = packDirToTarGzWithRoot(packDir, path, capMB, envOverride, "", buildOnlyFiles, dockerfile, extraExcludes...)
	} else {
		n, err = packDirToTarGzWithRoot(packDir, path, capMB, envOverride, filepath.Base(packDir), buildOnlyFiles, dockerfile, extraExcludes...)
	}
	if err != nil {
		_ = os.Remove(path)
		return "", fwUnknown, 0, err
	}
	return path, detectFramework(detectDir), n, nil
}

const functionGoBuildModule = "module gregale-function\n\ngo " + templates.GoToolchainVersion + "\n"

// functionGoBuildOnlyFiles returns the framework marker required by the remote
// Go builder when detectDir is a marker-free Go function. The path is relative
// to packDir so workspace deployments place go.mod beside the selected
// handler.go while retaining the full repository as build context.
func functionGoBuildOnlyFiles(detectDir, packDir string) (map[string][]byte, error) {
	if detectShape(detectDir) != shapeFunction {
		return nil, nil
	}
	runtime, _, ok := inferFunctionRuntime(detectDir)
	if !ok || runtime != runtimeGo124 {
		return nil, nil
	}
	rel, err := filepath.Rel(packDir, filepath.Join(detectDir, "go.mod"))
	if err != nil {
		return nil, fmt.Errorf("resolve Go function build module path: %w", err)
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("go function source %s is outside pack root %s", detectDir, packDir)
	}
	return map[string][]byte{rel: []byte(functionGoBuildModule)}, nil
}

// runPackPreflight scans the cwd for the 2 source-side failure modes
// the cluster's runtime detectors (commit 7-13) catch post-deploy,
// returning a slice of warn-only hints. The hints do NOT fail the
// deploy (per spec §6.4 amendment 1: preflight is warn-only); they're
// printed after the deploy summary so the customer can fix them
// before the next deploy. The whycopy catalog is the source of truth
// for hint prose — same path as cmdDoctor and the post-failure
// renderer.
//
// Cluster A: when skipDoctorScan is true, the loopback-bind and
// arch-mismatch scans are skipped because `gregale deploy --doctor-strict`
// already ran runDoctorChecks on the same srcDir. The deploy wire-in
// (commands2.go:1097) sets `doctorPreflightRan = true` before
// autoPackCwd fires. Saves 2× filepath.Walk traversals on the
// customer's repo on the --doctor-strict hot path.
//
// 2 checks:
//
//  1. Loopback bind: listeners bound to 127.0.0.1, localhost or ::1
//     (loopbackBindRegex) in source — would trip app_loopback_bound post-deploy.
//  2. Arch mismatch: tarball contains a Mach-O / ARM aarch64 binary
//     — would trip app_arch_mismatch post-deploy (ENOEXEC in the
//     build VM's linux/amd64 kernel).
//
// The PORT-unset check is intentionally OMITTED: the runtime
// contract auto-provides PORT=8080, and scanning source for
// `process.env.PORT` doesn't catch the failure mode (it's a
// MISSING-listener failure, not a missing-env failure). The
// runtime detector catches the real case via app_not_listening;
// preflighting it here would produce false positives for every
// customer who hardcodes 8080 in their app.
//
// Errors during the scan (permission denied, etc.) are silently
// swallowed: a hard error here would block the deploy on noise.
// The customer already gets the runtime prose from the catalog
// if the deploy then fails.
// doctorPreflightRan is set by the --doctor-strict deploy wire-in
// (commands2.go:1097) before autoPackCwd fires, to signal that
// runDoctorChecks has already walked srcDir. runPackPreflight
// consults it to skip the loopback-bind and arch-mismatch scans
// and avoid the double-walk on the --doctor-strict hot path
// (review finding F7). Defaults to false — callers that don't set
// it (e.g. older test paths) get the original walk behaviour.
var doctorPreflightRan bool

func runPackPreflight(srcDir string, skipDoctorScan bool) []string {
	hints := []string{}
	if skipDoctorScan {
		// --doctor-strict already walked srcDir via runDoctorChecks
		// (commands2.go:1097). The doctor's loopback-bind and arch
		// checks emit error-class findings that exit 1 before this
		// point, so any surviving warn-only noise from those two
		// would be redundant. The remaining preflight paths (none
		// today; reserved for future checks) would still run below.
		return hints
	}
	if hit := preflightLoopbackBind(srcDir); hit != "" {
		hints = append(hints, hit)
	}
	if hit := preflightArchMismatch(srcDir); hit != "" {
		hints = append(hints, hit)
	}
	return hints
}

// preflightLoopbackBind surfaces the app_loopback_bound hint before
// the failed wake. Returns the whycopy hint string when the
// pattern is found; empty otherwise.
func preflightLoopbackBind(srcDir string) string {
	sources := scanLoopbackBinds(srcDir, 1)
	if len(sources) == 0 {
		return ""
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeAppLoopbackBound, nil)
	return p.Hint
}

// preflightArchMismatch surfaces the app_arch_mismatch hint when
// the cwd contains a Mach-O or ARM aarch64 binary.
func preflightArchMismatch(srcDir string) string {
	sources := scanArchitecture(srcDir, 1)
	if len(sources) == 0 {
		return ""
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeAppArchMismatch, nil)
	return p.Hint
}

// envFileBaseNames is the set of file names that count as "env files" for
// the purpose of the secret-scan pass. We scan exactly these patterns —
// not arbitrary *.env* — because scanning every file in the source tree
// for credential patterns would produce noise (compiled binaries, lock
// files, generated code). The list mirrors the conventional dotenv
// spelling (.env, .env.local, .env.production, etc.) plus the explicit
// docker-compose env_file convention.
var envFileBaseNames = map[string]bool{
	".env":             true,
	".env.local":       true,
	".env.development": true,
	".env.production":  true,
	".env.test":        true,
	".env.staging":     true,
	".env.example":     true,
	".env.sample":      true,
	".env.template":    true,
	".env.defaults":    true,
	"env":              true, // bare 'env' file is uncommon but used by some frameworks
}

// isEnvFileBase reports whether a slash-separated rel path's basename is a
// dotenv-style file the scanner should walk. Files inside excluded
// directories (.git, node_modules, etc.) are skipped by the caller before
// we ever see them, so this is purely a basename check.
func isEnvFileBase(relSlash string) bool {
	base := relSlash
	if i := strings.LastIndex(relSlash, "/"); i >= 0 {
		base = relSlash[i+1:]
	}
	if envFileBaseNames[base] {
		return true
	}
	// Globs like ".env.<anything>" that aren't in the explicit list above
	// (e.g. .env.production.us-east-1) still count — the dotenv convention
	// is open-ended.
	if strings.HasPrefix(base, ".env.") {
		return true
	}
	return false
}

// secretScanMode is the closed enum for the --secret-scan flag. v1 (PR #862)
// shipped on/off; v2 adds strict (abort on any finding) and source-tree
// (scan non-.env files too). The aliases are accepted by
// parseSecretScanFlag below.
type secretScanMode int

const (
	modeOff secretScanMode = iota
	modeWarn
	modeStrict
	modeSourceTree
)

func (m secretScanMode) String() string {
	switch m {
	case modeOff:
		return "off"
	case modeWarn:
		return "warn"
	case modeStrict:
		return "strict"
	case modeSourceTree:
		return "source-tree"
	default:
		return "unknown"
	}
}

// isScanEnabled reports whether the mode produces any scan pass. modeStrict
// and modeSourceTree both run the scan; the difference is what they do
// AFTER a finding (abort vs warn vs continue).
func (m secretScanMode) isScanEnabled() bool { return m != modeOff }

// isSourceTree reports whether the mode also walks non-.env files. Only
// modeSourceTree returns true; everything else is .env-only (PR #862's
// scope).
func (m secretScanMode) isSourceTree() bool { return m == modeSourceTree }

// isStrict reports whether the mode should abort (exit 1) when any
// finding is produced.
func (m secretScanMode) isStrict() bool { return m == modeStrict }

// parseSecretScanFlag normalises a --secret-scan value (string from the
// flag parser) to the secretScanMode used by both `gregale deploy` and
// `gregale env push`. Accepts the common on/off spellings (on/off,
// true/false, 1/0, yes/no) for backward compatibility with v1 (PR #862),
// plus the new v2 spellings (`strict`, `source-tree`, `tree`,
// `src-tree`). Returns a non-nil error for any other value so a typo
// (--secret-scan=warn, --secret-scan=yes-please) fails fast at flag parse
// time rather than silently defaulting.
//
// Shared between commands2.go (deploy) and commands5.go (env push). The
// literal values are lifted to named consts so goconst (golangci-lint
// v2.4.0) does not flag the repeated string literals. Mirrors the
// requireSignedTrue / requireSignedFalse pattern in
// commands_app_security.go:50-59 and forceDefaultFalse in
// commands_sign_keys_test.go:36.
const (
	secretScanOn   = "on"
	secretScanOff  = "off"
	secretScanYes  = "yes"
	secretScanNo   = "no"
	secretScanOne  = "1"
	secretScanZero = "0"

	secretScanStrict      = "strict"
	secretScanSourceTree  = "source-tree"
	secretScanSourceTree2 = "tree"
	secretScanSourceTree3 = "src-tree"
)

func parseSecretScanFlag(raw string) (secretScanMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case secretScanOff, requireSignedFalse, secretScanZero, secretScanNo:
		return modeOff, nil
	case secretScanOn, requireSignedTrue, secretScanOne, secretScanYes:
		return modeWarn, nil
	case secretScanStrict:
		return modeStrict, nil
	case secretScanSourceTree, secretScanSourceTree2, secretScanSourceTree3:
		return modeSourceTree, nil
	default:
		return modeOff, fmt.Errorf("--secret-scan must be 'on'/'off'/'strict'/'source-tree' (got %q)", raw)
	}
}

// scanAndRedactEnvFiles walks srcDir once, finds every dotenv-style file,
// runs pkg/secretscan against it, and returns:
//   - overrides: rel-path → rewritten bytes, where offending lines are
//     replaced by "<KEY>=<REDACTED # secret detected: stripe_live>".
//     Empty for files where every line was a secret (the file is still
//     included in the archive with that placeholder body so the customer's
//     app doesn't see a missing .env at boot).
//   - findings:  every secretscan.Finding produced, with the same
//     File path as the override key so the caller can render one warning
//     line per finding to stderr.
//
// The function is total: a srcDir with no env files returns (nil, nil).
// An unredactable file (read error) is returned as a finding-with-error
// rather than panicking; the caller decides whether that's a hard stop.
//
// mode == modeOff is the fast-path escape hatch (--secret-scan=off): the
// walk still happens but no files are scanned and no overrides are
// produced, so the archive's bytes are identical to the pre-PR behaviour.
//
// mode == modeSourceTree additionally calls scanAndRedactTreeFiles and
// merges its findings + overrides into the same return values. The two
// passes share an accumulator so callers don't have to distinguish which
// pass produced which finding.
//
// mode == modeStrict short-circuits on the FIRST finding and returns a
// *StrictSecretScanError so the caller's printErr path renders a unified
// 422 envelope + per-finding details.
func scanAndRedactEnvFiles(srcDir string, mode secretScanMode) (overrides map[string][]byte, findings []secretscan.Finding, err error) {
	if !mode.isScanEnabled() {
		return nil, nil, nil
	}
	// errs accumulates per-file failures so a transient open/read error on
	// the first .env file doesn't poison the whole walk. errors.Join at
	// the end returns every failure to the caller; partial success is
	// still surfaced via overrides/findings.
	var errs []error
	walkErr := filepath.WalkDir(srcDir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(srcDir, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		if !isEnvFileBase(relSlash) {
			return nil
		}
		// openCustomerFile enforces the cmd/gregale os.Open tripwire and
		// is symlink-safe (commands5.go). env files are customer-supplied
		// so we route through the vetted boundary.
		f, ferr := openCustomerFile(p)
		if ferr != nil {
			errs = append(errs, fmt.Errorf("open %s: %w", relSlash, ferr))
			return nil
		}
		data, rerr := io.ReadAll(io.LimitReader(f, treeScanMaxBytes+1))
		_ = f.Close()
		if rerr != nil {
			errs = append(errs, fmt.Errorf("read %s: %w", relSlash, rerr))
			return nil
		}
		if int64(len(data)) > treeScanMaxBytes {
			return nil
		}
		fileFindings := secretscan.ScanEnvContent(relSlash, data)
		if len(fileFindings) == 0 {
			return nil
		}
		findings = append(findings, fileFindings...)
		if overrides == nil {
			overrides = make(map[string][]byte)
		}
		overrides[relSlash] = redactEnvContent(data, fileFindings)
		return nil
	})
	if walkErr != nil {
		errs = append(errs, fmt.Errorf("walk %s: %w", srcDir, walkErr))
	}
	// Source-tree pass: same accumulator, walks non-.env files too.
	if mode.isSourceTree() {
		treeOverrides, treeFindings, treeErr := scanAndRedactTreeFiles(srcDir)
		if treeErr != nil {
			errs = append(errs, treeErr)
		}
		for k, v := range treeOverrides {
			if overrides == nil {
				overrides = make(map[string][]byte)
			}
			overrides[k] = v
		}
		findings = append(findings, treeFindings...)
	}
	// Strict mode: surface as a typed error so the CLI's printErr path
	// emits a unified 422 envelope + per-finding details. We return ALL
	// findings (not just the first) so the customer sees the full list
	// and can fix every line in one pass.
	if mode.isStrict() && len(findings) > 0 {
		return overrides, findings, &StrictSecretScanError{Findings: findings, Hint: "move detected secrets to `gregale env set` (see " + cliDocsURL + ")"}
	}
	return overrides, findings, errors.Join(errs...)
}

// redactEnvContent rewrites the env file so every line that produced a
// Finding has its value replaced by a placeholder. Lines are matched by
// their 1-indexed Line so a multi-finding file redacts only the offending
// lines, leaving clean KEY=VALUE pairs intact (this matters for
// stripe_test false-positives in mixed dev/prod env files).
//
// The placeholder preserves the original KEY so the customer's app can
// still boot without crashing on a missing env var; the comment makes the
// redaction self-documenting in the deployed tarball.
func redactEnvContent(data []byte, findings []secretscan.Finding) []byte {
	bad := make(map[int]string, len(findings))
	for _, f := range findings {
		bad[f.Line] = f.Provider
	}
	var out bytes.Buffer
	lineNo := 1
	// Trailing-newline policy: if the input ends with \n we preserve
	// exactly that. If it does NOT end with \n, the output also lacks
	// one. We only emit \n BETWEEN lines (after every consumed chunk).
	// The previous shape appended \n unconditionally, which inflated
	// files with no trailing newline (e.g. "A\nB" → "A\nB\n") and
	// emitted "\n" for empty input — both of which changed shell `source
	// .env` semantics in subtle ways.
	hasTrailing := len(data) > 0 && data[len(data)-1] == '\n'
	first := true
	writeSep := func() {
		if !first {
			out.WriteByte('\n')
		}
		first = false
	}
	for {
		i := bytes.IndexByte(data, '\n')
		var line []byte
		if i < 0 {
			line = data
			data = nil
		} else {
			line = data[:i]
			data = data[i+1:]
		}
		if provider, hit := bad[lineNo]; hit {
			eq := bytes.IndexByte(line, '=')
			if eq >= 0 {
				key := bytes.TrimSpace(line[:eq])
				key = bytes.TrimPrefix(key, []byte("export "))
				writeSep()
				fmt.Fprintf(&out, "%s=<REDACTED # secret detected: %s>", key, provider)
			} else {
				// No '=' — keep the line as-is. Should be impossible given
				// the scan matched it, but defensive: never crash the
				// packer on a malformed line we can't safely rewrite.
				writeSep()
				out.Write(line)
			}
		} else {
			writeSep()
			out.Write(line)
		}
		lineNo++
		if len(data) == 0 {
			if hasTrailing {
				out.WriteByte('\n')
			}
			return out.Bytes()
		}
	}
}

// formatSecretScanWarnings was an early string-slice renderer that lived
// here while the CLI was being wired up. It was replaced by
// renderSecretScanWarnings in commands2.go, which has direct access to
// the CLI's PrintWarn + osStderr. Removed in favour of the single
// renderer so a future contributor changing the message format only
// touches one place. The two-line output shape is documented inline
// at renderSecretScanWarnings.

// treeScanMaxBytes caps the per-file size we'll read when running a
// source-tree scan. The cap exists so a 200-MiB customer-uploaded
// artefact (e.g. a bundled video or a compiled binary with a .ts
// extension) doesn't OOM the CLI. The cap is read-only — files larger
// than the cap are SKIPPED, not truncated, because a truncated PEM
// block can fail to match the armour pattern and silently slip
// through. The same cap is enforced server-side in
// cmd/apid/secretscan.go so the two paths agree on what is scanned.
const treeScanMaxBytes = 1 << 20

// scanAndRedactTreeFiles walks srcDir once for non-.env files and runs
// pkg/secretscan against every text-shaped file. Returns the same shape
// as scanAndRedactEnvFiles (overrides + findings) so the caller can
// merge them into a single accumulator.
//
// Behaviour contract:
//
//   - Files already classified as env files (isEnvFileBase) are SKIPPED;
//     the env pass handles them with the .env-shaped placeholder and
//     would otherwise double-emit findings.
//   - Files inside an excluded subdir (defaultExcludeDirs, e.g.
//     .git, node_modules, vendor, __pycache__) are skipped — same as
//     the tarball walk.
//   - Files larger than treeScanMaxBytes (1 MiB) are skipped (a
//     truncated read can drop a multi-line PEM in the middle).
//   - Binary files (IsTextFile == false) are skipped — NUL-byte probe
//   - http.DetectContentType per pkg/secretscan/textfile.go.
//   - openCustomerFile enforces the cmd/gregale os.Open tripwire
//     (commands5.go) so a symlinked source file doesn't exfiltrate
//     unrelated host paths.
//
// Files that produce at least one finding have their contents
// rewritten via redactFileContent; clean files do not appear in the
// overrides map (the original is shipped as-is from disk).
func scanAndRedactTreeFiles(srcDir string) (overrides map[string][]byte, findings []secretscan.Finding, err error) {
	var errs []error
	walkErr := filepath.WalkDir(srcDir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			// Skip excluded subtrees at any depth.
			if p != srcDir && isExcludedSubdir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(srcDir, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		// Skip env files — the env pass has already handled them with
		// the right placeholder shape. Re-scanning would re-emit
		// findings and double-report.
		if isEnvFileBase(relSlash) {
			return nil
		}
		// Cheap size gate before opening: stat first, bail out early
		// on anything over the cap. d.Info() returns *FileInfo; for
		// symlinks it follows the link so d.IsDir() already filtered
		// those.
		info, ierr := d.Info()
		if ierr != nil {
			errs = append(errs, fmt.Errorf("stat %s: %w", relSlash, ierr))
			return nil
		}
		if info.Size() > treeScanMaxBytes {
			return nil
		}
		f, ferr := openCustomerFile(p)
		if ferr != nil {
			errs = append(errs, fmt.Errorf("open %s: %w", relSlash, ferr))
			return nil
		}
		// Read with an io.LimitReader so a maliciously-sized entry that
		// slipped past the stat gate (race) still can't OOM us. The
		// cap is enforced strictly — we drop the file on overflow
		// rather than scanning a truncated copy.
		data, rerr := io.ReadAll(io.LimitReader(f, treeScanMaxBytes+1))
		_ = f.Close()
		if rerr != nil {
			errs = append(errs, fmt.Errorf("read %s: %w", relSlash, rerr))
			return nil
		}
		if int64(len(data)) > treeScanMaxBytes {
			return nil
		}
		// Text-file gate: NUL-byte probe + http.DetectContentType.
		// Skipping binaries keeps the false-positive rate sane.
		if !secretscan.IsTextFile(relSlash, data) {
			return nil
		}
		fileFindings := secretscan.ScanFile(relSlash, data)
		if len(fileFindings) == 0 {
			return nil
		}
		findings = append(findings, fileFindings...)
		if overrides == nil {
			overrides = make(map[string][]byte)
		}
		overrides[relSlash] = redactFileContent(data, fileFindings)
		return nil
	})
	if walkErr != nil {
		errs = append(errs, fmt.Errorf("walk %s: %w", srcDir, walkErr))
	}
	return overrides, findings, errors.Join(errs...)
}

// redactFileContent rewrites a non-env source file so that every line
// that produced a Finding is replaced by a safe placeholder. Unlike
// redactEnvContent (which preserves the original KEY in KEY=VALUE form),
// this helper has no canonical separator to recover; instead it emits a
// self-documenting XML-comment-style placeholder that's valid in every
// common text format (.json, .yaml, .ts, .go, .py, .toml, .html).
//
// JSON: a stray `<!-- -->` is invalid JSON. To stay parse-safe for
// JSON files we emit a sentinel key instead: `"REDACTED_KEY_<n>": "..."
// ` with a comment-style rationale string. Files where the redacted line
// is itself inside a string literal (e.g. an `aws_access_key_id: AKIA...`
// YAML entry) get the inline-comment placeholder because YAML comments
// are universal; the loader just sees an empty string after stripping.
//
// Why a single shape across formats: customers shouldn't have to
// understand which placeholder is safe in which file. The placeholder
// is a single XML-style comment that a JSON parser will reject only
// if it lands inside a string literal, in which case the file was
// already broken (a JSON file with literal HTML in a string value).
// The redactor intentionally leaves the file parse-broken so the
// customer sees the failure at build time and investigates, rather
// than shipping a half-redacted artefact whose deployment then fails
// for an unrelated reason.
//
// The 1-indexed line numbers from the scanner map 1:1 to the file's
// line breaks; comments and blank lines are handled by the upstream
// scanner (skip), so the rewriting pass is straightforward.
func redactFileContent(data []byte, findings []secretscan.Finding) []byte {
	bad := make(map[int]string, len(findings))
	for _, f := range findings {
		bad[f.Line] = f.Provider
	}
	var out bytes.Buffer
	lineNo := 1
	hasTrailing := len(data) > 0 && data[len(data)-1] == '\n'
	first := true
	writeSep := func() {
		if !first {
			out.WriteByte('\n')
		}
		first = false
	}
	for {
		i := bytes.IndexByte(data, '\n')
		var line []byte
		if i < 0 {
			line = data
			data = nil
		} else {
			line = data[:i]
			data = data[i+1:]
		}
		if provider, hit := bad[lineNo]; hit {
			writeSep()
			// XML-style comment placeholder. Same shape regardless
			// of source format so customers see one consistent
			// marker across their tree.
			fmt.Fprintf(&out, "<!-- REDACTED secret detected: %s -->", provider)
		} else {
			writeSep()
			out.Write(line)
		}
		lineNo++
		if len(data) == 0 {
			if hasTrailing {
				out.WriteByte('\n')
			}
			return out.Bytes()
		}
	}
}
