package packagefirewall

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	pypiJSON = "application/vnd.pypi.simple.v1+json"
	// indexMaxBytes bounds a package index; npm's largest are tens of MB.
	indexMaxBytes = 128 << 20
	// indexReadersMax bounds how many indexes the process holds at once.
	indexReadersMax = 8
)

// indexReaders is shared by every VM's firewall: indexes are read whole.
var indexReaders = make(chan struct{}, indexReadersMax)

var errIndexTooLarge = errors.New("the index is too large")

// readIndex reads a 200 response's body, which the caller replaces.
func readIndex(resp *http.Response) ([]byte, error) {
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil, fmt.Errorf("unexpected encoding %q", enc)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, indexMaxBytes+1))
	if err == nil && len(b) > indexMaxBytes {
		err = errIndexTooLarge
	}
	return b, err
}

// rewrite runs edit over a registry document and answers with the result,
// or refuses the package when the document cannot be read.
func (f *Firewall) rewrite(resp *http.Response, eco Ecosystem, name string, edit func([]byte) ([]byte, *Refusal, error)) {
	if resp.StatusCode != http.StatusOK || resp.Request != nil && resp.Request.Method == http.MethodHead {
		return
	}
	indexReaders <- struct{}{}
	defer func() { <-indexReaders }()
	raw, err := readIndex(resp)
	var out []byte
	var refused *Refusal
	if err == nil {
		out, refused, err = edit(raw)
	}
	if err != nil {
		e := Event{Ecosystem: eco, Package: name, Reason: ReasonUnreadable}
		if resp.Request != nil && resp.Request.Context().Err() != nil {
			// The VM hung up, as npm does when it stops its update check:
			// nobody gets the answer, and nothing was refused.
			refused = refusal(e)
		} else {
			refused = f.refuse(e)
		}
	}
	if refused != nil {
		replace(resp, refused)
		return
	}
	setBody(resp, out)
	// The VM must ask again rather than keep this copy past a rule change.
	resp.Header.Set("Cache-Control", "no-cache")
}

func setBody(resp *http.Response, b []byte) {
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	resp.ContentLength = int64(len(b))
	resp.TransferEncoding, resp.Trailer = nil, nil
	for _, h := range []string{"Etag", "Last-Modified", "Content-Encoding", "Content-Range", "Accept-Ranges", "Transfer-Encoding",
		"Digest", "Repr-Digest", "Content-Digest", "Content-Md5"} {
		resp.Header.Del(h)
	}
	resp.Header.Set("Content-Length", strconv.Itoa(len(b)))
}

// replace turns resp into r.
func replace(resp *http.Response, r *Refusal) {
	b := r.body()
	setBody(resp, b)
	if resp.Request != nil && resp.Request.Method == http.MethodHead {
		resp.Body = http.NoBody
	}
	resp.StatusCode, resp.Status = http.StatusForbidden, "403 Forbidden"
	resp.Header.Set("Content-Type", "application/problem+json")
	resp.Header.Set("Cache-Control", "no-store")
}

// refusedVersion is the first rule a version breaks.
func (f *Firewall) refusedVersion(eco Ecosystem, name, version string, published time.Time) (Event, bool) {
	if e, ok := f.named(eco, name, version); ok && e.Blocked {
		return e, true
	}
	return f.aged(eco, name, version, published)
}

// npmIndex drops refused versions, their times and the tags on them. ages
// is set when the document was asked for with publish times.
func (f *Firewall) npmIndex(resp *http.Response, name string, ages bool) {
	f.rewrite(resp, NPM, name, func(raw []byte) ([]byte, *Refusal, error) {
		doc, versions := map[string]json.RawMessage{}, map[string]json.RawMessage{}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, nil, err
		}
		if doc["versions"] == nil {
			return raw, nil, nil // unpublished: nothing to install
		}
		if err := json.Unmarshal(doc["versions"], &versions); err != nil {
			return nil, nil, err
		}
		times, tags := map[string]json.RawMessage{}, map[string]string{}
		for field, into := range map[string]any{"time": &times, "dist-tags": &tags} {
			if doc[field] == nil {
				continue
			}
			if err := json.Unmarshal(doc[field], into); err != nil {
				return nil, nil, err
			}
		}
		seen, hidden := map[string]time.Time{}, map[string]Event{}
		for v := range versions {
			var at time.Time
			_ = json.Unmarshal(times[v], &at) // missing or bad is unknown
			if !at.IsZero() {
				seen[name+"@"+v] = at
			}
			e, bad := f.named(NPM, name, v)
			bad = bad && e.Blocked
			if !bad && ages {
				e, bad = f.aged(NPM, name, v, at)
			}
			if bad {
				hidden[v] = e
			}
		}
		f.remember(seen)
		if len(hidden) == 0 {
			return raw, nil, nil
		}
		f.record(hidden)
		if len(hidden) == len(versions) {
			return nil, f.allHidden(hidden), nil
		}
		for v := range hidden {
			delete(versions, v)
			delete(times, v)
		}
		for tag, v := range tags {
			if hidden[v].Reason == "" {
				continue
			}
			if older := newestUpTo(versions, v); tag == "latest" && older != "" {
				tags[tag] = older
			} else {
				delete(tags, tag)
			}
		}
		for field, from := range map[string]any{"versions": versions, "time": times, "dist-tags": tags} {
			if doc[field] == nil {
				continue
			}
			b, err := json.Marshal(from)
			if err != nil {
				return nil, nil, err
			}
			doc[field] = b
		}
		// npm prints this header, so a version it cannot find is explained.
		resp.Header.Set("Npm-Notice", notice(name, hidden))
		b, err := json.Marshal(doc)
		return b, nil, err
	})
}

// newestUpTo is the highest version left that is not above v, a release if
// there is one.
func newestUpTo(versions map[string]json.RawMessage, v string) string {
	best, bestPre := "", ""
	for have := range versions {
		if !semver.IsValid("v"+have) || semver.Compare("v"+have, "v"+v) > 0 {
			continue
		}
		into := &best
		if semver.Prerelease("v"+have) != "" {
			into = &bestPre
		}
		if *into == "" || semver.Compare("v"+have, "v"+*into) > 0 {
			*into = have
		}
	}
	if best == "" {
		return bestPre
	}
	return best
}

// record reports one event per reason, with the highest version: a package
// with hundreds of new builds is one line, not hundreds.
func (f *Firewall) record(hidden map[string]Event) {
	top := map[Reason]Event{}
	for _, v := range slices.Sorted(maps.Keys(hidden)) {
		e := hidden[v]
		if old, ok := top[e.Reason]; !ok || semver.Compare("v"+e.Version, "v"+old.Version) >= 0 {
			top[e.Reason] = e
		}
	}
	for _, r := range slices.Sorted(maps.Keys(top)) {
		e := top[r]
		e.Hidden = true
		f.onHit(e)
	}
}

// allHidden is the refusal of a package with no version left.
func (f *Firewall) allHidden(hidden map[string]Event) *Refusal {
	e := hidden[slices.Sorted(maps.Keys(hidden))[0]]
	for _, h := range hidden {
		if h.Reason == ReasonMalware {
			e = h
			break
		}
	}
	e.Version = ""
	return f.refuse(e)
}

func notice(name string, hidden map[string]Event) string {
	n := map[Reason]int{}
	for _, e := range hidden {
		n[e.Reason]++
	}
	var parts []string
	for _, r := range slices.Sorted(maps.Keys(n)) {
		parts = append(parts, fmt.Sprintf("%d %s", n[r], strings.ReplaceAll(string(r), "_", " ")))
	}
	return fmt.Sprintf("Gregale hid %s of %s: %s", plural(len(hidden), "version", "versions"), name, strings.Join(parts, ", "))
}

// manifest checks the one npm version a tag or version request answered.
// Its age is checked at download.
func (f *Firewall) manifest(resp *http.Response, t target) {
	f.rewrite(resp, t.eco, t.name, func(raw []byte) ([]byte, *Refusal, error) {
		var m struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, nil, err
		}
		if e, ok := f.named(t.eco, t.name, m.Version); ok && e.Blocked {
			return nil, f.refuse(e), nil
		}
		return raw, nil, nil
	})
}

func acceptsPyPIJSON(accept string) bool {
	return strings.Contains(accept, pypiJSON) || strings.Contains(accept, "application/vnd.pypi.simple.latest+json")
}

// pypiFileEntry is what the firewall and the HTML page need of a file.
type pypiFileEntry struct {
	Filename       string            `json:"filename"`
	URL            string            `json:"url"`
	Hashes         map[string]string `json:"hashes"`
	RequiresPython string            `json:"requires-python"`
	CoreMetadata   json.RawMessage   `json:"core-metadata"`
	Yanked         json.RawMessage   `json:"yanked"`
	UploadTime     string            `json:"upload-time"`
}

// pypiIndex drops refused files. The registry was asked for JSON; a client
// that did not ask for it gets the HTML page it expects.
func (f *Firewall) pypiIndex(resp *http.Response, name string, asJSON bool) {
	f.rewrite(resp, PyPI, name, func(raw []byte) ([]byte, *Refusal, error) {
		doc := map[string]json.RawMessage{}
		var files []json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(doc["files"], &files); err != nil {
			return nil, nil, err
		}
		seen, hidden, left := map[string]time.Time{}, map[string]Event{}, map[string]bool{}
		kept, entries := []json.RawMessage{}, []pypiFileEntry{}
		for _, one := range files {
			var e pypiFileEntry
			if err := json.Unmarshal(one, &e); err != nil {
				return nil, nil, err
			}
			at, _ := time.Parse(time.RFC3339, e.UploadTime) // missing or bad is unknown
			if !at.IsZero() {
				seen[e.Filename] = at
			}
			version := versionIn(e.Filename, name)
			if ev, bad := f.refusedVersion(PyPI, name, version, at); bad {
				hidden[version] = ev
				continue
			}
			left[normalizePEP440(version)] = true
			kept, entries = append(kept, one), append(entries, e)
		}
		f.remember(seen)
		if len(hidden) > 0 {
			f.record(hidden)
			if len(kept) == 0 {
				return nil, f.allHidden(hidden), nil
			}
		}
		if !asJSON {
			resp.Header.Set("Content-Type", "text/html; charset=utf-8")
			return pypiHTML(name, entries), nil, nil
		}
		if len(hidden) == 0 {
			return raw, nil, nil
		}
		var versions []string
		if json.Unmarshal(doc["versions"], &versions) == nil && versions != nil {
			versions = slices.DeleteFunc(versions, func(v string) bool { return !left[normalizePEP440(v)] })
			b, err := json.Marshal(versions)
			if err != nil {
				return nil, nil, err
			}
			doc["versions"] = b
		}
		b, err := json.Marshal(kept)
		if err != nil {
			return nil, nil, err
		}
		doc["files"] = b
		b, err = json.Marshal(doc)
		return b, nil, err
	})
}

// versionIn is the version in a file name of a package whose name is known.
func versionIn(file, name string) string {
	for _, r := range pypiFile(file) {
		if r.name == name {
			return r.version
		}
	}
	return ""
}

// pypiHTML is the PEP 503 page of files.
func pypiHTML(name string, files []pypiFileEntry) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<!DOCTYPE html>\n<html><head><meta name=\"pypi:repository-version\" content=\"1.0\"><title>Links for %s</title></head><body>\n",
		html.EscapeString(name))
	for _, f := range files {
		href := f.URL
		if h := f.Hashes["sha256"]; h != "" {
			href += "#sha256=" + h
		}
		fmt.Fprintf(&b, "<a href=\"%s\"", html.EscapeString(href))
		if f.RequiresPython != "" {
			fmt.Fprintf(&b, " data-requires-python=\"%s\"", html.EscapeString(f.RequiresPython))
		}
		if on, text := flag(f.CoreMetadata); on {
			if text == "" {
				text = "true"
			}
			fmt.Fprintf(&b, " data-core-metadata=\"%[1]s\" data-dist-info-metadata=\"%[1]s\"", html.EscapeString(text))
		}
		if on, text := flag(f.Yanked); on {
			fmt.Fprintf(&b, " data-yanked=\"%s\"", html.EscapeString(text))
		}
		fmt.Fprintf(&b, ">%s</a><br>\n", html.EscapeString(f.Filename))
	}
	b.WriteString("</body></html>\n")
	return b.Bytes()
}

// flag reads a member that is a boolean, a string, or an object of hashes.
func flag(raw json.RawMessage) (on bool, text string) {
	if json.Unmarshal(raw, &on) == nil {
		return on, ""
	}
	if json.Unmarshal(raw, &text) == nil {
		return true, text
	}
	var hashes map[string]string
	if json.Unmarshal(raw, &hashes) == nil && hashes["sha256"] != "" {
		return true, "sha256=" + hashes["sha256"]
	}
	return false, ""
}
