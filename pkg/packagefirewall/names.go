package packagefirewall

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

var (
	npmNamePattern  = regexp.MustCompile(`^(@[A-Za-z0-9._~!'()*-]+/)?[A-Za-z0-9._~!'()*-]+$`)
	pypiNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	pypiSeparators  = regexp.MustCompile(`[-_.]+`)
)

func validNPMName(n string) bool {
	return len(n) <= 214 && npmNamePattern.MatchString(n) && !strings.HasPrefix(n, ".") && !strings.HasPrefix(n, "-")
}

func validPyPIName(n string) bool { return len(n) <= 214 && pypiNamePattern.MatchString(n) }

// normalizePyPIName is PEP 503's: case and runs of -, _ and . do not count.
func normalizePyPIName(n string) string {
	return strings.ToLower(pypiSeparators.ReplaceAllString(n, "-"))
}

func normalizeVersion(eco Ecosystem, v string) string {
	if eco == PyPI {
		return normalizePEP440(v)
	}
	// npm publishes one version per precedence: build metadata is dropped.
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "+")
	return v
}

// wholeVersion reports whether v is one version in full. A tag or a range
// would match no version, so a rule on one would do nothing.
func wholeVersion(eco Ecosystem, v string) bool {
	if eco == PyPI {
		return pep440.MatchString(strings.ToLower(v))
	}
	v = "v" + strings.TrimPrefix(v, "v")
	core, _, _ := strings.Cut(v, "+")
	core, _, _ = strings.Cut(core, "-")
	return semver.IsValid(v) && strings.Count(core, ".") == 2
}

// pep440 is PEP 440's own pattern for versions, lowercased.
var pep440 = regexp.MustCompile(`^v?(?:([0-9]+)!)?([0-9]+(?:\.[0-9]+)*)` +
	`(?:[-_.]?(alpha|a|beta|b|preview|pre|c|rc)[-_.]?([0-9]*))?` +
	`(?:-([0-9]+)|[-_.]?(post|rev|r)[-_.]?([0-9]*))?` +
	`(?:[-_.]?(dev)[-_.]?([0-9]*))?` +
	`(?:[+_]([a-z0-9]+(?:[-_.][a-z0-9]+)*))?$`)

// normalizePEP440 gives every spelling of one version the same text:
// 1.0, 1.0.0 and v1 are equal, as are 1.0-alpha1 and 1.0a1. A version that
// is not PEP 440's stays as it is, lowercased.
func normalizePEP440(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	m := pep440.FindStringSubmatch(v)
	if m == nil {
		return v
	}
	parts := strings.Split(m[2], ".")
	for i := range parts {
		parts[i] = number(parts[i])
	}
	for len(parts) > 1 && parts[len(parts)-1] == "0" {
		parts = parts[:len(parts)-1]
	}
	out := strings.Join(parts, ".")
	if e := number(m[1]); e != "0" {
		out = e + "!" + out
	}
	if m[3] != "" {
		pre := map[string]string{"alpha": "a", "beta": "b", "c": "rc", "pre": "rc", "preview": "rc"}[m[3]]
		if pre == "" {
			pre = m[3]
		}
		out += pre + number(m[4])
	}
	switch {
	case m[5] != "":
		out += ".post" + number(m[5])
	case m[6] != "":
		out += ".post" + number(m[7])
	}
	if m[8] != "" {
		out += ".dev" + number(m[9])
	}
	if m[10] != "" {
		out += "+" + pypiSeparators.ReplaceAllString(m[10], ".")
	}
	return out
}

// number drops leading zeros; nothing is 0.
func number(s string) string {
	if s = strings.TrimLeft(s, "0"); s == "" {
		return "0"
	}
	return s
}

// kind is what a registry request asks for.
type kind int

const (
	other    kind = iota // nothing that installs a package
	index                // a package's versions
	manifest             // one npm version's package.json
	download             // a package file
	unclear              // a file, or a path, whose package cannot be told
)

// target is the package a request names. A download has one or more
// readings: an old sdist's file name can be split in several places.
type target struct {
	kind     kind
	eco      Ecosystem
	name     string
	readings []reading
	file     string
}

type reading struct{ name, version string }

// hosts are the registry hosts the firewall reads.
var hosts = map[string]Ecosystem{
	"registry.npmjs.org": NPM, "registry.npmjs.com": NPM, "registry.yarnpkg.com": NPM,
	"pypi.org": PyPI, "files.pythonhosted.org": PyPI,
}

// Hosts are the registry hosts whose traffic the firewall must see.
func Hosts() []string {
	return []string{"files.pythonhosted.org", "pypi.org", "registry.npmjs.com", "registry.npmjs.org", "registry.yarnpkg.com"}
}

// Guards reports whether host is one of Hosts.
func Guards(host string) bool { return hosts[host] != "" }

// classify reads the request for u on host.
func classify(host string, u *url.URL) target {
	eco := hosts[host]
	segs, ok := segments(u.EscapedPath())
	if !ok {
		return target{kind: unclear, eco: eco, file: u.Path}
	}
	switch host {
	case "pypi.org":
		if len(segs) == 2 && strings.EqualFold(segs[0], "simple") {
			if name := normalizePyPIName(segs[1]); validPyPIName(name) {
				return target{kind: index, eco: PyPI, name: name}
			}
			return target{kind: unclear, eco: PyPI, file: segs[1]}
		}
		return target{kind: other, eco: PyPI}
	case "files.pythonhosted.org":
		if len(segs) == 0 {
			return target{kind: other, eco: PyPI}
		}
		file := segs[len(segs)-1]
		t := target{kind: download, eco: PyPI, file: file, readings: pypiFile(file)}
		if len(t.readings) == 0 {
			t.kind = unclear
		} else {
			t.name = t.readings[0].name
		}
		return t
	}
	return classifyNPM(segs)
}

func classifyNPM(segs []string) target {
	t := target{kind: other, eco: NPM}
	if len(segs) == 0 || segs[0] == "-" {
		return t
	}
	name, rest := segs[0], segs[1:]
	if strings.HasPrefix(name, "@") {
		if len(rest) == 0 {
			return t
		}
		name, rest = name+"/"+rest[0], rest[1:]
	}
	if !validNPMName(name) {
		return target{kind: unclear, eco: NPM, file: strings.Join(segs, "/")}
	}
	t.name = name
	switch {
	case len(rest) == 0:
		t.kind = index
	case len(rest) == 1 && rest[0] != "-":
		t.kind = manifest
	default:
		file := rest[len(rest)-1]
		t.file = file
		_, base, scoped := strings.Cut(name, "/")
		if !scoped {
			base = name
		}
		version, ok := strings.CutPrefix(strings.TrimSuffix(file, ".tgz"), base+"-")
		if rest[0] != "-" || !strings.HasSuffix(file, ".tgz") || !ok || version == "" {
			t.kind = unclear
			return t
		}
		t.kind, t.readings = download, []reading{{name, version}}
	}
	return t
}

// segments are the decoded segments of an escaped path, where an encoded
// slash separates as a plain one does (npm asks for @scope%2fname). ok is
// false for a path the registry could read as another one.
func segments(escaped string) ([]string, bool) {
	p, err := url.PathUnescape(strings.Trim(escaped, "/"))
	if err != nil || strings.ContainsAny(p, "%\\;\x00") {
		return nil, false
	}
	if p = strings.Trim(p, "/"); p == "" {
		return nil, true
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, false
		}
	}
	return segs, true
}

var sdistSuffixes = []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tgz", ".tar.Z", ".zip", ".tar"}

// pypiRelease is the release file that file is, or describes: an index names
// good-1.0.tar.gz, not its metadata or signature.
func pypiRelease(file string) string {
	for _, s := range []string{".metadata", ".asc", ".provenance"} {
		file = strings.TrimSuffix(file, s)
	}
	return file
}

// pypiFile are the packages a file name on files.pythonhosted.org can be.
func pypiFile(file string) []reading {
	file = pypiRelease(file)
	if stem, ok := strings.CutSuffix(file, ".whl"); ok {
		return builtFile(stem, 5)
	}
	if stem, ok := strings.CutSuffix(file, ".egg"); ok {
		return builtFile(stem, 2)
	}
	for _, s := range sdistSuffixes {
		stem, ok := strings.CutSuffix(file, s)
		if !ok {
			continue
		}
		// Only a split that leaves a version counts: foo-bar-1.0 is not
		// foo's version "bar-1.0".
		var out []reading
		for i := len(stem) - 1; i > 0; i-- {
			if stem[i] != '-' {
				continue
			}
			name, version := normalizePyPIName(stem[:i]), stem[i+1:]
			if validPyPIName(name) && pep440.MatchString(strings.ToLower(version)) {
				out = append(out, reading{name, version})
			}
		}
		return out
	}
	return nil
}

// builtFile reads name-version-..., whose name never holds a dash.
func builtFile(stem string, parts int) []reading {
	f := strings.Split(stem, "-")
	if len(f) < parts {
		return nil
	}
	name := normalizePyPIName(f[0])
	if !validPyPIName(name) || f[1] == "" {
		return nil
	}
	return []reading{{name, f[1]}}
}

// plural is for the notices npm prints.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
