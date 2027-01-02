package packagefirewall

import (
	"bytes"
	"context"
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
	// indexMaxBytes bounds one package index. npm's own, one of the
	// largest, was 26 MB in January 2027.
	indexMaxBytes = 64 << 20
)

var (
	errIndexTooLarge = errors.New("the index is too large")
	// errCutOff is an index the registry did not send to its end.
	errCutOff = errors.New("the index was cut off")
)

// rewrite runs edit over a registry document and answers with the result,
// or refuses the package when the document cannot be read. edit's pieces may
// share the document's memory.
func (f *Firewall) rewrite(resp *http.Response, eco Ecosystem, name string, edit func(raw []byte) ([][]byte, *Refusal, error)) {
	if resp.StatusCode != http.StatusOK || resp.Request != nil && resp.Request.Method == http.MethodHead {
		return
	}
	ctx := context.Background()
	if resp.Request != nil {
		ctx = resp.Request.Context()
	}
	h := &hold{b: f.env.Budget, account: f.env.Account}
	var raw []byte
	var out [][]byte
	var refused *Refusal
	var err error
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		err = fmt.Errorf("unexpected encoding %q", enc)
	} else {
		raw, err = h.read(ctx, resp.Body, resp.ContentLength)
		if err != nil && !errors.Is(err, errBusy) && !errors.Is(err, errIndexTooLarge) {
			err = fmt.Errorf("%w: %w", errCutOff, err)
		}
	}
	if err == nil && !json.Valid(raw) {
		err = errNotJSON
	}
	if err == nil {
		out, refused, err = edit(raw)
	}
	if err != nil {
		e := Event{Ecosystem: eco, Package: name, Reason: ReasonUnreadable}
		switch {
		case errors.Is(err, errBusy):
			e.Reason = ReasonBusy
		case errors.Is(err, errCutOff):
			e.Reason = ReasonUnavailable
		}
		if ctx.Err() != nil {
			// The VM hung up, as npm does when it stops its update check:
			// nobody gets the answer, and nothing was refused.
			refused = refusal(e)
		} else {
			refused = f.refuse(e)
		}
	}
	if refused != nil {
		h.release()
		replace(resp, refused)
		return
	}
	n := 0
	for _, p := range out {
		n += len(p)
	}
	setBody(resp, newPieces(out, h.release), n)
	// The VM must ask again rather than keep this copy past a rule change.
	resp.Header.Set("Cache-Control", "no-cache")
}

func setBody(resp *http.Response, body io.ReadCloser, n int) {
	_ = resp.Body.Close()
	resp.Body = body
	resp.ContentLength = int64(n)
	resp.TransferEncoding, resp.Trailer = nil, nil
	for _, h := range []string{"Etag", "Last-Modified", "Content-Encoding", "Content-Range", "Accept-Ranges", "Transfer-Encoding",
		"Digest", "Repr-Digest", "Content-Digest", "Content-Md5"} {
		resp.Header.Del(h)
	}
	resp.Header.Set("Content-Length", strconv.Itoa(n))
}

// replace turns resp into r.
func replace(resp *http.Response, r *Refusal) {
	b := r.body()
	body := io.NopCloser(bytes.NewReader(b))
	if resp.Request != nil && resp.Request.Method == http.MethodHead {
		body = http.NoBody
	}
	setBody(resp, body, len(b))
	resp.StatusCode = r.status()
	resp.Status = strconv.Itoa(resp.StatusCode) + " " + http.StatusText(resp.StatusCode)
	r.header(resp.Header)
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
	f.rewrite(resp, NPM, name, func(raw []byte) ([][]byte, *Refusal, error) {
		top, err := members(raw, span{0, len(raw)})
		if err != nil {
			return nil, nil, err
		}
		fields, err := named(top, "versions", "time", "dist-tags")
		if err != nil {
			return nil, nil, err
		}
		if _, ok := fields["versions"]; !ok {
			return [][]byte{raw}, nil, nil // unpublished: nothing to install
		}
		versions, err := members(raw, fields["versions"].value)
		if err != nil {
			return nil, nil, err
		}
		var timeMembers []member
		if t, ok := fields["time"]; ok {
			if timeMembers, err = members(raw, t.value); err != nil {
				return nil, nil, err
			}
		}
		times := make(map[string]time.Time, len(timeMembers))
		for _, m := range timeMembers {
			var at time.Time
			if json.Unmarshal(m.value.of(raw), &at) == nil && !at.IsZero() { // missing or bad is unknown
				times[m.key] = at
			}
		}
		seen, hidden, kept := map[string]time.Time{}, map[string]Event{}, []span{}
		var left []string
		for _, v := range versions {
			at := times[v.key]
			if ages && !at.IsZero() {
				seen[name+"@"+v.key] = at
			}
			e, bad := f.named(NPM, name, v.key)
			bad = bad && e.Blocked
			if !bad && ages {
				e, bad = f.aged(NPM, name, v.key, at)
			}
			if bad {
				hidden[v.key] = e
				continue
			}
			kept, left = append(kept, v.whole), append(left, v.key)
		}
		f.remember(seen)
		if len(hidden) == 0 {
			return [][]byte{raw}, nil, nil
		}
		f.record(hidden)
		if len(left) == 0 {
			return nil, f.allHidden(hidden), nil
		}
		values := map[string][][]byte{"versions": joined(raw, "{", "}", kept)}
		if len(timeMembers) > 0 {
			keptTimes := []span{}
			for _, m := range timeMembers {
				if hidden[m.key].Reason == "" {
					keptTimes = append(keptTimes, m.whole)
				}
			}
			values["time"] = joined(raw, "{", "}", keptTimes)
		}
		if t, ok := fields["dist-tags"]; ok {
			b, err := retag(t.value.of(raw), hidden, left)
			if err != nil {
				return nil, nil, err
			}
			values["dist-tags"] = [][]byte{b}
		}
		// npm prints this header, so a version it cannot find is explained.
		resp.Header.Set("Npm-Notice", notice(name, hidden))
		return withValues(raw, top, values), nil, nil
	})
}

// retag moves latest off a hidden version, and drops other tags on one.
func retag(raw []byte, hidden map[string]Event, left []string) ([]byte, error) {
	tags := map[string]string{}
	if err := json.Unmarshal(raw, &tags); err != nil {
		return nil, err
	}
	for tag, v := range tags {
		if hidden[v].Reason == "" {
			continue
		}
		if older := newestUpTo(left, v); tag == "latest" && older != "" {
			tags[tag] = older
		} else {
			delete(tags, tag)
		}
	}
	return json.Marshal(tags)
}

// newestUpTo is the highest version left that is not above v, a release if
// there is one.
func newestUpTo(versions []string, v string) string {
	best, bestPre := "", ""
	for _, have := range versions {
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
	f.rewrite(resp, t.eco, t.name, func(raw []byte) ([][]byte, *Refusal, error) {
		var m struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, nil, err
		}
		if e, ok := f.named(t.eco, t.name, m.Version); ok && e.Blocked {
			return nil, f.refuse(e), nil
		}
		return [][]byte{raw}, nil, nil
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
	f.rewrite(resp, PyPI, name, func(raw []byte) ([][]byte, *Refusal, error) {
		top, err := members(raw, span{0, len(raw)})
		if err != nil {
			return nil, nil, err
		}
		fields, err := named(top, "files", "versions")
		if err != nil {
			return nil, nil, err
		}
		files, err := elements(raw, fields["files"].value)
		if err != nil {
			return nil, nil, err
		}
		seen, hidden, left := map[string]time.Time{}, map[string]Event{}, map[string]bool{}
		kept := []span{}
		var page bytes.Buffer
		for _, one := range files {
			var e pypiFileEntry
			if err := json.Unmarshal(one.of(raw), &e); err != nil {
				return nil, nil, err
			}
			at, _ := time.Parse(time.RFC3339, e.UploadTime) // missing or bad is unknown
			if f.policy.minAge > 0 && !at.IsZero() {
				seen[e.Filename] = at
			}
			version := versionIn(e.Filename, name)
			if ev, bad := f.refusedVersion(PyPI, name, version, at); bad {
				hidden[version] = ev
				continue
			}
			left[normalizePEP440(version)] = true
			kept = append(kept, one)
			if !asJSON {
				e.link(&page)
			}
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
			title := html.EscapeString(name)
			return [][]byte{[]byte("<!DOCTYPE html>\n<html><head><meta name=\"pypi:repository-version\" content=\"1.0\"><title>Links for " +
				title + "</title></head><body>\n"), page.Bytes(), []byte("</body></html>\n")}, nil, nil
		}
		if len(hidden) == 0 {
			return [][]byte{raw}, nil, nil
		}
		values := map[string][][]byte{"files": joined(raw, "[", "]", kept)}
		if v, ok := fields["versions"]; ok {
			var versions []string
			if err := json.Unmarshal(v.value.of(raw), &versions); err != nil {
				return nil, nil, err
			}
			b, err := json.Marshal(slices.DeleteFunc(versions, func(v string) bool { return !left[normalizePEP440(v)] }))
			if err != nil {
				return nil, nil, err
			}
			values["versions"] = [][]byte{b}
		}
		return withValues(raw, top, values), nil, nil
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

// link writes the file's line of a PEP 503 page.
func (f pypiFileEntry) link(b *bytes.Buffer) {
	href := f.URL
	if h := f.Hashes["sha256"]; h != "" {
		href += "#sha256=" + h
	}
	fmt.Fprintf(b, "<a href=\"%s\"", html.EscapeString(href))
	if f.RequiresPython != "" {
		fmt.Fprintf(b, " data-requires-python=\"%s\"", html.EscapeString(f.RequiresPython))
	}
	if on, text := flag(f.CoreMetadata); on {
		if text == "" {
			text = "true"
		}
		fmt.Fprintf(b, " data-core-metadata=\"%[1]s\" data-dist-info-metadata=\"%[1]s\"", html.EscapeString(text))
	}
	if on, text := flag(f.Yanked); on {
		fmt.Fprintf(b, " data-yanked=\"%s\"", html.EscapeString(text))
	}
	fmt.Fprintf(b, ">%s</a><br>\n", html.EscapeString(f.Filename))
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
