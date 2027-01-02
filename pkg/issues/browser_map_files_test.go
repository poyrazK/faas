// adr: 20261230093736
package issues

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
)

const handoffMap = `{"version":3,"sources":["../src/a.ts"],"sourcesContent":["PRIVATE"],"names":[],"mappings":"AAAA"}`

var handoffBuild = BrowserMapBuild{BuildID: "build", DeploymentID: "deployment", SourceSHA256: strings.Repeat("a", 64)}

func TestBrowserMapHandoff(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	rootfs := fstest.MapFS{
		"app/.next/static/chunks/a.js":                 file("a()"),
		"app/.next/static/chunks/a.js.map":             file(handoffMap),
		"app/.next/static/chunks/blog/[slug]/p.js":     file("p()\n//# sourceMappingURL=p.js.map"),
		"app/.next/static/chunks/blog/[slug]/p.js.map": file(handoffMap),
		"app/.next/static/polyfill.js":                 file("b()"),
		"app/.next/static/remote.js":                   file("c()\n//# sourceMappingURL=https://maps.example/c.js.map"),
		"app/.next/static/damaged.js":                  file("d()"),
		"app/.next/static/damaged.js.map":              file(`{"version":3,"sources":["d.ts"],"names":[],"mappings":"!!"}`),
		"app/server.js":                                file("server()"),
		"app/server.js.map":                            file(handoffMap),
	}
	dirs := []api.IssueBrowserSourceMapDirectory{{Directory: "/app/.next/static", URLPrefix: "/_next/static"}, {Directory: "/app/missing"}}
	var out bytes.Buffer
	if err := WriteBrowserMapHandoff(&out, handoffBuild, rootfs, dirs); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := io.ReadAll(gz); err != nil || bytes.Contains(raw, []byte("PRIVATE")) || bytes.Contains(raw, []byte("server")) {
		t.Fatalf("the handoff holds source text or a server bundle: %v", err)
	}
	maps, summary, err := ReadBrowserMapHandoff(bytes.NewReader(out.Bytes()), handoffBuild)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, m := range maps {
		paths = append(paths, m.Path)
		if len(m.BundleSHA256) != 64 || len(m.MapSHA256) != 64 || len(m.Content) == 0 {
			t.Errorf("incomplete map %+v", m)
		}
	}
	if !slices.Equal(paths, []string{"/_next/static/chunks/a.js", "/_next/static/chunks/blog/[slug]/p.js"}) {
		t.Errorf("paths = %q", paths)
	}
	if problems := strings.Join(summary.Problems, "\n"); summary.Without != 1 || len(summary.Problems) != 3 ||
		!strings.Contains(problems, "damaged.js") || !strings.Contains(problems, "remote.js") || !strings.Contains(problems, "/app/missing") {
		t.Errorf("summary = %+v", summary)
	}
	other := handoffBuild
	other.DeploymentID = "other"
	if _, _, err := ReadBrowserMapHandoff(bytes.NewReader(out.Bytes()), other); err == nil {
		t.Error("another deployment's maps were accepted")
	}
	if _, _, err := ReadBrowserMapHandoff(bytes.NewReader(out.Bytes()[:out.Len()/2]), handoffBuild); err == nil {
		t.Error("a cut handoff was accepted")
	}
}

// The builder VM ran the customer's build, so the reader trusts nothing.
func TestBrowserMapHandoffIsNotTrusted(t *testing.T) {
	type entry struct {
		name, digest, body string
		kind               byte
	}
	digest := strings.Repeat("b", 64)
	good := entry{name: "maps/a.js", digest: digest, body: handoffMap}
	many := make([]entry, api.IssueBrowserSourceMapsPerDeployment+1)
	for i := range many {
		many[i] = entry{name: fmt.Sprintf("maps/%d.js", i), digest: digest, body: handoffMap}
	}
	for name, tc := range map[string]struct {
		entries   []entry
		noSummary bool
		maps      int
		problems  int
		refused   bool
	}{
		"good":          {entries: []entry{good}, maps: 1},
		"no summary":    {entries: []entry{good}, noSummary: true, refused: true},
		"twice":         {entries: []entry{good, good}, maps: 1, problems: 1},
		"escaping path": {entries: []entry{{name: "maps/../a.js", digest: digest, body: handoffMap}, good}, maps: 1, problems: 1},
		"no digest":     {entries: []entry{{name: "maps/b.js", body: handoffMap}, good}, maps: 1, problems: 1},
		"not a map":     {entries: []entry{{name: "maps/b.js", digest: digest, body: "{}"}, good}, maps: 1, problems: 1},
		"link":          {entries: []entry{{name: "maps/b.js", digest: digest, kind: tar.TypeSymlink}}, refused: true},
		"oversized":     {entries: []entry{{name: "maps/b.js", digest: digest, body: strings.Repeat(" ", api.IssueBrowserSourceMapMaxBytes+1)}}, refused: true},
		"too many":      {entries: many, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			gz := gzip.NewWriter(&out)
			tw := tar.NewWriter(gz)
			if err := writeTarJSON(tw, browserMapBuildEntry, handoffBuild); err != nil {
				t.Fatal(err)
			}
			for _, e := range tc.entries {
				h := &tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(e.body)), Format: tar.FormatPAX}
				if e.kind != 0 {
					h.Typeflag, h.Linkname = e.kind, "/etc/passwd"
				}
				if e.digest != "" {
					h.PAXRecords = map[string]string{browserMapDigestRecord: e.digest}
				}
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(tw, e.body); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.noSummary {
				if err := writeTarJSON(tw, browserMapSummaryEntry, BrowserMapSummary{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			maps, summary, err := ReadBrowserMapHandoff(&out, handoffBuild)
			if (err != nil) != tc.refused || len(maps) != tc.maps || len(summary.Problems) != tc.problems {
				t.Fatalf("maps %d, summary %+v, err %v", len(maps), summary, err)
			}
		})
	}
}

func TestSourceMapBuildConfigBrowser(t *testing.T) {
	dir := func(d, p string) []api.IssueBrowserSourceMapDirectory {
		return []api.IssueBrowserSourceMapDirectory{{Directory: d, URLPrefix: p}}
	}
	for name, tc := range map[string]struct {
		in api.IssueSourceMapBuildConfig
		ok bool
	}{
		"browser only":   {api.IssueSourceMapBuildConfig{Version: 1, Browser: dir("/app/dist", "")}, true},
		"both":           {api.IssueSourceMapBuildConfig{Version: 1, Directory: "/app/dist", Browser: dir("/app/.next/static", "/_next/static")}, true},
		"neither":        {api.IssueSourceMapBuildConfig{Version: 1}, false},
		"outside /app":   {api.IssueSourceMapBuildConfig{Version: 1, Browser: dir("/etc", "")}, false},
		"bad server dir": {api.IssueSourceMapBuildConfig{Version: 1, Directory: "dist", Browser: dir("/app/dist", "")}, false},
		"bad prefix":     {api.IssueSourceMapBuildConfig{Version: 1, Browser: dir("/app/dist", "static")}, false},
		"query prefix":   {api.IssueSourceMapBuildConfig{Version: 1, Browser: dir("/app/dist", "/a?b")}, false},
		"too many":       {api.IssueSourceMapBuildConfig{Version: 1, Browser: slices.Repeat(dir("/app/dist", ""), api.IssueBrowserSourceMapDirectoriesMax+1)}, false},
	} {
		if err := ValidateSourceMapBuildConfig(tc.in); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
