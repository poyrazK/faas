// Package knowledge splits documents into the chunks a knowledge base indexes
// (ADR-20270101112429). Each chunk keeps its heading path and line range, so a
// search result can be cited.
package knowledge

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Format says how a document's structure is read.
type Format int

const (
	// Text has paragraphs only.
	Text Format = iota
	// Markdown also has headings and fenced code.
	Markdown
)

// Lines is the 1-based, inclusive line range a chunk came from.
type Lines struct {
	Start int `json:"line_start"`
	End   int `json:"line_end"`
}

// Chunk is one indexed passage.
type Chunk struct {
	Content string `json:"content"`
	Heading string `json:"heading"`
	Locator Lines  `json:"locator"`
}

var (
	// ErrNotText means the bytes are not UTF-8 text.
	ErrNotText = errors.New("the document is not UTF-8 text")
	// ErrEmpty means there is nothing to index.
	ErrEmpty = errors.New("the document has no text")
	// ErrTooLarge means the document has more chunks than a knowledge base takes.
	ErrTooLarge = errors.New("the document has too many passages; split it into several documents")
)

var (
	headingLine = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	fenceLine   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

// headingSeparator joins the levels of a heading path.
const headingSeparator = " > "

// Split returns the document's chunks in reading order. A chunk never crosses
// a heading, and ends at a blank line once it reaches the target size. A
// paragraph longer than the limit is cut at a line, then a word.
func Split(document []byte, format Format) ([]Chunk, error) {
	if !utf8.Valid(document) || strings.ContainsRune(string(document), 0) {
		return nil, ErrNotText
	}
	text := strings.TrimPrefix(string(document), "\ufeff")
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	s := splitter{}
	fence := ""
	for i, line := range strings.Split(text, "\n") {
		number := i + 1
		if format == Markdown {
			if m := fenceLine.FindStringSubmatch(line); m != nil {
				switch {
				case fence == "" && (m[1][0] != '`' || !strings.Contains(m[2], "`")):
					fence = m[1]
				case fence != "" && m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(m[2]) == "":
					fence = ""
				}
			} else if m := headingLine.FindStringSubmatch(line); m != nil && fence == "" {
				s.flush()
				s.setHeading(len(m[1]), strings.TrimSpace(m[2]))
				continue
			}
		}
		s.add(line, number, fence != "")
		if len(s.chunks) > api.KnowledgeChunksMax {
			return nil, ErrTooLarge
		}
	}
	s.flush()
	switch {
	case len(s.chunks) == 0:
		return nil, ErrEmpty
	case len(s.chunks) > api.KnowledgeChunksMax:
		return nil, ErrTooLarge
	}
	return s.chunks, nil
}

type splitter struct {
	chunks   []Chunk
	headings [6]string
	lines    []string
	start    int // line number of lines[0]
	size     int // characters in lines, with line ends
	bytes    int // the same in bytes
}

func (s *splitter) setHeading(level int, title string) {
	s.headings[level-1] = title
	for i := level; i < len(s.headings); i++ {
		s.headings[i] = ""
	}
}

func (s *splitter) heading() string {
	var path []string
	for _, h := range s.headings {
		if h != "" {
			path = append(path, h)
		}
	}
	return cut(strings.Join(path, headingSeparator), api.KnowledgeHeadingMaxChars)
}

func (s *splitter) add(line string, number int, fenced bool) {
	if blank(line) {
		// Code may hold blank lines; it is only cut there when it is long.
		if len(s.lines) == 0 || (!fenced && s.size >= api.KnowledgeChunkTargetChars) {
			s.flush()
			return
		}
	}
	// What the heading, and the blank line after it, leave of the limit.
	limit := api.KnowledgeChunkMaxBytes - len(s.heading()) - 2
	if s.bytes > 0 && s.bytes+len(line) > limit {
		s.flush()
	}
	for len(line) > limit {
		var head string
		head, line = cutAtWord(line, limit)
		s.append(head, number)
		s.flush()
	}
	s.append(line, number)
}

func (s *splitter) append(line string, number int) {
	if len(s.lines) == 0 {
		s.start = number
	}
	s.lines = append(s.lines, line)
	s.size += utf8.RuneCountInString(line) + 1
	s.bytes += len(line) + 1
}

func (s *splitter) flush() {
	first, last := 0, len(s.lines)
	for first < last && blank(s.lines[first]) {
		first++
	}
	for last > first && blank(s.lines[last-1]) {
		last--
	}
	if first < last {
		s.chunks = append(s.chunks, Chunk{
			Content: strings.Join(s.lines[first:last], "\n"),
			Heading: s.heading(),
			Locator: Lines{Start: s.start + first, End: s.start + last - 1},
		})
	}
	s.lines, s.size, s.bytes = nil, 0, 0
}

// blank also counts the byte order mark, as the embedder does.
func blank(text string) bool {
	return strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }) == ""
}

// cut returns at most limit characters of text.
func cut(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

// cutAtWord splits a text longer than limit bytes, at the last space in the
// second half of that span if there is one, and never inside a character.
func cutAtWord(text string, limit int) (head, rest string) {
	at := strings.LastIndexByte(text[:limit+1], ' ')
	if at <= limit/2 {
		for at = limit; !utf8.RuneStart(text[at]); {
			at--
		}
	}
	return text[:at], strings.TrimLeft(text[at:], " ")
}
