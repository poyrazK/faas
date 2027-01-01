package agentcontext

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestChunkTextCoversEveryLineOnce(t *testing.T) {
	long := strings.Repeat("é", api.AgentContextEmbedChunkBytes) // two bytes each, so two chunks of one line
	body := "# One\n" + strings.Repeat("words of the first part\n", 30) + "# Two\nshort\n" + strings.Repeat("filler line\n", 300) + long + "\nend\n"
	chunks := ChunkText([]byte(body))
	lines := strings.Split(body, "\n")
	seen, heading := map[int]bool{}, false
	for i, c := range chunks {
		if len(c.Text) > api.AgentContextEmbedChunkBytes+1 || c.Line > c.EndLine || !strings.Contains(c.Text, strings.TrimSpace(lines[c.Line-1])) && len(lines[c.Line-1]) < api.AgentContextEmbedChunkBytes {
			t.Fatalf("chunk %d is lines %d-%d with %d bytes", i, c.Line, c.EndLine, len(c.Text))
		}
		if strings.ToValidUTF8(c.Text, "") != c.Text {
			t.Fatalf("chunk %d cuts a character", i)
		}
		heading = heading || strings.HasPrefix(c.Text, "# Two\n")
		for l := c.Line; l <= c.EndLine; l++ {
			seen[l] = true
		}
	}
	for l, text := range lines {
		if text != "" && !seen[l+1] {
			t.Fatalf("line %d is in no chunk", l+1)
		}
	}
	if !heading {
		t.Fatal("a heading does not start a chunk")
	}
	if got := ChunkText([]byte(" \n\n")); len(got) != 0 {
		t.Fatalf("a blank file has chunks %v", got)
	}
}

func TestNearestAndMergeHits(t *testing.T) {
	vec := func(x, y float32) []byte { return Quantize([]float32{x, y}) }
	files := []FileVectors{
		{Path: "a.md", Dimensions: 2, Lines: []int32{1, 2, 3, 3}, Vectors: append(vec(1, 0), vec(0, 1)...)},
		{Path: "b.md", Dimensions: 2, Lines: []int32{1, 1}, Vectors: vec(-1, 0)},
		{Path: "old.md", Dimensions: 3, Lines: []int32{1, 1}, Vectors: Quantize([]float32{1, 0, 0})},
	}
	near := Nearest(vec(0.1, 0.9), files, 2)
	if len(near) != 2 || near[0].Path != "a.md" || near[0].Line != 3 || near[0].Similarity < 0.99 || near[1].Line != 1 {
		t.Fatalf("nearest %+v", near)
	}
	docs := []Doc{{Path: "a.md", Text: []byte("alpha\nbeta\nSend a parcel  back\n")}, {Path: "b.md", Text: []byte("alpha again\n")}}
	keyword, err := Search("alpha", docs, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := MergeHits(keyword, near, docs, 0)
	// a.md:1 is in both lists, a.md:3 only near, b.md:1 only a keyword hit.
	if len(got) != 3 || got[0].Path != "a.md" || got[0].Line != 1 || got[0].Matched != 1 || got[0].Similarity == 0 ||
		got[1].Line != 3 || got[1].Text != "Send a parcel back" || got[1].EndLine != 3 || got[2].Path != "b.md" {
		t.Fatalf("merged %+v", got)
	}
	if got := MergeHits(nil, near, docs, 1); len(got) != 1 || got[0].Line != 3 {
		t.Fatalf("limit: %+v", got)
	}
}
