package agentcontext

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// RenderIndex is INDEX.md for a resolution (ADR-20261218233807 §2): one line
// per file with its tokens, package and title or description, grouped by top
// directory, so an agent can decide what to read.
func RenderIndex(res Resolution) string {
	var b strings.Builder
	total, pinned := 0, 0
	for _, f := range res.Files {
		total += f.Tokens
		if f.Pinned {
			pinned += f.Tokens
		}
	}
	fmt.Fprintf(&b, "# Context %s@%d\n\n", res.Root.Name, res.Root.Version)
	fmt.Fprintf(&b, "%d files, about %d tokens (%d pinned). Packages:", len(res.Files), total, pinned)
	for _, p := range res.Packages {
		fmt.Fprintf(&b, " %s@%d", p.Name, p.Version)
	}
	b.WriteString(".\nRead a file only when the task needs it. Token counts are estimates.\n")
	group := ""
	for _, f := range res.Files {
		top, _, nested := strings.Cut(f.Path, "/")
		if !nested {
			top = "."
		}
		if top != group {
			group = top
			fmt.Fprintf(&b, "\n## %s\n\n", top)
		}
		fmt.Fprintf(&b, "- `%s` · ~%d tokens · %s@%d", f.Path, f.Tokens, f.Package, f.Version)
		if f.Pinned {
			b.WriteString(" · pinned")
		}
		switch {
		case f.Title != "" && f.Description != "":
			fmt.Fprintf(&b, " · %s: %s", f.Title, f.Description)
		case f.Title != "":
			fmt.Fprintf(&b, " · %s", f.Title)
		case f.Description != "":
			fmt.Fprintf(&b, " · %s", f.Description)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Hit is one search result line.
type Hit struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Matched int    `json:"matched_terms"`
	// AllTerms reports that the hit's file holds every query term.
	AllTerms bool `json:"-"`
	// EndLine and Similarity are set on a hit found by meaning.
	EndLine    int     `json:"end_line,omitempty"`
	Similarity float64 `json:"similarity,omitempty"`
}

// Doc is a file's path and text, as search reads it.
type Doc struct {
	Path string
	Text []byte
}

// Search is a keyword search over docs (ADR-20261218233807 §2): the query is
// split into at most AgentContextSearchTermsMax lowercase terms; a line hits
// when it holds any term, files that hold every term rank first, then lines
// with more terms. At most limit hits return. No embeddings.
func Search(query string, docs []Doc, limit int) ([]Hit, error) {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 || len(query) > api.AgentContextSearchQueryMaxLen {
		return nil, problem("agent_context_invalid_query", "", "the query must have 1 to %d bytes of words", api.AgentContextSearchQueryMaxLen)
	}
	if len(terms) > api.AgentContextSearchTermsMax {
		terms = terms[:api.AgentContextSearchTermsMax]
	}
	if limit <= 0 || limit > api.AgentContextSearchHitsMax {
		limit = api.AgentContextSearchHitsMax
	}
	type scored struct {
		Hit
		all bool
	}
	var hits []scored
	for _, d := range docs {
		lower := strings.ToLower(string(d.Text))
		all := true
		for _, t := range terms {
			if !strings.Contains(lower, t) {
				all = false
				break
			}
		}
		for i, line := range strings.Split(string(d.Text), "\n") {
			ll := strings.ToLower(line)
			n := 0
			for _, t := range terms {
				if strings.Contains(ll, t) {
					n++
				}
			}
			if n > 0 {
				hits = append(hits, scored{Hit{Path: d.Path, Line: i + 1, Text: clipLine(line), Matched: n}, all})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].all != hits[j].all {
			return hits[i].all
		}
		if hits[i].Matched != hits[j].Matched {
			return hits[i].Matched > hits[j].Matched
		}
		if hits[i].Path != hits[j].Path {
			return hits[i].Path < hits[j].Path
		}
		return hits[i].Line < hits[j].Line
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Hit, len(hits))
	for i, h := range hits {
		out[i] = h.Hit
		out[i].AllTerms = h.all
	}
	return out, nil
}

func clipLine(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= api.AgentContextSearchLineMaxLen {
		return s
	}
	cut := api.AgentContextSearchLineMaxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
