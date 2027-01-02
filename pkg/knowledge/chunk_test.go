package knowledge_test

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/knowledge"
)

func TestMarkdownChunksKeepHeadingPathAndLines(t *testing.T) {
	doc := "\ufeffIntro line\r\n\r\n# Refunds\r\n\r\nAsk within 30 days.\r\n\r\n## Cards ##\r\nFive days.\r\nReally.\r\n\r\n# Returns\r\n```sh\r\n# not a heading\r\n\r\nrun\r\n```\r\n"
	chunks, err := knowledge.Split([]byte(doc), knowledge.Markdown)
	if err != nil {
		t.Fatal(err)
	}
	want := []knowledge.Chunk{
		{Content: "Intro line", Locator: knowledge.Lines{Start: 1, End: 1}},
		{Content: "Ask within 30 days.", Heading: "Refunds", Locator: knowledge.Lines{Start: 5, End: 5}},
		{Content: "Five days.\nReally.", Heading: "Refunds > Cards", Locator: knowledge.Lines{Start: 8, End: 9}},
		{Content: "```sh\n# not a heading\n\nrun\n```", Heading: "Returns", Locator: knowledge.Lines{Start: 12, End: 16}},
	}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks: %+v", len(chunks), chunks)
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Errorf("chunk %d\n got %+v\nwant %+v", i, chunks[i], want[i])
		}
	}
}

func TestPlainTextHasNoHeadings(t *testing.T) {
	chunks, err := knowledge.Split([]byte("# a comment\n\ntext\n"), knowledge.Text)
	if err != nil || len(chunks) != 1 || chunks[0].Heading != "" || chunks[0].Content != "# a comment\n\ntext" {
		t.Fatalf("%+v %v", chunks, err)
	}
}

// Nothing of the document may be lost and no chunk may pass the bound the
// migration checks, whatever the shape of the text.
func TestSplitKeepsEveryWordWithinTheLimit(t *testing.T) {
	word := "wörter "
	for name, doc := range map[string]string{
		"one line":        strings.Repeat(word, 5000),
		"no spaces":       strings.Repeat("ü", 3*api.KnowledgeChunkMaxBytes+1),
		"japanese":        "# 返金\n" + strings.Repeat("返金は五日かかります。", 1000),
		"many lines":      strings.Repeat(strings.Repeat(word, 10)+"\n", 800),
		"paragraphs":      strings.Repeat(strings.Repeat(word, 60)+"\n\n", 50),
		"long code fence": "```\n" + strings.Repeat("x y\n\n", 5000) + "```",
	} {
		chunks, err := knowledge.Split([]byte(doc), knowledge.Markdown)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got strings.Builder
		last := 0
		for _, c := range chunks {
			if n := len(c.Heading) + 2 + len(c.Content); c.Content == "" || n > api.KnowledgeChunkMaxBytes || !utf8.ValidString(c.Content) {
				t.Fatalf("%s: chunk of %d bytes", name, n)
			}
			if c.Locator.Start < last || c.Locator.End < c.Locator.Start {
				t.Fatalf("%s: lines out of order: %+v after %d", name, c.Locator, last)
			}
			last = c.Locator.End
			got.WriteString(c.Content + "\n")
		}
		squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if squash(got.String()) != squash(strings.TrimPrefix(doc, "# 返金\n")) {
			t.Fatalf("%s: text changed", name)
		}
	}
}

func TestSplitRefusesWhatItCannotIndex(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		want error
	}{
		"binary":   {"a\x00b", knowledge.ErrNotText},
		"latin-1":  {"caf\xe9", knowledge.ErrNotText},
		"blank":    {" \n\t\n\u00a0\n\ufeff\n", knowledge.ErrEmpty},
		"headings": {"# Only\n## Headings\n", knowledge.ErrEmpty},
		"huge":     {strings.Repeat("# h\nx\n", api.KnowledgeChunksMax+1), knowledge.ErrTooLarge},
	} {
		if _, err := knowledge.Split([]byte(c.doc), knowledge.Markdown); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}
