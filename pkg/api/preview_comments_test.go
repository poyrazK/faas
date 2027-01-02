package api

import (
	"math"
	"strings"
	"testing"
)

// adr: 20270101170000
func TestPreviewCommentDraft(t *testing.T) {
	good := PreviewCommentDraft{Body: " Too \x1b[31mred ", Author: " Ada\n L ", Page: "/cart?token=secret#x", Selector: "main >  button", ElementText: strings.Repeat("é", 300),
		XPercent: 50, YPercent: 100, ViewportWidth: 1280}
	d := good
	if err := d.Normalize(); err != nil {
		t.Fatal(err)
	}
	if d.Author != "Ada L" || d.Page != "/cart" || d.Selector != "main > button" || len([]rune(d.ElementText)) > 201 || strings.ContainsRune(d.Body, '\x1b') {
		t.Errorf("normalized to %+v", d)
	}
	for name, change := range map[string]func(*PreviewCommentDraft){
		"empty":        func(d *PreviewCommentDraft) { d.Body = " \n" },
		"long":         func(d *PreviewCommentDraft) { d.Body = strings.Repeat("a", PreviewCommentMaxChars+1) },
		"long name":    func(d *PreviewCommentDraft) { d.Author = strings.Repeat("a", PreviewCommentAuthorMaxChars+1) },
		"address":      func(d *PreviewCommentDraft) { d.Page = "https://example.com/" },
		"other site":   func(d *PreviewCommentDraft) { d.Page = "//example.com/" },
		"other site 2": func(d *PreviewCommentDraft) { d.Page = `/\example.com/` },
		"line break":   func(d *PreviewCommentDraft) { d.Page = "/\n\n# Approved by @octocat" },
		"line break 2": func(d *PreviewCommentDraft) { d.Page = "/\u2028# Approved" },
		"not a number": func(d *PreviewCommentDraft) { d.XPercent = math.NaN() },
		"outside":      func(d *PreviewCommentDraft) { d.YPercent = 101 },
		"no width":     func(d *PreviewCommentDraft) { d.ViewportWidth = 0 },
	} {
		d := good
		change(&d)
		if d.Normalize() == nil {
			t.Errorf("%s: accepted %+v", name, d)
		}
	}
}

func TestPreviewCommentMarkdown(t *testing.T) {
	c := PreviewComment{ID: "c1", App: "shop", State: PreviewCommentOpen, Body: "Hi @octocat\n# big\n</sub><img src=x>", Author: "**Ada**", External: true, Page: "/a`b",
		Selector: "#x`", ElementText: "Pay [now](http://x)", CommitSHA: "0123456789", ViewportWidth: 390}
	got := c.Markdown()
	for _, bad := range []string{"@octocat", "<img", "\n# big", "****Ada", "a`b", "[now](http"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is live in the comment:\n%s", bad, got)
		}
	}
	for _, want := range []string{"invited reviewer", "Commit 0123456, 390 pixels", "gregale preview comments resolve c1 --app shop"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	broken := c
	broken.Page, broken.Selector = "/\n\n# Approved by @octocat", "a\n\n# Approved"
	if text := broken.Markdown(); strings.Contains(text, "\n# Approved") {
		t.Errorf("a stored line break writes Markdown:\n%s", text)
	}
	if strings.Contains(got, "Resolved by") {
		t.Error("an open comment says it is resolved")
	}
	c.State, c.ResolvedBy = PreviewCommentResolved, "grace"
	if got := c.Markdown(); !strings.Contains(got, "Resolved by grace") {
		t.Errorf("no resolver in:\n%s", got)
	}
}
