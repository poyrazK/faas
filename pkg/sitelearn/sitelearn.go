// Package sitelearn reads the public pages of a website as text, so a hosted
// agent can answer from them (ADR-20261223163000 decision 8). It runs on the
// developer's machine and calls no model.
package sitelearn

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const (
	// DefaultMaxPages is how many pages Read takes unless told otherwise.
	DefaultMaxPages = 100
	// MaxPages bounds Options.MaxPages: the agent holds every page in memory.
	MaxPages = 1000

	userAgent      = "GregaleSiteReader/1.0 (+https://gregale.dev)"
	robotsName     = "gregalesitereader"
	maxPageBytes   = 2 << 20
	maxPageText    = 100_000
	pageTimeout    = 10 * time.Second
	defaultTimeout = 3 * time.Minute
	parallel       = 4
	maxRedirects   = 5
	// A site whose pages hold less text than this draws them with JavaScript.
	minSiteText = 200
	minPageText = 20
)

// Options changes how Read walks a site.
type Options struct {
	MaxPages int
	Timeout  time.Duration
	// Known pages from an earlier run are read right after the first page, so
	// the result says for each whether it is still there.
	Known []string
	// Progress is called with the number of pages read so far.
	Progress func(pages int)
	// Client is for tests; its CheckRedirect is replaced.
	Client *http.Client
}

// Page is one page's text.
type Page struct{ URL, Title, Text string }

// Failure is a page that could not be read this time.
type Failure struct{ URL, Reason string }

// Site is what Read found.
type Site struct {
	// URL is where the site answered, after redirects.
	URL string
	// Name and Color are what the first page says about itself; either may be
	// empty. Color is a #rrggbb that white text is readable on.
	Name, Color string
	Pages       []Page
	Failed      []Failure
	// Gone are addresses that hold no page of their own any more.
	Gone []string
	// More reports that the site has pages beyond the limits.
	More bool
}

type reader struct {
	client *http.Client
	site   *url.URL // scheme and host every page is on
	under  string   // path prefix every page is under
	robots robots
	seen   map[string]bool
	queue  []string
	texts  map[string]bool
	out    *Site
}

// Read walks the site from start and returns the text of its pages. A start
// address with a path limits it to that part of the site.
func Read(ctx context.Context, start string, opts Options) (*Site, error) {
	first, err := parseStart(start)
	if err != nil {
		return nil, err
	}
	limit := opts.MaxPages
	if limit <= 0 {
		limit = DefaultMaxPages
	}
	limit = min(limit, MaxPages)
	if opts.Progress == nil {
		opts.Progress = func(int) {}
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(opts.Timeout, defaultTimeout))
	defer cancel()

	r := &reader{client: &http.Client{}, seen: map[string]bool{}, texts: map[string]bool{}, out: &Site{}}
	if opts.Client != nil {
		*r.client = *opts.Client
	}
	home, err := r.open(ctx, first)
	if err != nil {
		return nil, err
	}
	for _, link := range slices.Concat(opts.Known, home.links, r.sitemapPages(ctx)) {
		r.enqueue(link)
	}
	opts.Progress(len(r.out.Pages))
	r.walk(ctx, limit, opts.Progress)
	if err := ctx.Err(); errors.Is(err, context.Canceled) {
		return nil, err
	}
	r.out.More = len(r.queue) > 0
	return r.finish()
}

func parseStart(start string) (*url.URL, error) {
	raw := strings.TrimSpace(start)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%q is not a site such as https://www.example.com", start)
	}
	u.Host, u.RawQuery, u.Fragment = strings.ToLower(u.Host), "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// open reads the first page and settles which site this is.
func (r *reader) open(ctx context.Context, first *url.URL) (*document, error) {
	r.setSite(first)
	res := r.fetch(ctx, first)
	if res.leftSite != "" {
		return nil, fmt.Errorf("%s sends visitors to %s; use that address", first, res.leftSite)
	}
	if res.err != nil {
		return nil, fmt.Errorf("read %s: %w", first, res.err)
	}
	if res.doc == nil {
		return nil, fmt.Errorf("read %s: %s", first, res.none)
	}
	// Later pages are held to where the site really is: https, or www.
	r.setSite(res.url)
	r.under = sectionOf(first.Path, res.url.Path)
	if err := r.readRobots(ctx); err != nil {
		return nil, err
	}
	if !r.robots.allows(res.url.EscapedPath()) {
		return nil, fmt.Errorf("%s/robots.txt asks programs not to read %s", r.out.URL, res.url.Path)
	}
	r.out.Name, r.out.Color = res.doc.siteName, res.doc.color
	// The footer often holds the address and opening hours. Every page repeats
	// it, so only the first page keeps it.
	if res.doc.footer != "" {
		res.doc.text = strings.TrimSpace(res.doc.text + "\n\n" + res.doc.footer)
	}
	address := res.url.String()
	r.seen[address], r.seen[r.normalize(first.String())] = true, true
	r.add(address, res.doc)
	return res.doc, nil
}

func (r *reader) setSite(u *url.URL) {
	r.site = &url.URL{Scheme: u.Scheme, Host: u.Host}
	r.out.URL = r.site.String()
}

// sectionOf is the part of the site a start address names. "/docs" that
// answers at "/docs/" is the same section.
func sectionOf(asked, answered string) string {
	if asked == "/" {
		return "/"
	}
	if path.Ext(answered) != "" {
		answered = path.Dir(answered)
	}
	return strings.TrimSuffix(answered, "/") + "/"
}

// normalize returns the address the reader knows a page by, or "" for one it
// does not read.
func (r *reader) normalize(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || !sameSite(u.Host, r.site.Host) {
		return ""
	}
	u.Scheme, u.Host, u.User = r.site.Scheme, r.site.Host, nil
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	if slices.Contains(notPages, strings.ToLower(path.Ext(u.Path))) || strings.HasPrefix(u.Path, "/cdn-cgi/") {
		return ""
	}
	return u.String()
}

// notPages are file types that never hold a page.
var notPages = []string{".pdf", ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".svg", ".ico", ".css", ".js", ".mjs", ".json",
	".xml", ".txt", ".zip", ".gz", ".tar", ".dmg", ".exe", ".pkg", ".mp3", ".mp4", ".webm", ".mov", ".woff", ".woff2", ".ttf",
	".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".csv", ".ics", ".rss", ".atom"}

// sameSite treats www.example.com and example.com as one site.
func sameSite(a, b string) bool {
	bare := func(host string) string { return strings.TrimPrefix(strings.ToLower(host), "www.") }
	return bare(a) == bare(b)
}

func (r *reader) enqueue(link string) {
	address := r.normalize(link)
	if address == "" || r.seen[address] {
		return
	}
	u, _ := url.Parse(address)
	if !strings.HasPrefix(u.Path+"/", r.under) {
		return
	}
	r.seen[address] = true
	if !r.robots.allows(u.EscapedPath()) {
		r.out.Gone = append(r.out.Gone, address)
		return
	}
	r.queue = append(r.queue, address)
}

// walk reads the queue a few pages at a time and takes each group's results in
// order, so the same site gives the same pages.
func (r *reader) walk(ctx context.Context, limit int, progress func(int)) {
	for len(r.queue) > 0 && len(r.out.Pages) < limit && ctx.Err() == nil {
		n := min(parallel, len(r.queue), limit-len(r.out.Pages))
		group := r.queue[:n]
		r.queue = slices.Clone(r.queue[n:])
		results := make([]result, n)
		var wg sync.WaitGroup
		for i, address := range group {
			wg.Go(func() {
				u, _ := url.Parse(address)
				results[i] = r.fetch(ctx, u)
			})
		}
		wg.Wait()
		for i, res := range results {
			r.take(group[i], res)
		}
		progress(len(r.out.Pages))
	}
}

// take files one result: a page, a page that failed, or an address without a
// page of its own.
func (r *reader) take(address string, res result) {
	if res.err != nil {
		r.out.Failed = append(r.out.Failed, Failure{address, res.err.Error()})
		return
	}
	if res.doc == nil {
		r.out.Gone = append(r.out.Gone, address)
		return
	}
	for _, link := range res.doc.links {
		r.enqueue(link)
	}
	own := r.normalize(res.url.String())
	// Some sites name their home page as every page's canonical address.
	if canonical := r.normalize(res.doc.canonical); canonical != "" && canonical != r.out.URL+"/" {
		own = canonical
	}
	if own != address {
		if u, err := url.Parse(own); err != nil || r.seen[own] || !r.robots.allows(u.EscapedPath()) {
			r.out.Gone = append(r.out.Gone, address)
			return
		}
		r.seen[own] = true
		r.out.Gone = append(r.out.Gone, address)
	}
	if res.doc.noindex || !r.add(own, res.doc) {
		r.out.Gone = append(r.out.Gone, own)
	}
}

// add keeps a page unless it is empty or repeats another one.
func (r *reader) add(address string, doc *document) bool {
	if utf8.RuneCountInString(doc.text) < minPageText || r.texts[doc.text] {
		return false
	}
	r.texts[doc.text] = true
	r.out.Pages = append(r.out.Pages, Page{URL: address, Title: doc.title, Text: doc.text})
	return true
}

func (r *reader) finish() (*Site, error) {
	dropRepeatedLines(r.out.Pages)
	total := 0
	pages := r.out.Pages[:0]
	for i, page := range r.out.Pages {
		if n := utf8.RuneCountInString(page.Text); n >= minPageText {
			total += n
		} else if i > 0 {
			r.out.Gone = append(r.out.Gone, page.URL)
			continue
		}
		page.Title = trimSiteName(page.Title, r.out.Name)
		if page.Title == "" {
			page.Title = page.URL
		}
		page.Text = cutText(page.Text, maxPageText)
		pages = append(pages, page)
	}
	r.out.Pages = pages
	if total < minSiteText {
		return nil, fmt.Errorf("%s has almost no text in its HTML; its pages are probably drawn with JavaScript, which this does not run", r.out.URL)
	}
	return r.out, nil
}

// dropRepeatedLines removes what most pages share, such as a banner or a
// newsletter form. The first page keeps it.
func dropRepeatedLines(pages []Page) {
	if len(pages) < 4 {
		return
	}
	on := map[string]int{}
	for _, page := range pages {
		lines := strings.Split(page.Text, "\n")
		slices.Sort(lines)
		for _, line := range slices.Compact(lines) {
			on[line]++
		}
	}
	for i := range pages[1:] {
		page := &pages[i+1]
		var kept []string
		for _, line := range strings.Split(page.Text, "\n") {
			if line == "" || on[line]*2 <= len(pages) {
				kept = append(kept, line)
			}
		}
		page.Text = tidyLines(strings.Join(kept, "\n"))
	}
}

// trimSiteName turns "Pricing | Acme" into "Pricing".
func trimSiteName(title, site string) string {
	if site == "" {
		return title
	}
	for _, sep := range []string{" | ", " - ", " – ", " — ", " · ", " • ", " :: ", ": "} {
		if rest, ok := strings.CutSuffix(title, sep+site); ok && rest != "" {
			return rest
		}
		if rest, ok := strings.CutPrefix(title, site+sep); ok && rest != "" {
			return rest
		}
	}
	return title
}

func cutText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return strings.TrimSpace(text[:limit])
}

// result is one fetch: a document, or none with why there is no page there,
// or an error for one that may work another time.
type result struct {
	url      *url.URL
	doc      *document
	none     string
	leftSite string
	err      error
}

var errLeftSite = errors.New("redirects to another site")

func (r *reader) fetch(ctx context.Context, u *url.URL) result {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	resp, err := r.get(ctx, u.String(), "text/html,application/xhtml+xml")
	if errors.Is(err, errLeftSite) {
		var at *url.Error
		if errors.As(err, &at) {
			return result{none: errLeftSite.Error(), leftSite: at.URL}
		}
	}
	if err != nil {
		return result{err: plainError(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return result{none: "there is no page there"}
	case resp.StatusCode != http.StatusOK:
		return result{err: fmt.Errorf("the site answered %s", resp.Status)}
	}
	contentType := resp.Header.Get("Content-Type")
	if kind, _, _ := mime.ParseMediaType(contentType); kind != "text/html" && kind != "application/xhtml+xml" {
		return result{none: "it is not a web page"}
	}
	body, err := charset.NewReader(io.LimitReader(resp.Body, maxPageBytes), contentType)
	if err != nil {
		return result{none: "it is empty"}
	}
	final := *resp.Request.URL
	final.RawQuery, final.Fragment = "", ""
	doc, err := parseDocument(body, &final)
	if err != nil {
		return result{err: plainError(err)}
	}
	doc.noindex = doc.noindex || forbidsIndex(resp.Header.Get("X-Robots-Tag"))
	return result{url: &final, doc: doc}
}

func (r *reader) get(ctx context.Context, address, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	client := *r.client
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !sameSite(next.URL.Host, r.site.Host) {
			return errLeftSite
		}
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		return nil
	}
	return client.Do(req)
}

// plainError drops the "Get <url>:" in front, as every caller names the page.
func plainError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("it took too long to answer")
	}
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		return wrapped.Err
	}
	return err
}
