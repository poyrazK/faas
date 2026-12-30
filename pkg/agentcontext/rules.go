package agentcontext

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// Rules that apply to some tasks (ADR-20261218233807 amendment 16). A file
// under rules/ says in its header which files, words or kind of task it is
// for. Every injected call lists these rules, and gets the full text of those
// that match its conversation.

// RulesDir is the directory of rules that apply to some tasks.
const RulesDir = "rules/"

// RuleConditions is when a rule applies.
type RuleConditions struct {
	Paths       []string
	Words       []string
	Description string
	// Always is a rule whose header matches every task.
	Always bool
}

// empty reports a header that names no condition.
func (c RuleConditions) empty() bool {
	return !c.Always && len(c.Paths) == 0 && len(c.Words) == 0 && c.Description == ""
}

// ParseRuleConditions reads the header of a rule file. It knows the keys of
// Claude Code (paths), Cursor (globs, alwaysApply) and Copilot (applyTo).
func ParseRuleConditions(data []byte) RuleConditions {
	fm := frontMatter(data)
	c := RuleConditions{Always: fm["alwaysApply"] == true}
	if d, ok := fm["description"].(string); ok {
		c.Description = clip(strings.Join(strings.Fields(d), " "), api.AgentContextDescriptionMaxLen)
	}
	for _, key := range []string{"paths", "globs", "applyTo"} {
		for _, entry := range listOf(fm[key]) {
			for _, g := range expandBraces(entry, api.AgentContextRuleConditionsMax) {
				g = strings.TrimPrefix(strings.TrimPrefix(g, "./"), "/")
				if strings.HasSuffix(g, "/") {
					g += "**"
				}
				switch {
				case g == "**" || g == "**/*" || g == "*":
					c.Always = true
				case g == "" || strings.HasPrefix(g, "!") || len(c.Paths) >= api.AgentContextRuleConditionsMax || slices.Contains(c.Paths, g):
				default:
					c.Paths = append(c.Paths, g)
				}
			}
		}
	}
	for _, w := range listOf(fm["words"]) {
		if w = plainWords(w); len(w) > 1 && len(c.Words) < api.AgentContextRuleConditionsMax && !slices.Contains(c.Words, w) {
			c.Words = append(c.Words, w)
		}
	}
	return c
}

// frontMatter is a file's YAML header, or nil. Cursor writes globs: *.ts,
// which is not YAML, so a header that does not parse is read line by line.
func frontMatter(data []byte) map[string]any {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	front, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil
	}
	if front, _, ok = strings.Cut(front, "\n---"); !ok {
		return nil
	}
	var fm map[string]any
	if yaml.Unmarshal([]byte(front), &fm) == nil {
		return fm
	}
	fm = map[string]any{}
	for _, line := range strings.Split(front, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if value = strings.Trim(strings.TrimSpace(value), `"'`); !ok || value == "" {
			continue
		}
		if key = strings.TrimSpace(key); value == "true" || value == "false" {
			fm[key] = value == "true"
		} else {
			fm[key] = value
		}
	}
	return fm
}

// listOf reads a header value that is a list or a comma-separated string.
func listOf(v any) []string {
	var out []string
	add := func(s string) {
		depth, from := 0, 0
		for i, r := range s + "," {
			switch {
			case r == '{':
				depth++
			case r == '}':
				depth--
			case r == ',' && (depth <= 0 || i == len(s)):
				if part := strings.TrimSpace(s[from:i]); part != "" {
					out = append(out, part)
				}
				from = i + 1
			}
		}
	}
	switch t := v.(type) {
	case string:
		add(t)
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				add(s)
			}
		}
	}
	return out
}

// expandBraces expands {a,b} in a glob into at most limit globs.
func expandBraces(g string, limit int) []string {
	queue, out := []string{g}, []string(nil)
	for len(queue) > 0 && len(out) < limit {
		g = queue[0]
		queue = queue[1:]
		end := strings.IndexByte(g, '}')
		start := -1
		if end >= 0 {
			start = strings.LastIndexByte(g[:end], '{')
		}
		if start < 0 {
			out = append(out, g)
			continue
		}
		for _, alt := range strings.Split(g[start+1:end], ",") {
			if len(queue) < limit {
				queue = append(queue, g[:start]+strings.TrimSpace(alt)+g[end+1:])
			}
		}
	}
	return out
}

// Rule is a rule file with its conditions.
type Rule struct {
	PinnedFile
	RuleConditions
}

// ParseRules keeps the files whose header says when they apply.
func ParseRules(files []PinnedFile) []Rule {
	var out []Rule
	for _, f := range files {
		if c := ParseRuleConditions(f.Text); !c.empty() {
			out = append(out, Rule{PinnedFile: f, RuleConditions: c})
		}
	}
	return out
}

// RuleBudget decides, in order, which files under rules/ can be rules: it
// bounds their number, the size of each and their total.
type RuleBudget struct{ files, bytes int }

// Take reports whether the file at p, which injection does not pin, can be a
// rule.
func (b *RuleBudget) Take(p string, size int) bool {
	if !strings.HasPrefix(p, RulesDir) || size > api.AgentContextRuleMaxBytes ||
		b.files >= api.AgentContextRulesMax || b.bytes+size > api.AgentContextRulesTotalMaxBytes {
		return false
	}
	b.files++
	b.bytes += size
	return true
}

// ruleWarnings names the files under rules/ that no call will get.
func ruleWarnings(m Manifest, files []File) []string {
	var out []string
	var budget RuleBudget
	pins := PinnedGlobs(m)
	for _, f := range files {
		if !strings.HasPrefix(f.Path, RulesDir) || MatchAny(pins, f.Path) {
			continue
		}
		switch {
		case !budget.Take(f.Path, len(f.Data)):
			out = append(out, fmt.Sprintf("%s is only read on demand: a package adds at most %d rules of %d bytes each and %d together",
				f.Path, api.AgentContextRulesMax, api.AgentContextRuleMaxBytes, api.AgentContextRulesTotalMaxBytes))
		case ParseRuleConditions(f.Data).empty():
			out = append(out, f.Path+" is only read on demand: its header has no paths, words or description that say when it applies")
		}
	}
	return out
}

// Rendered is a package version ready for injection.
type Rendered struct {
	// Stable is the block every call gets: the pinned files, then one line
	// for each rule. It does not depend on the call, so providers can cache it.
	Stable string
	Rules  []Rule
}

// Render renders the pinned files and lists the rules. The list is left out
// when it would not fit with the pinned files.
func Render(pinned []PinnedFile, rules []Rule) Rendered {
	out := Rendered{Stable: RenderPinned(pinned), Rules: rules}
	if len(rules) == 0 {
		return out
	}
	var b strings.Builder
	b.WriteString(InjectMarker + "rules for some tasks -->\n" +
		"These rules are added in full when they match the task. If one applies and its text is not below, read the file.\n")
	for _, r := range rules {
		fmt.Fprintf(&b, "- %s@%d/%s: %s\n", r.Package, r.Version, r.Path, r.when())
	}
	if len(out.Stable)+b.Len()+1 > api.AgentContextInjectMaxBytes {
		return out
	}
	if out.Stable != "" {
		out.Stable += "\n"
	}
	out.Stable += b.String()
	return out
}

// when is a rule's line in the list.
func (r Rule) when() string {
	var parts []string
	if r.Description != "" {
		parts = append(parts, strings.TrimRight(r.Description, "."))
	}
	switch {
	case r.Always:
		parts = append(parts, "every task")
	default:
		if len(r.Paths) > 0 {
			parts = append(parts, "files "+strings.Join(r.Paths, ", "))
		}
		if len(r.Words) > 0 {
			parts = append(parts, "words "+strings.Join(r.Words, ", "))
		}
	}
	return clip(strings.Join(parts, "; "), api.AgentContextRuleLineMaxLen)
}

// RulesBlock renders the chosen rules, in the package's order, up to
// api.AgentContextRulesInjectMaxBytes, and returns those that fit.
func (r Rendered) RulesBlock(chosen map[string]bool) (string, []PinnedFile) {
	var files []PinnedFile
	size := 0
	for _, rule := range r.Rules {
		if !chosen[rule.Path] {
			continue
		}
		n := len(RenderPinned([]PinnedFile{rule.PinnedFile})) + 1
		if size+n > api.AgentContextRulesInjectMaxBytes {
			continue
		}
		size += n
		files = append(files, rule.PinnedFile)
	}
	return RenderPinned(files), files
}

// Match returns the paths of the rules whose files or words the conversation
// names. A conversation only grows, so a rule that matched once keeps
// matching and the text before it stays the same.
func (r Rendered) Match(c Conversation) map[string]bool {
	out := map[string]bool{}
	if len(r.Rules) == 0 {
		return out
	}
	words := " " + plainWords(c.User) + " "
	paths := pathTokens(c)
	// Real packages need a few milliseconds. One made to be slow must not
	// hold up the gateway: past the deadline its paths no longer match.
	deadline := time.Now().Add(api.AgentContextRuleMatchMaxMS * time.Millisecond)
	for _, rule := range r.Rules {
		if rule.Always || slices.ContainsFunc(rule.Words, func(w string) bool { return strings.Contains(words, " "+w+" ") }) ||
			slices.ContainsFunc(rule.Paths, func(g string) bool { return time.Now().Before(deadline) && matchTokens(g, paths) }) {
			out[rule.Path] = true
		}
	}
	return out
}

// plainWords is s in lower case with one space for everything that is not a
// letter or digit.
func plainWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// Conversation is what rules are matched against: the text people wrote and
// the arguments of the model's tool calls. System prompts and tool results
// are left out: a directory listing names every file, and a rule for one of
// them does not apply to the task.
type Conversation struct {
	// Task is the first text a user wrote.
	Task string
	User string
	// Calls are the strings in the tool calls' arguments.
	Calls []string
}

type conversationPart struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Input   json.RawMessage `json:"input"`
	ToolUse struct {
		Input json.RawMessage `json:"input"`
	} `json:"toolUse"`
	FunctionCall struct {
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
}

type conversationItem struct {
	Type      string             `json:"type"`
	Role      string             `json:"role"`
	Content   json.RawMessage    `json:"content"`
	Parts     []conversationPart `json:"parts"`
	Arguments json.RawMessage    `json:"arguments"`
	Input     json.RawMessage    `json:"input"`
	ToolCalls []struct {
		Function struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// ReadConversation reads a request body in any of the injected formats. What
// it cannot read it leaves out.
func ReadConversation(format Format, body []byte) Conversation {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return Conversation{}
	}
	raw := top["messages"]
	switch {
	case format == FormatGemini:
		raw = top["contents"]
	case format == FormatOpenAI && raw == nil:
		raw = top["input"]
	}
	var c Conversation
	var user strings.Builder
	say := func(text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if c.Task == "" {
			c.Task = strings.TrimSpace(text)
		}
		user.WriteString(text)
		user.WriteString("\n")
	}
	if isString(raw) {
		say(str(raw))
	}
	var items []json.RawMessage
	_ = json.Unmarshal(raw, &items)
	for _, item := range items {
		var m conversationItem
		// A field of another type is left out; the others are still read.
		_ = json.Unmarshal(item, &m)
		c.call(m.Arguments)
		c.call(m.Input)
		for _, call := range m.ToolCalls {
			c.call(call.Function.Arguments)
		}
		fromUser := m.Role == "user" || m.Role == "" && format == FormatGemini
		if fromUser && isString(m.Content) {
			say(str(m.Content))
		}
		parts := m.Parts
		var blocks []json.RawMessage
		_ = json.Unmarshal(m.Content, &blocks)
		for _, b := range blocks {
			var p conversationPart
			_ = json.Unmarshal(b, &p)
			parts = append(parts, p)
		}
		for _, p := range parts {
			c.call(p.Input)
			c.call(p.ToolUse.Input)
			c.call(p.FunctionCall.Args)
			if fromUser {
				say(p.Text)
			}
		}
	}
	c.User = user.String()
	return c
}

// call adds the strings of a tool call's arguments, which some providers
// send as JSON in a string.
func (c *Conversation) call(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	if isString(raw) {
		if inner := str(raw); json.Valid([]byte(inner)) {
			raw = json.RawMessage(inner)
		} else {
			c.Calls = append(c.Calls, inner)
			return
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		if s, ok := tok.(string); ok {
			c.Calls = append(c.Calls, s)
		}
	}
}

// pathTokens are the words of a conversation that can name a file, in order,
// at most api.AgentContextRulePathsMax.
func pathTokens(c Conversation) [][]string {
	var out [][]string
	seen := map[string]bool{}
	for _, text := range append([]string{c.User}, c.Calls...) {
		for word := range strings.FieldsFuncSeq(text, notInPath) {
			// A URL's path is no file: its scheme ends at the colon.
			if len(word) > api.AgentContextPathMaxLen || strings.HasPrefix(word, "//") {
				continue
			}
			word = strings.TrimSuffix(strings.TrimPrefix(strings.TrimRight(word, "."), "./"), "/")
			if word = strings.TrimPrefix(word, "/"); word == "" || seen[word] {
				continue
			}
			if len(out) >= api.AgentContextRulePathsMax {
				return out
			}
			seen[word] = true
			out = append(out, strings.Split(word, "/"))
		}
	}
	return out
}

func notInPath(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-/@+~#$[]", r)
}

// matchTokens reports whether a token or its end matches the glob: agents
// name files from the root, from their directory and by absolute path. A long
// conversation is compared with many globs on every call, so a token is
// first tested with the glob's last segment and a directory it must have.
func matchTokens(glob string, tokens [][]string) bool {
	segs := strings.Split(glob, "/")
	last := segs[len(segs)-1]
	suffix, bySuffix := strings.CutPrefix(last, "*")
	bySuffix = bySuffix && !strings.ContainsAny(suffix, globMeta)
	literal := !strings.ContainsAny(last, globMeta)
	dir := ""
	for _, s := range segs {
		if !strings.ContainsAny(s, globMeta) {
			dir = s
			break
		}
	}
	if segs[0] != "**" {
		segs = append([]string{"**"}, segs...)
	}
	for _, t := range tokens {
		name := t[len(t)-1]
		switch {
		case last == "**":
		case literal && name != last, bySuffix && !strings.HasSuffix(name, suffix):
			continue
		case !literal && !bySuffix:
			if ok, err := path.Match(last, name); err != nil || !ok {
				continue
			}
		}
		if (dir == "" || slices.Contains(t, dir)) && matchSegments(segs, t) {
			return true
		}
	}
	return false
}

const globMeta = `*?[\`
