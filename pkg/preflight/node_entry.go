package preflight

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

// Without a start script, inference falls back to `node <entry>` for the
// package's main file or a conventional server.js, app.js or index.js. That
// file is often a library's public module: expressjs/express's index.js is
// `module.exports = require('./lib/express')`, and `node index.js` exits at
// once without listening. The check reads only the entry file, so it flags an
// entry that exports a module and starts nothing itself; an entry that only
// requires a server file (and exports nothing) is left alone, and so is one
// that re-exports a relative module which serves (`module.exports =
// require('./app')` where app.js listens). That second read is one hop only.
var (
	nodeEntryExports = regexp.MustCompile(`(?m)\bmodule\.exports\b|^\s*exports\.[A-Za-z_$]|^\s*export\s+(?:default\b|\{|\*|const\b|let\b|var\b|function\b|async\b|class\b)`)
	// Generous on purpose: any of these may start a server, and a false
	// amber on a real app costs more trust than it buys.
	nodeEntryServes = regexp.MustCompile(`\.listen\s*\(|createServer\s*\(|\bserve\s*\(|Bun\.serve|Deno\.serve|\.start\s*\(`)
	// A relative module the entry hands its exports to.
	nodeEntryReexport = regexp.MustCompile(`\bmodule\.exports\s*=\s*require\(\s*['"](\.{1,2}/[^'"]+)['"]\s*\)|(?m)^\s*export\s+(?:\*|\{[^}]*\})\s+from\s+['"](\.{1,2}/[^'"]+)['"]`)
)

// nodeEntryFinding reports a Node source whose inferred start command runs an
// entry file that only exports a module. It returns false when a start script,
// Procfile, railpack.json or gregale.yaml names the command: whoever wrote
// that chose what runs.
func nodeEntryFinding(fsys fs.FS, profile frameworkprofile.Profile) (Finding, bool) {
	entry, ok := strings.CutPrefix(profile.StartCommand, "node ")
	if !ok || profile.Family != "node" || profile.StartFromConfig || nodeStartDeclared(fsys) {
		return Finding{}, false
	}
	body := readCapped(fsys, entry)
	if body == "" || !nodeEntryExports.MatchString(body) || nodeEntryServes.MatchString(body) || reexportServes(fsys, entry, body) {
		return Finding{}, false
	}
	return Finding{
		Code:  "node_entry_exports_only",
		Level: LevelAmber,
		Title: "Nothing starts a server",
		Detail: "package.json has no start script, so Gregale would run `node " + entry + "`, but " + entry +
			" only exports a module and never listens. This looks like a library rather than an app.",
		Remedy:  "If this is an app, add a `start` script that runs your server, or set `start:` in gregale.yaml.",
		Sources: []string{entry, "package.json"},
	}, true
}

// reexportServes reports an entry that re-exports a relative module which
// starts a server when it is loaded. It reads one hop, with Node's usual
// extension and index resolution.
func reexportServes(fsys fs.FS, entry, body string) bool {
	for _, match := range nodeEntryReexport.FindAllStringSubmatch(body, -1) {
		target := match[1] + match[2]
		base := path.Join(path.Dir(entry), target)
		for _, candidate := range []string{base, base + ".js", base + ".cjs", base + ".mjs", path.Join(base, "index.js")} {
			if nodeEntryServes.MatchString(readCapped(fsys, candidate)) {
				return true
			}
		}
	}
	return false
}

// nodeStartDeclared reports a start command the source states rather than one
// inference guessed.
func nodeStartDeclared(fsys fs.FS) bool {
	for _, name := range []string{"Procfile", "railpack.json"} {
		if _, err := fs.Stat(fsys, name); err == nil {
			return true
		}
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal([]byte(readCapped(fsys, "package.json")), &pkg) != nil {
		return false
	}
	for _, script := range []string{"start", "start:prod"} {
		if strings.TrimSpace(pkg.Scripts[script]) != "" {
			return true
		}
	}
	return false
}

// readCapped reads one file within the scanner's per-file budget; a missing,
// unreadable or oversized file reads as empty.
func readCapped(fsys fs.FS, name string) string {
	data, err := fs.ReadFile(fsys, name)
	if err != nil || len(data) > maxContractFileBytes {
		return ""
	}
	return string(data)
}
