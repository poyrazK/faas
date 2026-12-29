package agentcontext

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Search by meaning (ADR-20261218233807 amendment 13). A file is split into
// chunks and each is embedded; a query's nearest chunks are merged with the
// keyword search's lines.

// Chunk is a run of a file's lines, embedded as one text. Lines count from 1.
type Chunk struct {
	Line, EndLine int
	Text          string
}

// ChunkText splits a file into chunks of about api.AgentContextEmbedChunkBytes,
// starting a new one at a Markdown heading. Blank chunks are left out.
func ChunkText(data []byte) []Chunk {
	var out []Chunk
	var b strings.Builder
	first := 1
	flush := func(last int) {
		if strings.TrimSpace(b.String()) != "" {
			out = append(out, Chunk{Line: first, EndLine: last, Text: b.String()})
		}
		b.Reset()
		first = last + 1
	}
	const size = api.AgentContextEmbedChunkBytes
	for i, line := range strings.Split(string(data), "\n") {
		n := i + 1
		if b.Len() > 0 && (b.Len()+len(line) > size || strings.HasPrefix(line, "#") && b.Len() > size/4) {
			flush(n - 1)
		}
		for len(line) > size { // A line longer than a chunk is many of them.
			cut := size
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			b.WriteString(line[:cut])
			flush(n)
			first, line = n, line[cut:]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	flush(strings.Count(string(data), "\n") + 1)
	return out
}

// Quantize keeps a vector's direction in one signed byte per dimension: a
// quarter of the size, and no change that ranking notices.
func Quantize(vector []float32) []byte {
	var most float64
	for _, v := range vector {
		most = max(most, math.Abs(float64(v)))
	}
	out := make([]byte, len(vector))
	if most == 0 {
		return out
	}
	for i, v := range vector {
		out[i] = byte(int8(math.Round(float64(v) / most * 127))) //nolint:gosec // within -127..127.
	}
	return out
}

// similarity is the cosine of two quantized vectors of one length.
func similarity(a, b []byte) float64 {
	var dot, aa, bb int64
	for i := range a {
		x, y := int64(int8(a[i])), int64(int8(b[i])) //nolint:gosec // reads the signed byte Quantize wrote.
		dot, aa, bb = dot+x*y, aa+x*x, bb+y*y
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return float64(dot) / math.Sqrt(float64(aa)*float64(bb))
}

// FileVectors are a file's embedded chunks: Lines holds each chunk's first
// and last line, Vectors the quantized vectors one after another.
type FileVectors struct {
	Path       string
	Dimensions int
	Lines      []int32
	Vectors    []byte
}

// SemanticHit is a chunk near a query.
type SemanticHit struct {
	Path          string
	Line, EndLine int
	Similarity    float64
}

// Nearest returns the limit chunks nearest to query, best first. Vectors of
// another length came from another model version and are left out.
func Nearest(query []byte, files []FileVectors, limit int) []SemanticHit {
	var hits []SemanticHit
	for _, f := range files {
		if f.Dimensions != len(query) || f.Dimensions == 0 || len(f.Vectors) != len(f.Lines)/2*f.Dimensions {
			continue
		}
		for i := range len(f.Lines) / 2 {
			hits = append(hits, SemanticHit{Path: f.Path, Line: int(f.Lines[2*i]), EndLine: int(f.Lines[2*i+1]),
				Similarity: similarity(query, f.Vectors[i*f.Dimensions:(i+1)*f.Dimensions])})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Similarity > hits[j].Similarity })
	return hits[:min(len(hits), limit)]
}

// MergeHits joins keyword and semantic hits by reciprocal rank: a place high
// in either list ranks high, one in both higher. A keyword line inside a
// chunk stands for the chunk.
func MergeHits(keyword []Hit, near []SemanticHit, docs []Doc, limit int) []Hit {
	if limit <= 0 || limit > api.AgentContextSearchHitsMax {
		limit = api.AgentContextSearchHitsMax
	}
	const damp = 60 // The usual constant: it keeps rank 1 from deciding alone.
	type scored struct {
		Hit
		score float64
	}
	all := make([]scored, 0, len(keyword)+len(near))
	for i, h := range keyword {
		all = append(all, scored{h, 1 / float64(damp+i+1)})
	}
	text := map[string][]string{}
	for i, s := range near {
		score, found := 1/float64(damp+i+1), false
		for k := range keyword {
			if h := &all[k]; h.Path == s.Path && h.Line >= s.Line && h.Line <= s.EndLine && h.Similarity == 0 {
				h.Similarity, h.score, found = s.Similarity, h.score+score, true
				break // The chunk's best line; the others keep their rank.
			}
		}
		if found {
			continue
		}
		if text[s.Path] == nil {
			for _, d := range docs {
				if d.Path == s.Path {
					text[s.Path] = strings.Split(string(d.Text), "\n")
				}
			}
		}
		lines := text[s.Path]
		if s.Line < 1 || s.EndLine > len(lines) || s.Line > s.EndLine {
			continue
		}
		words := strings.Join(strings.Fields(strings.Join(lines[s.Line-1:s.EndLine], " ")), " ")
		all = append(all, scored{Hit{Path: s.Path, Line: s.Line, EndLine: s.EndLine, Text: clipLine(words), Similarity: s.Similarity}, score})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	out := make([]Hit, 0, min(len(all), limit))
	for _, h := range all[:min(len(all), limit)] {
		out = append(out, h.Hit)
	}
	return out
}
