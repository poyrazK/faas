package agentcontext

// Edits that turn a live version into a draft (ADR-20261218233807 §6, §8):
// an answer or correction appended as a section, or a model's unified diff.
// The result is checked like a push: clean paths, UTF-8 text, the version
// limits and the secret scan.

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// TopicKey normalizes a need's topic for grouping: lowercase letters and
// digits, words separated by one space, at most AgentContextNeedTopicMaxLen
// bytes.
func TopicKey(topic string) string {
	words := strings.FieldsFunc(strings.ToLower(topic), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	key := strings.Join(words, " ")
	for len(key) > api.AgentContextNeedTopicMaxLen {
		_, size := utf8.DecodeLastRuneInString(key)
		key = strings.TrimSpace(key[:len(key)-size])
	}
	return key
}

// AppendSection adds "## heading" and body to the end of a file's text.
func AppendSection(existing []byte, heading, body string) []byte {
	heading = strings.Join(strings.Fields(heading), " ")
	var b bytes.Buffer
	b.Write(existing)
	if b.Len() > 0 {
		if !bytes.HasSuffix(existing, []byte("\n")) {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("## " + heading + "\n\n" + strings.TrimSpace(body) + "\n")
	return b.Bytes()
}

// CheckEditPath reports whether p may hold a package file.
func CheckEditPath(p string) error {
	clean, err := cleanPath(p)
	if err != nil {
		return err
	}
	if clean != p || p == ManifestPath {
		return problem("agent_context_invalid_path", p, "%q is not a package file path", p)
	}
	return nil
}

// EditBundle builds a checked bundle from a manifest and every file's text,
// as Push stores it.
func EditBundle(m Manifest, files map[string][]byte) (Bundle, error) {
	if len(files) > api.AgentContextFilesMax {
		return Bundle{}, problem("agent_context_too_large", "", "a package version holds at most %d files", api.AgentContextFilesMax)
	}
	var total int64
	out := make([]File, 0, len(files))
	for p, data := range files {
		if err := CheckEditPath(p); err != nil {
			return Bundle{}, err
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return Bundle{}, problem("agent_context_binary_file", p, "%s is not UTF-8 text; packages hold text files only", p)
		}
		total += int64(len(data))
		if total > api.AgentContextVersionBytesMax {
			return Bundle{}, problem("agent_context_too_large", p, "the files exceed %d bytes", api.AgentContextVersionBytesMax)
		}
		out = append(out, newFile(p, data))
	}
	return checkBundle(m, out)
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

type hunk struct {
	oldStart int
	old, new []string
}

type filePatch struct {
	path   string
	create bool
	hunks  []hunk
}

// ApplyUnifiedDiff applies a unified diff to files and returns the edited
// set and the paths it changed. It creates and modifies files; it refuses
// deletions, renames and hunks whose context does not match. A diff in a
// Markdown code fence is read from inside the fence.
func ApplyUnifiedDiff(files map[string][]byte, diff string) (map[string][]byte, []string, error) {
	patches, err := parseUnifiedDiff(unfence(diff))
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]byte, len(files)+len(patches))
	for p, data := range files {
		out[p] = data
	}
	changed := make([]string, 0, len(patches))
	for _, fp := range patches {
		if err := CheckEditPath(fp.path); err != nil {
			return nil, nil, err
		}
		cur, exists := out[fp.path]
		switch {
		case fp.create && exists:
			return nil, nil, problem("agent_context_diff_invalid", fp.path, "the diff creates %s, which already exists", fp.path)
		case !fp.create && !exists:
			return nil, nil, problem("agent_context_diff_invalid", fp.path, "the diff edits %s, which the version does not hold", fp.path)
		}
		next, err := applyHunks(fp.path, cur, fp.hunks)
		if err != nil {
			return nil, nil, err
		}
		out[fp.path] = next
		changed = append(changed, fp.path)
	}
	return out, changed, nil
}

func unfence(diff string) string {
	if i := strings.Index(diff, "```"); i >= 0 {
		rest := diff[i+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
			if end := strings.Index(rest, "```"); end >= 0 {
				return rest[:end]
			}
			return rest
		}
	}
	return diff
}

func diffPath(line, prefix string) string {
	p := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if tab := strings.IndexByte(p, '\t'); tab >= 0 {
		p = p[:tab]
	}
	if p == "/dev/null" {
		return p
	}
	for _, pre := range []string{"a/", "b/"} {
		if strings.HasPrefix(p, pre) {
			return p[len(pre):]
		}
	}
	return p
}

func parseUnifiedDiff(diff string) ([]filePatch, error) {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	var patches []filePatch
	seen := map[string]bool{}
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "--- ") || i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "+++ ") {
			continue
		}
		from, to := diffPath(lines[i], "--- "), diffPath(lines[i+1], "+++ ")
		if to == "/dev/null" {
			return nil, problem("agent_context_diff_invalid", from, "the diff deletes %s; drafts may only add and edit files", from)
		}
		if from != "/dev/null" && from != to {
			return nil, problem("agent_context_diff_invalid", to, "the diff renames %s; drafts may only add and edit files", from)
		}
		if seen[to] {
			return nil, problem("agent_context_diff_invalid", to, "the diff edits %s twice", to)
		}
		seen[to] = true
		fp := filePatch{path: to, create: from == "/dev/null"}
		i += 2
		for i < len(lines) && !strings.HasPrefix(lines[i], "--- ") {
			m := hunkHeader.FindStringSubmatch(lines[i])
			if m == nil {
				i++
				continue
			}
			start, _ := strconv.Atoi(m[1])
			h := hunk{oldStart: start}
			for i++; i < len(lines); i++ {
				l := lines[i]
				if strings.HasPrefix(l, "@@") || (strings.HasPrefix(l, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ")) {
					break
				}
				switch {
				case l == "":
					// A blank context line whose leading space was lost.
					h.old, h.new = append(h.old, ""), append(h.new, "")
				case l[0] == ' ':
					h.old, h.new = append(h.old, l[1:]), append(h.new, l[1:])
				case l[0] == '-':
					h.old = append(h.old, l[1:])
				case l[0] == '+':
					h.new = append(h.new, l[1:])
				case l[0] == '\\':
				default:
					return nil, problem("agent_context_diff_invalid", to, "line %d of the diff is not a hunk line", i+1)
				}
			}
			h.old, h.new = trimBlankTail(h.old, h.new)
			fp.hunks = append(fp.hunks, h)
		}
		i--
		if len(fp.hunks) == 0 {
			return nil, problem("agent_context_diff_invalid", to, "the diff names %s but has no hunks", to)
		}
		patches = append(patches, fp)
	}
	if len(patches) == 0 {
		return nil, problem("agent_context_diff_invalid", "", "the reply holds no unified diff")
	}
	return patches, nil
}

// trimBlankTail drops blank context lines at a hunk's end, which a
// trailing newline in the reply adds.
func trimBlankTail(old, new []string) ([]string, []string) {
	for len(old) > 0 && len(new) > 0 && old[len(old)-1] == "" && new[len(new)-1] == "" {
		old, new = old[:len(old)-1], new[:len(new)-1]
	}
	return old, new
}

func splitLines(data []byte) ([]string, bool) {
	if len(data) == 0 {
		return nil, true
	}
	text := string(data)
	trailing := strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	return strings.Split(text, "\n"), trailing
}

func applyHunks(path string, data []byte, hunks []hunk) ([]byte, error) {
	lines, trailing := splitLines(data)
	offset := 0
	for _, h := range hunks {
		at := findBlock(lines, h.old, h.oldStart-1+offset)
		if at < 0 {
			return nil, problem("agent_context_diff_invalid", path, "a hunk at line %d of %s does not match the live version", h.oldStart, path)
		}
		next := make([]string, 0, len(lines)-len(h.old)+len(h.new))
		next = append(next, lines[:at]...)
		next = append(next, h.new...)
		next = append(next, lines[at+len(h.old):]...)
		offset += len(h.new) - len(h.old)
		lines = next
	}
	out := strings.Join(lines, "\n")
	if trailing && len(lines) > 0 {
		out += "\n"
	}
	return []byte(out), nil
}

// findBlock finds block in lines, the match nearest want first; an empty
// block matches at want (clamped).
func findBlock(lines, block []string, want int) int {
	want = max(0, min(want, len(lines)))
	if len(block) == 0 {
		return want
	}
	matches := func(at int) bool {
		if at < 0 || at+len(block) > len(lines) {
			return false
		}
		for i, l := range block {
			if strings.TrimRight(lines[at+i], " \t") != strings.TrimRight(l, " \t") {
				return false
			}
		}
		return true
	}
	for d := 0; d <= len(lines); d++ {
		if matches(want - d) {
			return want - d
		}
		if d > 0 && matches(want+d) {
			return want + d
		}
	}
	return -1
}
