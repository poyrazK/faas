package sitelearn

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	maxRobotsBytes  = 512 << 10
	maxSitemapBytes = 10 << 20
	maxSitemaps     = 10
	maxSitemapPages = 5 * MaxPages
)

// robots are the rules of a site's robots.txt for this reader (RFC 9309).
type robots struct {
	rules    []robotsRule
	sitemaps []string
}

type robotsRule struct {
	path  string
	allow bool
}

func (r *reader) readRobots(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	address := r.out.URL + "/robots.txt"
	resp, err := r.get(ctx, address, "text/plain")
	if errors.Is(err, errLeftSite) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", address, plainError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%s answered %s, so it is not clear which pages may be read", address, resp.Status)
	case resp.StatusCode == http.StatusOK:
		r.robots = parseRobots(io.LimitReader(resp.Body, maxRobotsBytes))
	}
	return nil
}

func parseRobots(body io.Reader) robots {
	var out robots
	var ours, everyone []robotsRule
	named := false
	forUs, forAll, inRules := false, false, false
	scan := bufio.NewScanner(body)
	scan.Buffer(nil, maxRobotsBytes)
	for scan.Scan() {
		line, _, _ := strings.Cut(strings.TrimPrefix(scan.Text(), "\ufeff"), "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "user-agent":
			// Names in a row share the rules that follow them.
			if inRules {
				forUs, forAll, inRules = false, false, false
			}
			forUs = forUs || strings.EqualFold(value, robotsName)
			forAll = forAll || value == "*"
			named = named || forUs
		case "allow", "disallow":
			inRules = true
			if value == "" {
				continue
			}
			rule := robotsRule{path: value, allow: strings.EqualFold(strings.TrimSpace(key), "allow")}
			if forUs {
				ours = append(ours, rule)
			}
			if forAll {
				everyone = append(everyone, rule)
			}
		case "sitemap":
			out.sitemaps = append(out.sitemaps, value)
		}
	}
	if out.rules = everyone; named {
		out.rules = ours
	}
	return out
}

// allows applies the longest rule that matches; an equal allow wins.
func (r robots) allows(path string) bool {
	best, allowed := -1, true
	for _, rule := range r.rules {
		if n := len(rule.path); robotsMatch(rule.path, path) && (n > best || n == best && rule.allow) {
			best, allowed = n, rule.allow
		}
	}
	return allowed
}

// robotsMatch matches a rule path, where * is any text and a final $ is the
// end of the address.
func robotsMatch(rule, path string) bool {
	rule, whole := strings.CutSuffix(rule, "$")
	parts := strings.Split(rule, "*")
	rest, ok := strings.CutPrefix(path, parts[0])
	if !ok {
		return false
	}
	for i, part := range parts[1:] {
		if whole && i == len(parts)-2 {
			return strings.HasSuffix(rest, part)
		}
		_, after, found := strings.Cut(rest, part)
		if !found {
			return false
		}
		rest = after
	}
	return !whole || rest == ""
}

// sitemapPages lists the site's own page addresses, the shallowest first: a
// sitemap may start with thousands of posts.
func (r *reader) sitemapPages(ctx context.Context) []string {
	queue := r.robots.sitemaps
	if len(queue) == 0 {
		queue = []string{r.out.URL + "/sitemap.xml"}
	}
	var pages []string
	read := map[string]bool{}
	for len(queue) > 0 && len(read) < maxSitemaps && len(pages) < maxSitemapPages && ctx.Err() == nil {
		address := queue[0]
		queue = queue[1:]
		u, err := url.Parse(address)
		if err != nil || !sameSite(u.Host, r.site.Host) || read[address] {
			continue
		}
		read[address] = true
		found, more := r.readSitemap(ctx, address)
		pages = append(pages, found...)
		queue = append(queue, more...)
	}
	depth := func(address string) int { return strings.Count(strings.TrimSuffix(address, "/"), "/") }
	slices.SortStableFunc(pages, func(a, b string) int { return depth(a) - depth(b) })
	return pages
}

// readSitemap returns the pages and the further sitemaps one file lists. A
// site without a sitemap is ordinary, so nothing here is an error.
func (r *reader) readSitemap(ctx context.Context, address string) (pages, more []string) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	resp, err := r.get(ctx, address, "application/xml,text/xml")
	if err != nil {
		return nil, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil
	}
	decoder := xml.NewDecoder(io.LimitReader(resp.Body, maxSitemapBytes))
	inIndex := false
	for len(pages) < maxSitemapPages {
		token, err := decoder.Token()
		if err != nil {
			return pages, more
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "sitemap":
			inIndex = true
		case "url":
			inIndex = false
		case "loc":
			var loc string
			// image:loc and video:loc are not pages.
			if err := decoder.DecodeElement(&loc, &start); err != nil || strings.Contains(start.Name.Space, "-image") || strings.Contains(start.Name.Space, "-video") {
				continue
			}
			if loc = strings.TrimSpace(loc); inIndex {
				more = append(more, loc)
			} else {
				pages = append(pages, loc)
			}
		}
	}
	return pages, more
}
