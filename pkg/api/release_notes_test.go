package api

import (
	"strings"
	"testing"
)

// adr: 20261225190000
func TestReleaseNotesMarkdownKeepsCommitTextInert(t *testing.T) {
	notes := ReleaseNotes{App: "shop", CommitsKnown: true, TotalCommits: 9,
		Commits: []ReleaseNotesCommit{
			{SHA: "abcdef1234", Subject: "Ping @ada <script> [x](http://evil)", URL: "https://github.com/a/b/commit/abcdef1234", Author: "zoe"},
			{SHA: "bbcdef1234", Subject: "Add cards (#7)", URL: "u", PullRequest: 7}},
		PullRequests: []ReleaseNotesPullRequest{{Number: 7, Title: "Add cards", URL: "https://github.com/a/b/pull/7"}},
		Summary:      &ReleaseNotesSummary{State: ReleaseNotesSummaryReady, Text: "Gift cards."},
		Changes:      ReleaseDiff{To: ReleaseDiffSide{Revision: 42}, Summary: "new code"}}
	got := notes.Markdown()
	for _, want := range []string{"## shop v42\n", "Gift cards.", "written by AI", "- Add cards ([#7](https://github.com/a/b/pull/7))",
		"@\u200bada &lt;script&gt; \\[x\\](http:\u200b//evil) ([abcdef1]", "by zoe", "7 older commits"} {
		if !strings.Contains(got, want) {
			t.Errorf("markdown lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "bbcdef1") {
		t.Error("a commit its pull request covers is listed twice")
	}
}

// GitHub links bare addresses and issue numbers by itself and decodes
// entities before it looks for mentions.
//
// adr: 20261225190000
func TestReleaseNotesTextCreatesNoLinkOrMention(t *testing.T) {
	for in, want := range map[string]string{
		"see https://evil.test/x":  "see https:\u200b//evil.test/x",
		"see WWW.evil.test":        "see www\u200b.evil.test",
		"fixes acme/other#12":      "fixes acme/other#\u200b12",
		"fixes GH-12":              "fixes GH\u200b-12",
		"&#64;octocat":             "&amp;#\u200b64;octocat",
		"~~gone~~":                 "\\~\\~gone\\~\\~",
		"# heading":                "#\u200b heading",
		"- nested":                 "\u200b- nested",
		"2. nested":                "\u200b2. nested",
		"2 new cards, 1.5x faster": "2 new cards, 1.5x faster",
	} {
		if got := markdownText(in); got != want {
			t.Errorf("markdownText(%q) = %q, want %q", in, got, want)
		}
	}
}
