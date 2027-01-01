package sitelearn

import (
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// document is what one HTML page says.
type document struct {
	title, siteName, color, canonical string
	noindex                           bool
	text, footer                      string
	links                             []string
}

func parseDocument(body io.Reader, address *url.URL) (*document, error) {
	root, err := html.Parse(body)
	if err != nil {
		return nil, err
	}
	doc := &document{}
	base := address
	var main, article, footer *html.Node
	articles := 0
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.DataAtom {
		case atom.Title:
			if doc.title == "" && n.Namespace == "" {
				doc.title = oneLine(textOf(n))
			}
		case atom.Base:
			if u, err := address.Parse(attr(n, "href")); err == nil && attr(n, "href") != "" {
				base = u
			}
		case atom.Meta:
			doc.readMeta(n)
		case atom.Link:
			if u, err := base.Parse(attr(n, "href")); err == nil && strings.EqualFold(attr(n, "rel"), "canonical") && attr(n, "href") != "" {
				doc.canonical = u.String()
			}
		case atom.A:
			if u, err := base.Parse(strings.TrimSpace(attr(n, "href"))); err == nil && attr(n, "href") != "" {
				doc.links = append(doc.links, u.String())
			}
		case atom.Main:
			if main == nil {
				main = n
			}
		case atom.Article:
			article = n
			articles++
		case atom.Footer:
			footer = n // the last one is the page's
		}
	}
	content := root
	switch {
	case main != nil && len(renderText(main)) >= minPageText:
		content = main
	case articles == 1 && len(renderText(article)) >= minSiteText:
		content = article
	}
	doc.text = renderText(content)
	if footer != nil {
		doc.footer = renderText(footer)
	}
	return doc, nil
}

func (d *document) readMeta(n *html.Node) {
	name, content := strings.ToLower(attr(n, "name")), oneLine(attr(n, "content"))
	switch {
	case content == "":
	case strings.EqualFold(attr(n, "property"), "og:site_name"):
		d.siteName = content
	case name == "application-name" && d.siteName == "":
		d.siteName = content
	case name == "theme-color" && d.color == "":
		d.color = readableColor(content)
	case name == "robots" || name == robotsName:
		d.noindex = d.noindex || forbidsIndex(content)
	}
}

func forbidsIndex(rules string) bool {
	for rule := range strings.SplitSeq(strings.ToLower(rules), ",") {
		if rule = strings.TrimSpace(rule); rule == "noindex" || rule == "none" {
			return true
		}
	}
	return false
}

// readableColor returns a hex color as #rrggbb when white text is readable on
// it (WCAG contrast 4.5), and "" otherwise.
func readableColor(value string) string {
	hex, ok := strings.CutPrefix(strings.ToLower(value), "#")
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	rgb, err := strconv.ParseUint(hex, 16, 32)
	if !ok || len(hex) != 6 || err != nil {
		return ""
	}
	channel := func(shift int) float64 {
		c := float64(rgb>>shift&0xff) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	luminance := 0.2126*channel(16) + 0.7152*channel(8) + 0.0722*channel(0)
	if 1.05/(luminance+0.05) < 4.5 {
		return ""
	}
	return "#" + hex
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var b strings.Builder
	for c := range n.Descendants() {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(printable(s)), " ") }

// printable drops characters that show nothing, which can hide text from the
// person who reads the file.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsSpace(r) {
			return r
		}
		// The zero width joiners are part of some scripts and emoji.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d' || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s)
}

// skipped elements hold no text of the page's own.
var skipped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true, atom.Head: true,
	atom.Nav: true, atom.Footer: true, atom.Aside: true, atom.Button: true, atom.Select: true, atom.Textarea: true,
	atom.Iframe: true, atom.Object: true, atom.Canvas: true, atom.Audio: true, atom.Video: true, atom.Dialog: true,
}

var inline = map[atom.Atom]bool{
	atom.A: true, atom.Abbr: true, atom.B: true, atom.Bdi: true, atom.Bdo: true, atom.Cite: true, atom.Code: true, atom.Data: true,
	atom.Del: true, atom.Dfn: true, atom.Em: true, atom.Font: true, atom.I: true, atom.Img: true, atom.Input: true, atom.Ins: true,
	atom.Kbd: true, atom.Label: true, atom.Mark: true, atom.Q: true, atom.S: true, atom.Samp: true, atom.Small: true, atom.Span: true,
	atom.Strong: true, atom.Sub: true, atom.Sup: true, atom.Time: true, atom.U: true, atom.Var: true, atom.Wbr: true, atom.Picture: true,
}

// renderText turns the content below n into plain lines: headings as "## ",
// list items as "- ", table cells between " | ".
func renderText(n *html.Node) string {
	w := &textWriter{}
	w.children(n)
	return tidyLines(w.b.String())
}

type textWriter struct {
	b   strings.Builder
	pre bool
}

func (w *textWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}

func (w *textWriter) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		if w.pre {
			w.b.WriteString(printable(n.Data))
			return
		}
		// A space, not nothing: words of neighbouring elements stay apart
		// only where the page had space between them.
		w.b.WriteString(strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return ' '
			}
			return r
		}, printable(n.Data)))
	case html.ElementNode:
		w.element(n)
	case html.DocumentNode:
		w.children(n)
	}
}

func (w *textWriter) element(n *html.Node) {
	if skipped[n.DataAtom] || n.Data == "svg" || hasAttr(n, "hidden") {
		return
	}
	switch n.DataAtom {
	case atom.Br:
		w.b.WriteString("\n")
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		inner := &textWriter{}
		inner.children(n)
		// Documentation sites end each heading with a link sign.
		if text := strings.TrimRight(oneLine(inner.b.String()), "#¶ "); text != "" {
			w.b.WriteString("\n\n## " + text + "\n\n")
		}
	case atom.Li:
		w.b.WriteString("\n- ")
		w.children(n)
		w.b.WriteString("\n")
	case atom.Td, atom.Th:
		inner := &textWriter{}
		inner.children(n)
		w.b.WriteString(oneLine(inner.b.String()) + " | ")
	case atom.Tr:
		w.b.WriteString("\n")
		w.children(n)
		w.b.WriteString("\n")
	case atom.Pre:
		w.b.WriteString("\n\n")
		was := w.pre
		w.pre = true
		w.children(n)
		w.pre = was
		w.b.WriteString("\n\n")
	case atom.Header:
		// The site's header is on every page; a section's own holds its title.
		if within(n, atom.Main, atom.Article, atom.Section) {
			w.children(n)
		}
	default:
		if inline[n.DataAtom] {
			w.children(n)
			return
		}
		w.b.WriteString("\n")
		w.children(n)
		w.b.WriteString("\n")
	}
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func within(n *html.Node, tags ...atom.Atom) bool {
	for p := range n.Ancestors() {
		for _, tag := range tags {
			if p.DataAtom == tag {
				return true
			}
		}
	}
	return false
}

// tidyLines trims every line, drops empty and repeated ones, and sets
// headings apart. Layouts repeat a line for phones and for desktops.
func tidyLines(s string) string {
	var out []string
	last := ""
	bullet := false
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSuffix(strings.Join(strings.Fields(line), " "), " |")
		heading := strings.HasPrefix(line, "## ")
		switch {
		case line == "-":
			// The item's text starts on a later line.
			bullet = true
			continue
		case line == "" || line == "|":
			continue
		case bullet && !heading && !strings.HasPrefix(line, "- "):
			line = "- " + line
		}
		bullet = false
		if line == last {
			continue
		}
		last = line
		if heading && len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
		out = append(out, line)
		if heading {
			out = append(out, "")
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
