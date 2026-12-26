package sitelearn

import (
	"net/url"
	"strings"
	"testing"
)

func TestDocumentText(t *testing.T) {
	at, _ := url.Parse("https://acme.example/shop/page")
	for name, tc := range map[string]struct{ html, want string }{
		"words":       {"<p>Two <b>bold</b>  words,\n<i>one</i>line</p>", "Two bold words, oneline"},
		"blocks":      {"<div>One</div><div>Two</div>Three<br>Four", "One\nTwo\nThree\nFour"},
		"list":        {"<ul><li><p>First</p></li><li>Second <a href=x>link</a></li></ul>", "- First\n- Second link"},
		"table":       {"<table><tr><th>Plan</th><th>Price</th></tr><tr><td>Pro</td><td><p>$20</p></td></tr></table>", "Plan | Price\nPro | $20"},
		"repeated":    {"<h3>Free</h3><h3>Free</h3><p>$0</p>", "## Free\n\n$0"},
		"heading":     {"<h2>Open <span>daily</span><a href=#d>#</a></h2><p>From 9</p>", "## Open daily\n\nFrom 9"},
		"not content": {"<script>x()</script><style>y</style><button>Buy</button><p hidden>secret</p><template>t</template><p>Text</p>", "Text"},
		"invisible":   {"<p>a\u200bb\u202ec\u00add</p>", "abcd"},
	} {
		doc, err := parseDocument(strings.NewReader(tc.html), at)
		if err != nil || doc.text != tc.want {
			t.Errorf("%s: %q, want %q (%v)", name, doc.text, tc.want, err)
		}
	}
	doc, _ := parseDocument(strings.NewReader(`<base href="/other/"><link rel=canonical href="x"><a href="y">y</a>`), at)
	if doc.canonical != "https://acme.example/other/x" || doc.links[0] != "https://acme.example/other/y" {
		t.Errorf("canonical %q, links %v", doc.canonical, doc.links)
	}
}

func TestReadableColor(t *testing.T) {
	for in, want := range map[string]string{"#000": "#000000", "#1F6FEB": "#1f6feb", "#fff": "", "#ffcc00": "", "red": "", "#12345": "", "#12345g": ""} {
		if got := readableColor(in); got != want {
			t.Errorf("%s = %q, want %q", in, got, want)
		}
	}
}

func TestRobots(t *testing.T) {
	everyone := parseRobots(strings.NewReader("User-agent: other\nDisallow: /\n\nUser-agent: a\nUser-agent: *\nDisallow: /shop # note\nAllow: /shop/open\nDisallow: /*.php$\nDisallow:\n"))
	for path, want := range map[string]bool{"/": true, "/shop/x": false, "/shop/open/1": true, "/a/b.php": false, "/a/b.php5": true} {
		if got := everyone.allows(path); got != want {
			t.Errorf("%s allowed = %v, want %v", path, got, want)
		}
	}
	ours := parseRobots(strings.NewReader("User-agent: *\nDisallow: /\nUser-agent: GregaleSiteReader\nDisallow: /x\n"))
	if !ours.allows("/y") || ours.allows("/x") {
		t.Error("the group that names this reader replaces the one for everybody")
	}
}
