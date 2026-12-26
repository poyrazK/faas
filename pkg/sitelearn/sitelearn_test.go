package sitelearn_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sitelearn"
)

const filler = "We make sturdy garden tools by hand, and we ship them to every country in Europe within three working days of your order."

func htmlPage(title, body string) string {
	return "<!doctype html><html><head><title>" + title + "</title></head><body><header><a href='/'>Acme logo</a></header>" +
		"<nav><a href='/pricing'>Pricing nav</a><a href='/faq/'>FAQ</a></nav><main>" + body + "</main><footer>Acme GmbH, Main Street 1</footer></body></html>"
}

// testSite serves pages by path; a value starting with "->" redirects, and
// one that is a number is an error status.
func testSite(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, ok := pages[req.URL.Path]
		var status int
		switch to, redirect := strings.CutPrefix(body, "->"); {
		case !ok:
			http.NotFound(w, req)
		case redirect:
			http.Redirect(w, req, to, http.StatusFound)
		case len(body) == 3:
			_, _ = fmt.Sscan(body, &status)
			w.WriteHeader(status)
		default:
			w.Header().Set("Content-Type", map[string]string{".txt": "text/plain", ".xml": "application/xml", ".bin": "application/octet-stream"}[filepath.Ext(req.URL.Path)])
			if filepath.Ext(req.URL.Path) == "" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			}
			_, _ = w.Write([]byte(strings.ReplaceAll(body, "SITE", "http://"+req.Host)))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func read(t *testing.T, address string, opts sitelearn.Options) *sitelearn.Site {
	t.Helper()
	site, err := sitelearn.Read(t.Context(), address, opts)
	if err != nil {
		t.Fatal(err)
	}
	return site
}

func paths(srv *httptest.Server, site *sitelearn.Site) []string {
	var out []string
	for _, p := range site.Pages {
		out = append(out, strings.TrimPrefix(p.URL, srv.URL))
	}
	return out
}

func TestReadFollowsLinksAndSitemap(t *testing.T) {
	srv := testSite(t, map[string]string{
		"/": `<html><head><title>Acme</title><meta property="og:site_name" content="Acme"><meta name="theme-color" content="#205"></head>
			<body><main>` + filler + `<a href="/pricing?utm=1#top">p</a><a href="https://elsewhere.example/x">x</a><a href="/file.pdf">pdf</a><a href="/data.bin">d</a><a href="mailto:a@b.c">m</a></main>
			<footer>Acme GmbH, Main Street 1</footer></body></html>`,
		"/pricing":     htmlPage("Pricing | Acme", "<h1>Plans</h1><p>Basic costs $10.</p><a href='/deep/er'>more</a><a href='/broken'>b</a><a href='/old'>o</a>"),
		"/deep/er":     htmlPage("Deeper", "<p>A page that only another page links to.</p>"),
		"/listed":      htmlPage("Listed", "<p>A page that only the sitemap lists.</p>"),
		"/a/b/post":    htmlPage("Post", "<p>One of many posts, listed first in the sitemap.</p>"),
		"/old":         "->/listed",
		"/broken":      "503",
		"/data.bin":    "binary",
		"/private/x":   htmlPage("Private", "<p>robots.txt asks programs not to read this.</p>"),
		"/hidden":      `<html><head><meta name="robots" content="noindex, follow"></head><body>This page asks not to be indexed.</body></html>`,
		"/robots.txt":  "User-agent: *\nDisallow: /private\nSitemap: SITE/index.xml\n",
		"/index.xml":   `<sitemapindex><sitemap><loc>SITE/pages.xml</loc></sitemap></sitemapindex>`,
		"/pages.xml":   `<urlset><url><loc>SITE/a/b/post</loc></url><url><loc>SITE/listed</loc></url><url><loc>SITE/private/x</loc></url><url><loc>SITE/hidden</loc></url></urlset>`,
		"/unreachable": htmlPage("Unreachable", "<p>Nothing links here.</p>"),
	})
	site := read(t, srv.URL, sitelearn.Options{})
	if got, want := paths(srv, site), []string{"/", "/pricing", "/listed", "/a/b/post", "/deep/er"}; !slices.Equal(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
	if site.Name != "Acme" || site.Color != "#220055" || site.More {
		t.Errorf("site = %q %q more=%v", site.Name, site.Color, site.More)
	}
	if !strings.Contains(site.Pages[0].Text, "Main Street 1") {
		t.Error("the first page lost its footer")
	}
	pricing := site.Pages[1]
	if pricing.Title != "Pricing" || !strings.HasPrefix(pricing.Text, "## Plans\n\nBasic costs $10.") {
		t.Errorf("pricing = %+v", pricing)
	}
	if strings.Contains(pricing.Text, "Main Street") || strings.Contains(pricing.Text, "Pricing nav") || strings.Contains(pricing.Text, "Acme logo") {
		t.Errorf("menus and footers are not the page's text: %q", pricing.Text)
	}
	if len(site.Failed) != 1 || site.Failed[0].URL != srv.URL+"/broken" || !strings.Contains(site.Failed[0].Reason, "503") {
		t.Errorf("failed = %+v", site.Failed)
	}
}

func TestReadStopsAtTheLimit(t *testing.T) {
	pages := map[string]string{}
	var links strings.Builder
	for i := range 20 {
		fmt.Fprintf(&links, "<a href='/p%d'>p</a>", i)
		pages[fmt.Sprintf("/p%d", i)] = htmlPage(fmt.Sprint("P", i), fmt.Sprintf("<p>This is what page number %d says.</p>", i))
	}
	pages["/"] = htmlPage("Home", "<p>"+filler+"</p>"+links.String())
	srv := testSite(t, pages)
	site := read(t, srv.URL, sitelearn.Options{MaxPages: 7})
	if len(site.Pages) != 7 || !site.More {
		t.Fatalf("pages = %d more = %v", len(site.Pages), site.More)
	}
	if got := paths(srv, site)[6]; got != "/p5" {
		t.Errorf("last page = %s: the order must not depend on timing", got)
	}
}

func TestReadSection(t *testing.T) {
	srv := testSite(t, map[string]string{
		"/docs":       "->/docs/",
		"/docs/":      htmlPage("Docs", "<p>"+filler+" "+filler+"</p><a href='start'>s</a><a href='/docsother'>o</a><a href='/blog'>b</a>"),
		"/docs/start": htmlPage("Start", "<p>How to start with the tools.</p>"),
		"/docsother":  htmlPage("Other", "<p>Not part of the docs section.</p>"),
		"/blog":       htmlPage("Blog", "<p>Not part of the docs section either.</p>"),
	})
	if got := paths(srv, read(t, srv.URL+"/docs", sitelearn.Options{})); !slices.Equal(got, []string{"/docs/", "/docs/start"}) {
		t.Fatalf("pages = %v", got)
	}
}

func TestReadRefuses(t *testing.T) {
	other := testSite(t, map[string]string{"/": htmlPage("Other", filler)})
	for name, tc := range map[string]struct {
		pages map[string]string
		want  string
	}{
		"no page":       {map[string]string{}, "there is no page there"},
		"blocked":       {map[string]string{"/": "403"}, "403"},
		"not html":      {map[string]string{"/": "->/x.bin", "/x.bin": "data"}, "not a web page"},
		"javascript":    {map[string]string{"/": "<html><body><div id=root></div><script>draw()</script></body></html>"}, "JavaScript"},
		"robots":        {map[string]string{"/": htmlPage("Home", filler), "/robots.txt": "User-agent: *\nDisallow: /"}, "robots.txt asks"},
		"robots broken": {map[string]string{"/": htmlPage("Home", filler), "/robots.txt": "500"}, "not clear which pages"},
		"other site":    {map[string]string{"/": "->" + strings.Replace(other.URL, "127.0.0.1", "localhost", 1)}, "use that address"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := sitelearn.Read(t.Context(), testSite(t, tc.pages).URL, sitelearn.Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	for _, address := range []string{"", "ftp://x.example", "https://user:pw@x.example", "http://"} {
		if _, err := sitelearn.Read(t.Context(), address, sitelearn.Options{}); err == nil {
			t.Errorf("%q was accepted", address)
		}
	}
}

func TestReadDropsWhatPagesRepeat(t *testing.T) {
	pages := map[string]string{"/": htmlPage("Home", "<p>Subscribe to our letter</p><p>"+filler+filler+"</p><a href='/a'>a</a><a href='/b'>b</a><a href='/c'>c</a><a href='/copy'>c</a>")}
	for _, name := range []string{"a", "b", "c"} {
		pages["/"+name] = htmlPage(name, "<p>Subscribe to our letter</p><p>What only page "+name+" says.</p>")
	}
	pages["/copy"] = pages["/a"]
	srv := testSite(t, pages)
	site := read(t, srv.URL, sitelearn.Options{})
	if len(site.Pages) != 4 {
		t.Fatalf("pages = %v", paths(srv, site))
	}
	if !strings.Contains(site.Pages[0].Text, "Subscribe") || site.Pages[1].Text != "What only page a says." {
		t.Errorf("home = %q, a = %q", site.Pages[0].Text, site.Pages[1].Text)
	}
}

func TestSaveKeepsWhatPeopleChanged(t *testing.T) {
	pages := map[string]string{"/": htmlPage("Home", "<p>"+filler+filler+"</p><a href='/a'>a</a><a href='/b'>b</a><a href='/c'>c</a><a href='/d'>d</a><a href='/e'>e</a>")}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		pages["/"+name] = htmlPage(name, "<p>The first text of page "+name+".</p>")
	}
	srv := testSite(t, pages)
	dir := filepath.Join(t.TempDir(), "knowledge", "site")
	refresh := func() sitelearn.Changes {
		t.Helper()
		_, known, err := sitelearn.Sources(dir)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := sitelearn.Save(dir, srv.URL, read(t, srv.URL, sitelearn.Options{Known: known[srv.URL]}))
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}
	if got := refresh(); !slices.Equal(got.Added, []string{"home.md", "a.md", "b.md", "c.md", "d.md", "e.md"}) {
		t.Fatalf("first run: %+v", got)
	}
	if got := refresh(); got.Unchanged != 6 || len(got.Added)+len(got.Updated)+len(got.Removed)+len(got.Kept) != 0 {
		t.Fatalf("nothing changed on the site: %+v", got)
	}

	file := func(name string) string { return filepath.Join(dir, name) }
	pages["/a"] = htmlPage("a", "<p>The second text of page a.</p>")
	pages["/b"] = htmlPage("b", "<p>The second text of page b.</p>")
	pages["/d"] = "500"
	delete(pages, "/c")
	if err := os.WriteFile(file("b.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file("e.md")); err != nil {
		t.Fatal(err)
	}
	got := refresh()
	if !slices.Equal(got.Updated, []string{"a.md"}) || !slices.Equal(got.Removed, []string{"c.md"}) || !slices.Equal(got.Kept, []string{"b.md", "e.md"}) {
		t.Fatalf("after changes: %+v", got)
	}
	if text, _ := os.ReadFile(file("b.md")); string(text) != "mine" {
		t.Errorf("b.md = %q", text)
	}
	if text, _ := os.ReadFile(file("a.md")); string(text) != "# a\n\nURL: "+srv.URL+"/a\n\nThe second text of page a.\n" {
		t.Errorf("a.md = %q", text)
	}
	if _, err := os.Stat(file("d.md")); err != nil {
		t.Error("a page that failed to load once lost its file")
	}
	if _, err := os.Stat(file("e.md")); err == nil {
		t.Error("a page deleted by hand came back")
	}
}

func TestSaveRefusesAForeignManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pages.json"), []byte(`{"pages":[{"file":"../../agent.md","url":"https://x.example/"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sitelearn.Save(dir, "https://x.example", &sitelearn.Site{Gone: []string{"https://x.example/"}}); err == nil {
		t.Fatal("a file outside the folder was accepted")
	}
}
