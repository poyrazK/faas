//nolint:bodyclose // every response here is a recorder's
package packagefirewall

// adr: 20270101150000

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var clock = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func testList() *List {
	return NewList([]Advisory{
		{ID: "MAL-2026-1", Packages: []Affected{{Ecosystem: NPM, Name: "evil", All: true}, {Ecosystem: PyPI, Name: "Evil_Py", All: true}}},
		{ID: "MAL-2026-2", Packages: []Affected{{Ecosystem: NPM, Name: "good", Versions: []string{"1.2.0"}},
			{Ecosystem: PyPI, Name: "good", Versions: []string{"1.2"}}}},
		{ID: "MAL-2026-3", Packages: []Affected{{Ecosystem: NPM, Name: "ranged", Ranges: []Range{{Introduced: "2.0.0", Fixed: "2.0.5"}}}}},
	}, clock)
}

// ask sends a request through the firewall to a registry that answers
// header and body, and returns what the VM gets.
func ask(t *testing.T, f *Firewall, rawURL, accept string, header map[string]string, body string) (*http.Response, string, *http.Request) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	req.Header.Set("If-None-Match", `"old"`)
	req.Header.Set("Accept", accept)
	check, refused := f.Request(req, u.Host)
	rec := httptest.NewRecorder()
	if refused != nil {
		refused.Write(rec)
	} else {
		for k, v := range header {
			rec.Header().Set(k, v)
		}
		_, _ = io.WriteString(rec, body)
	}
	resp := rec.Result()
	resp.Request = req
	if check != nil {
		check(resp)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b), req
}

func newTest(t *testing.T, p Policy) (*Firewall, *[]Event) {
	t.Helper()
	var hits []Event
	f, err := New(p, func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	return f.With(Env{List: testList(), OnHit: func(e Event) { hits = append(hits, e) }}), &hits
}

const (
	npmHost  = "https://registry.npmjs.org"
	fileHost = "https://files.pythonhosted.org/packages/aa/bb/cc/"
)

func TestMalwareDownloads(t *testing.T) {
	for _, tc := range []struct {
		url     string
		blocked bool
	}{
		{npmHost + "/evil/-/evil-9.9.9.tgz", true},
		{npmHost + "/evil", true},
		{npmHost + "/evil/latest", true},
		{"https://registry.yarnpkg.com/evil/-/evil-9.9.9.tgz", true},
		{"https://registry.npmjs.com/evil/-/evil-9.9.9.tgz", true},
		{npmHost + "/good/-/good-1.2.0.tgz", true},
		{npmHost + "/good/-/good-1.2.0.tgz?x=1", true},
		{npmHost + "/good%2f-%2fgood-1.2.0.tgz", true},
		{npmHost + "/good/-/good-1.2.1.tgz", false},
		{npmHost + "/@evil/good/-/good-1.2.0.tgz", false},
		{npmHost + "/ranged/-/ranged-2.0.4.tgz", true},
		{npmHost + "/ranged/-/ranged-2.0.5.tgz", false},
		// A path the registry could read as another one.
		{npmHost + "/x/../evil/-/evil-1.0.0.tgz", true},
		{npmHost + "/good//-/good-1.2.1.tgz", true},
		{npmHost + "/good/%252d/good-1.2.0.tgz", true},
		{npmHost + "/harmless/-/evil-1.0.0.tgz", true},
		{npmHost + "/-/ping", false},
		{"https://pypi.org/simple/evil-py/", true},
		{"https://pypi.org/simple/Evil.Py/", true},
		{fileHost + "evil_py-1.0-py3-none-any.whl", true},
		{fileHost + "evil_py-1.0-py3-none-any.whl.metadata", true},
		{fileHost + "Evil-Py-1.0.tar.gz", true},
		{fileHost + "good-1.2.0.tar.gz", true},
		{fileHost + "good-1.3.tar.gz", false},
		{fileHost + "evil-py-tools-1.0.tar.gz", false},
		{fileHost + "mystery.bin", true},
		{"https://example.com/evil/-/evil-9.9.9.tgz", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			f, hits := newTest(t, Policy{Malware: Block})
			resp, body, _ := ask(t, f, tc.url, "", nil, "file")
			if got := resp.StatusCode == http.StatusForbidden; got != tc.blocked {
				t.Fatalf("status %d, body %s", resp.StatusCode, body)
			}
			if tc.blocked && (!strings.Contains(body, CodeBlocked) || len(*hits) != 1 || !(*hits)[0].Blocked) {
				t.Errorf("body %s, hits %+v", body, *hits)
			}

			f, hits = newTest(t, Policy{Malware: Report})
			if resp, body, _ = ask(t, f, tc.url, "", nil, "file"); resp.StatusCode != http.StatusOK || body != "file" {
				t.Errorf("report mode: %d %s", resp.StatusCode, body)
			}
			for _, h := range *hits {
				if h.Blocked {
					t.Errorf("report mode blocked %+v", h)
				}
			}
			if tc.blocked && strings.Contains(tc.url, "/evil/-/evil-9") && len(*hits) != 1 {
				t.Errorf("report mode recorded %+v", *hits)
			}
		})
	}
}

func TestOtherMethodsPass(t *testing.T) {
	f, _ := newTest(t, Policy{Malware: Block, MinAgeDays: 3})
	req := httptest.NewRequest(http.MethodPost, npmHost+"/-/npm/v1/security/advisories/bulk", nil)
	if check, refused := f.Request(req, "registry.npmjs.org"); check != nil || refused != nil {
		t.Error("npm audit was touched")
	}
}

const npmDoc = `{"name":"good","dist-tags":{"latest":"1.3.0","next":"2.0.0-rc.1","old":"1.0.0"},"versions":{
"1.0.0":{"name":"good","version":"1.0.0"},"1.2.0":{"version":"1.2.0"},"1.2.5":{"version":"1.2.5"},"1.3.0":{"version":"1.3.0"},"2.0.0-rc.1":{"version":"2.0.0-rc.1"}},
"time":{"created":"2020-01-01T00:00:00Z","1.0.0":"2020-01-01T00:00:00Z","1.2.0":"2021-01-01T00:00:00Z","1.2.5":"2022-01-01T00:00:00Z","1.3.0":"2027-01-09T00:00:00.000Z","2.0.0-rc.1":"2027-01-09T00:00:00Z"}}`

func npmVersions(t *testing.T, body string) (versions []string, tags map[string]string) {
	t.Helper()
	var d struct {
		Versions map[string]any    `json:"versions"`
		Tags     map[string]string `json:"dist-tags"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	for v := range d.Versions {
		versions = append(versions, v)
	}
	slices.Sort(versions)
	return versions, d.Tags
}

func TestNPMIndexHidesVersions(t *testing.T) {
	f, hits := newTest(t, Policy{Malware: Block, MinAgeDays: 3})
	resp, body, req := ask(t, f, npmHost+"/good", "application/vnd.npm.install-v1+json", map[string]string{"ETag": `"a"`}, npmDoc)
	versions, tags := npmVersions(t, body)
	if want := []string{"1.0.0", "1.2.5"}; !slices.Equal(versions, want) {
		t.Errorf("versions %v, want %v", versions, want)
	}
	if tags["latest"] != "1.2.5" || tags["old"] != "1.0.0" || tags["next"] != "" {
		t.Errorf("tags %v", tags)
	}
	if req.Header.Get("Accept") != "application/json" || req.Header.Get("If-None-Match") != "" || resp.Header.Get("ETag") != "" {
		t.Errorf("request %v, response %v", req.Header, resp.Header)
	}
	if !strings.Contains(resp.Header.Get("Npm-Notice"), "hid 3 versions") || len(*hits) != 2 {
		t.Errorf("notice %q, hits %+v", resp.Header.Get("Npm-Notice"), *hits)
	}
	if resp.ContentLength != int64(len(body)) {
		t.Errorf("length %d of %d", resp.ContentLength, len(body))
	}

	for _, h := range *hits {
		if !h.Hidden {
			t.Errorf("a hidden version was recorded as a stopped install: %+v", h)
		}
	}

	// Without an age rule the short document npm asked for is kept.
	f, _ = newTest(t, Policy{Malware: Block})
	_, body, req = ask(t, f, npmHost+"/good", "application/vnd.npm.install-v1+json", nil, npmDoc)
	if versions, _ = npmVersions(t, body); slices.Contains(versions, "1.2.0") || len(versions) != 4 || req.Header.Get("Accept") == "application/json" {
		t.Errorf("versions %v, accept %s", versions, req.Header.Get("Accept"))
	}

	// A package no rule names is not read at all.
	f, _ = newTest(t, Policy{Malware: Block})
	if _, body, req = ask(t, f, npmHost+"/other", "", nil, "not json"); body != "not json" || req.Header.Get("If-None-Match") == "" {
		t.Errorf("other package was changed: %s", body)
	}
}

func TestUnreadableAndEmptiedIndexes(t *testing.T) {
	f, _ := newTest(t, Policy{Malware: Off, MinAgeDays: 3})
	if resp, body, _ := ask(t, f, npmHost+"/other", "", nil, "not json"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("unreadable index: %d %s", resp.StatusCode, body)
	}
	// A client that hung up was not refused anything.
	f, hits := newTest(t, Policy{Malware: Off, MinAgeDays: 3})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, npmHost+"/npm", nil).WithContext(ctx)
	check, _ := f.Request(req, "registry.npmjs.org")
	cancel()
	check(&http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{")), Request: req})
	if len(*hits) != 0 {
		t.Errorf("a hang-up was recorded: %+v", *hits)
	}
	young := `{"versions":{"1.0.0":{}},"time":{"1.0.0":"2027-01-10T00:00:00Z"}}`
	if resp, body, _ := ask(t, f, npmHost+"/other", "", nil, young); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "recently") {
		t.Errorf("emptied index: %d %s", resp.StatusCode, body)
	}
	noTime := `{"versions":{"1.0.0":{}}}`
	if resp, body, _ := ask(t, f, npmHost+"/other", "", nil, noTime); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "not known") {
		t.Errorf("index without times: %d %s", resp.StatusCode, body)
	}
}

func TestAgeAtDownload(t *testing.T) {
	old, young := clock.Add(-96*time.Hour).Format(http.TimeFormat), clock.Add(-time.Hour).Format(http.TimeFormat)
	p := Policy{Malware: Off, MinAgeDays: 3, AgeExempt: []string{"npm:fast", "npm:one@1.0.0", "pypi:Fast_Py"}}
	for _, tc := range []struct {
		url, modified string
		blocked       bool
	}{
		{npmHost + "/slow/-/slow-1.0.0.tgz", old, false},
		{npmHost + "/slow/-/slow-1.0.0.tgz", young, true},
		{npmHost + "/slow/-/slow-1.0.0.tgz", "", true},
		{npmHost + "/fast/-/fast-1.0.0.tgz", young, false},
		{npmHost + "/one/-/one-1.0.0.tgz", young, false},
		{npmHost + "/one/-/one-1.0.1.tgz", young, true},
		{fileHost + "slow-1.0.tar.gz", young, true},
		{fileHost + "slow-1.0.tar.gz", old, false},
		{fileHost + "fast-py-1.0.tar.gz", young, false},
	} {
		f, _ := newTest(t, p)
		h := map[string]string{}
		if tc.modified != "" {
			h["Last-Modified"] = tc.modified
		}
		if resp, body, _ := ask(t, f, tc.url, "", h, "file"); (resp.StatusCode == http.StatusForbidden) != tc.blocked {
			t.Errorf("%s modified %q: %d %s", tc.url, tc.modified, resp.StatusCode, body)
		}
	}

	// The index's publish time wins over a file the registry rewrote.
	f, _ := newTest(t, p)
	ask(t, f, npmHost+"/good", "", nil, npmDoc)
	if resp, body, _ := ask(t, f, npmHost+"/good/-/good-1.2.5.tgz", "", map[string]string{"Last-Modified": young}, "file"); body != "file" {
		t.Errorf("rewritten file: %d %s", resp.StatusCode, body)
	}
}

const pypiDoc = `{"meta":{"api-version":"1.4"},"name":"good","versions":["1.1","1.2","1.3"],"files":[
{"filename":"good-1.1.tar.gz","url":"https://files.pythonhosted.org/packages/a/good-1.1.tar.gz","hashes":{"sha256":"aa"},"requires-python":">=3.8","yanked":false,"core-metadata":false,"upload-time":"2020-01-01T00:00:00.123456Z"},
{"filename":"good-1.1-py3-none-any.whl","url":"https://files.pythonhosted.org/packages/a/good-1.1-py3-none-any.whl","hashes":{"sha256":"bb"},"yanked":"broken \"wheel\"","core-metadata":{"sha256":"cc"},"upload-time":"2020-01-01T00:00:00Z"},
{"filename":"good-1.2.tar.gz","url":"https://files.pythonhosted.org/packages/a/good-1.2.tar.gz","hashes":{},"upload-time":"2020-01-01T00:00:00Z"},
{"filename":"good-1.3.tar.gz","url":"https://files.pythonhosted.org/packages/a/good-1.3.tar.gz","hashes":{},"upload-time":"2027-01-10T00:00:00Z"}]}`

func TestPyPIIndexHidesFiles(t *testing.T) {
	f, _ := newTest(t, Policy{Malware: Block, MinAgeDays: 3})
	_, body, _ := ask(t, f, "https://pypi.org/simple/good/", "application/vnd.pypi.simple.v1+json, text/html; q=0.01", nil, pypiDoc)
	var d struct {
		Versions []string         `json:"versions"`
		Files    []map[string]any `json:"files"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil || len(d.Files) != 2 || !slices.Equal(d.Versions, []string{"1.1"}) {
		t.Errorf("%v: %s", err, body)
	}

	resp, body, req := ask(t, f, "https://pypi.org/simple/good/", "text/html", nil, pypiDoc)
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || req.Header.Get("Accept") != pypiJSON {
		t.Errorf("content type %s, asked for %s", resp.Header.Get("Content-Type"), req.Header.Get("Accept"))
	}
	for _, want := range []string{`good-1.1.tar.gz#sha256=aa" data-requires-python="&gt;=3.8">`,
		`data-core-metadata="sha256=cc"`, `data-yanked="broken &#34;wheel&#34;"`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	if strings.Contains(body, "good-1.2") || strings.Contains(body, "good-1.3") {
		t.Errorf("hidden file in %s", body)
	}
}

func TestPolicyRefs(t *testing.T) {
	for _, bad := range []string{"left-pad", "npm:", "npm:a b", "gem:rails", "npm:x@", "npm:x@^1", "pypi:-x", "npm:../x"} {
		if (Policy{Malware: Off, Deny: []string{bad}}).Validate() == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	f, _ := newTest(t, Policy{Malware: Off, Deny: []string{"npm:@acme/x@1.0.0", "pypi:Foo.Bar"}})
	for u, blocked := range map[string]bool{
		npmHost + "/@acme%2fx/-/x-1.0.0.tgz": true, npmHost + "/@acme/x/-/x-1.0.1.tgz": false,
		fileHost + "foo_bar-2.0-py3-none-any.whl": true,
	} {
		if resp, body, _ := ask(t, f, u, "", nil, "file"); (resp.StatusCode == http.StatusForbidden) != blocked {
			t.Errorf("%s: %d %s", u, resp.StatusCode, body)
		}
	}
}

func TestNormalizePEP440(t *testing.T) {
	for in, want := range map[string]string{"1.0": "1", "v1.0.0": "1", "1.0-alpha1": "1a1", "1.0.0A1": "1a1", "01.2": "1.2",
		"1.0-1": "1.post1", "1.0.post1": "1.post1", "1!2.0": "1!2", "1.0.DEV3": "1.dev3", "1.0+ubuntu-1": "1+ubuntu.1", "nope": "nope"} {
		if got := normalizePEP440(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// source is an OSV export that can change.
type source struct {
	records map[string]string // id -> JSON
	changed map[string]string // id -> modified
	gets    []string
}

func (s *source) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	dir, file, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.gets = append(s.gets, file)
	if dir != "npm" {
		if file == "modified_id.csv" {
			return
		}
		http.NotFound(w, r)
		return
	}
	switch {
	case file == "modified_id.csv":
		for id, at := range s.changed {
			_, _ = fmt.Fprintf(w, "%s,%s\n", at, id)
		}
		_, _ = fmt.Fprintln(w, "2026-01-01T00:00:00Z,GHSA-aaaa-bbbb-cccc")
	case file == "all.zip":
		z := zip.NewWriter(w)
		for id, rec := range s.records {
			m, _ := z.Create(id + ".json")
			_, _ = io.WriteString(m, rec)
		}
		_ = z.Close()
	default:
		_, _ = io.WriteString(w, s.records[strings.TrimSuffix(file, ".json")])
	}
}

func (s *source) put(id, name, at, extra string) {
	s.changed[id] = at
	s.records[id] = fmt.Sprintf(`{"id":%q,"modified":%q%s,"affected":[{"package":{"name":%q,"ecosystem":"npm"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}`,
		id, at, extra, name)
}

func TestFeed(t *testing.T) {
	src := &source{records: map[string]string{}, changed: map[string]string{}}
	for i := range feedChangesMax + 1 {
		src.put(fmt.Sprintf("MAL-2026-%d", i), fmt.Sprintf("bad%d", i), "2026-01-01T00:00:00Z", "")
	}
	srv := httptest.NewServer(src)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "malware.list")
	f := &Feed{BaseURL: srv.URL, Path: path, Now: func() time.Time { return clock }}
	file := &ListFile{Path: path}
	if _, err := file.Reload(); !errors.Is(err, os.ErrNotExist) || file.List() != nil {
		t.Fatalf("no file: %v", err)
	}
	if n, err := f.Refresh(context.Background()); err != nil || n != feedChangesMax+1 {
		t.Fatal(n, err)
	}
	reload := func(want bool) {
		t.Helper()
		if changed, err := file.Reload(); err != nil || changed != want {
			t.Fatalf("reload: %t %v", changed, err)
		}
	}
	reload(true)
	reload(false)
	if _, ok := file.List().find(NPM, "bad7", "1.0.0"); !ok || !slices.Contains(src.gets, "all.zip") || !file.List().Updated.Equal(clock) {
		t.Fatalf("first refresh: %d packages, updated %s, %v", file.List().Len(), file.List().Updated, src.gets)
	}

	// Later, only what changed is fetched; a withdrawn report goes.
	src.gets = nil
	src.put("MAL-2027-1", "fresh", "2027-01-02T00:00:00Z", "")
	src.put("MAL-2026-7", "bad7", "2027-01-02T00:00:00Z", `,"withdrawn":"2027-01-02T00:00:00Z"`)
	if _, err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	reload(true)
	_, fresh := file.List().find(NPM, "fresh", "")
	_, withdrawn := file.List().find(NPM, "bad7", "")
	if !fresh || withdrawn || slices.Contains(src.gets, "all.zip") || len(src.gets) != 4 {
		t.Errorf("fresh %t, withdrawn %t, gets %v", fresh, withdrawn, src.gets)
	}

	// A source that lost its reports does not empty the list, and a damaged
	// file does not take the last one from a running proxy.
	src.changed = map[string]string{"MAL-2026-1": "2026-01-01T00:00:00Z"}
	if _, err := f.Refresh(context.Background()); err == nil {
		t.Error("a broken source was taken")
	}
	reload(false)
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Reload(); err == nil || file.List().Len() < feedChangesMax {
		t.Errorf("a damaged file was taken: %v", err)
	}
	left, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(left) != 1 {
		t.Errorf("files left: %v %v", left, err)
	}
}

func TestBudget(t *testing.T) {
	b := NewBudget(400<<10, 200<<10)
	f, _ := newTest(t, Policy{Malware: Off, MinAgeDays: 3})
	f = f.With(Env{Budget: b, Account: "a"})
	get := func(ctx context.Context, body string) *http.Response {
		req := httptest.NewRequest(http.MethodGet, npmHost+"/good", nil).WithContext(ctx)
		check, _ := f.Request(req, "registry.npmjs.org") //nolint:contextcheck // the context is the request's
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}
		check(resp)
		return resp
	}
	held := get(t.Context(), npmDoc)
	if b.Used() == 0 {
		t.Error("an index being sent holds nothing")
	}
	_ = held.Body.Close()
	_ = held.Body.Close()
	if b.Used() != 0 {
		t.Errorf("%d bytes held after the body closed", b.Used())
	}
	// One account cannot take all of it; what it had is given back.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if resp := get(ctx, strings.Repeat(" ", 300<<10)); resp.StatusCode == http.StatusOK || b.Used() != 0 {
		t.Errorf("status %d, %d bytes held", resp.StatusCode, b.Used())
	}
	h := &hold{b: b, account: "b"}
	if err := h.grow(t.Context(), 200<<10); err != nil {
		t.Error(err)
	}
}

func TestBusyIsWorthARetry(t *testing.T) {
	rec := httptest.NewRecorder()
	refusal(Event{Ecosystem: NPM, Package: "x", Reason: ReasonBusy}).Write(rec)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("%d %v", rec.Code, rec.Header())
	}
}

func FuzzMembers(f *testing.F) {
	f.Add(`{"a":1,"b\u0041":[1,{"x":"}"}],"c":{"d":"\\\""}, "e" : null }`)
	f.Add(`{}`)
	f.Add(npmDoc)
	f.Fuzz(func(t *testing.T, s string) {
		raw := []byte(s)
		want := map[string]json.RawMessage{}
		if !json.Valid(raw) || json.Unmarshal(raw, &want) != nil || want == nil {
			return
		}
		got, err := members(raw, span{0, len(raw)})
		if err != nil {
			t.Fatal(err)
		}
		last := map[string]string{}
		for _, m := range got {
			last[m.key] = string(m.value.of(raw))
		}
		if len(last) != len(want) {
			t.Fatalf("%q: %d members, want %d", s, len(last), len(want))
		}
		for k, v := range want {
			if last[k] != string(v) {
				t.Errorf("%q: %q is %q, want %q", s, k, last[k], v)
			}
		}
	})
}
