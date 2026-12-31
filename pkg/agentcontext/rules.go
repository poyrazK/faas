package agentcontext

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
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
	Paths []string
	// Not are globs of files the rule is not for (!src/gen/**).
	Not         []string
	Words       []string
	Description string
	// Always is a rule whose header matches every task.
	Always bool
	// Dropped reports conditions left out because they are over a limit.
	Dropped bool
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
	steps, everyFile := api.AgentContextRuleGlobSteps, false
	for _, key := range []string{"paths", "globs", "applyTo"} {
		for _, entry := range listOf(fm[key]) {
			if len(entry) > api.AgentContextPathMaxLen {
				c.Dropped = true
				continue
			}
			globs, all := expandBraces(entry, api.AgentContextRuleConditionsMax, &steps)
			c.Dropped = c.Dropped || !all
			for _, g := range globs {
				g, not := strings.CutPrefix(g, "!")
				g = strings.TrimPrefix(strings.TrimPrefix(g, "./"), "/")
				if strings.HasSuffix(g, "/") {
					g += "**"
				}
				into := &c.Paths
				if not {
					into = &c.Not
				}
				switch {
				case g == "" || slices.Contains(*into, g):
				case !not && (g == "**" || g == "**/*" || g == "*"):
					everyFile = true
				case len(*into) >= api.AgentContextRuleConditionsMax:
					c.Dropped = true
				default:
					*into = append(*into, g)
				}
			}
		}
	}
	switch {
	case everyFile && len(c.Not) == 0:
		c.Always = true
	case everyFile:
		c.Paths = []string{"**/*"} // Every file but some: a file must be named.
	}
	for _, w := range listOf(fm["words"]) {
		switch w = plainWords(w); {
		case len(w) < 2 || slices.Contains(c.Words, w):
		case len(c.Words) >= api.AgentContextRuleConditionsMax:
			c.Dropped = true
		default:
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
	// A node, because decoding into values expands aliases, which a few bytes
	// can make expensive.
	var doc yaml.Node
	if yaml.Unmarshal([]byte(front), &doc) == nil {
		return topLevel(doc)
	}
	fm := map[string]any{}
	last := ""
	for _, line := range strings.Split(front, "\n") {
		if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok {
			if list, isList := fm[last].([]any); isList {
				fm[last] = append(list, unquote(uncomment(item)))
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		last = strings.TrimSpace(key)
		switch value = unquote(uncomment(value)); value {
		case "":
			fm[last] = []any{} // The list's items follow.
		case "true", "false":
			fm[last] = value == "true"
		default:
			if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
				value = value[1 : len(value)-1]
			}
			fm[last] = value
		}
	}
	return fm
}

// topLevel reads the keys of a YAML mapping. A value that is no string, bool
// or list of strings is kept as a node, so the key still counts as set.
func topLevel(doc yaml.Node) map[string]any {
	fm := map[string]any{}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fm
	}
	pairs := doc.Content[0].Content
	for i := 0; i+1 < len(pairs); i += 2 {
		key, v := pairs[i].Value, pairs[i+1]
		switch {
		case v.Kind == yaml.SequenceNode:
			list := make([]any, 0, len(v.Content))
			for _, e := range v.Content {
				if e.Kind == yaml.ScalarNode && e.Tag == "!!str" {
					list = append(list, e.Value)
				}
			}
			fm[key] = list
		case v.Kind == yaml.ScalarNode && v.Tag == "!!str":
			fm[key] = v.Value
		case v.Kind == yaml.ScalarNode && v.Tag == "!!bool":
			fm[key] = strings.EqualFold(v.Value, "true")
		case v.Kind == yaml.ScalarNode && v.Tag == "!!null":
		default:
			fm[key] = v
		}
	}
	return fm
}

// uncomment removes a YAML comment from the end of a line.
func uncomment(s string) string {
	quote, before := rune(0), ' '
	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case (r == '"' || r == '\'') && strings.ContainsRune(" \t,[{", before):
			quote = r
		case r == '#' && (before == ' ' || before == '\t'):
			return s[:i]
		}
		before = r
	}
	return s
}

func unquote(s string) string { return strings.Trim(strings.TrimSpace(s), `"'`) }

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
				if part := unquote(s[from:i]); part != "" {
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

// expandBraces expands {a,b} in a glob into at most limit globs and reports
// whether those are all. Each step costs a copy of the glob and is taken from
// steps.
func expandBraces(g string, limit int, steps *int) (out []string, all bool) {
	queue := []string{g}
	all = true
	for len(queue) > 0 {
		if *steps <= 0 || len(out) >= limit {
			return out, false
		}
		*steps--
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
		for alt := range strings.SplitSeq(g[start+1:end], ",") {
			if len(queue) >= limit {
				all = false
				break
			}
			queue = append(queue, g[:start]+strings.TrimSpace(alt)+g[end+1:])
		}
	}
	return out, all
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

// RuleCandidate reports whether an unpinned file at p of size bytes can be a
// rule if its header says when it applies.
func RuleCandidate(p string, size int) bool {
	return strings.HasPrefix(p, RulesDir) && size <= api.AgentContextRuleMaxBytes
}

// RuleBudget bounds the number of rules and their total size, in order.
type RuleBudget struct{ files, bytes int }

// Take reports whether another rule fits.
func (b *RuleBudget) Take(size int) bool {
	if b.files >= api.AgentContextRulesMax || b.bytes+size > api.AgentContextRulesTotalMaxBytes {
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
		// The size first: a header is only read when the file can be a rule.
		fits := RuleCandidate(f.Path, len(f.Data))
		var c RuleConditions
		if fits {
			c = ParseRuleConditions(f.Data)
		}
		switch {
		case fits && c.empty():
			out = append(out, f.Path+" is only read on demand: its header has no paths, words or description that say when it applies")
		case !fits || !budget.Take(len(f.Data)):
			out = append(out, fmt.Sprintf("%s is only read on demand: a package and those it requires add at most %d rules of %d bytes each and %d together",
				f.Path, api.AgentContextRulesMax, api.AgentContextRuleMaxBytes, api.AgentContextRulesTotalMaxBytes))
		case c.Dropped:
			out = append(out, fmt.Sprintf("%s: some of its paths or words are left out: a rule has at most %d of each, and a path at most %d characters",
				f.Path, api.AgentContextRuleConditionsMax, api.AgentContextPathMaxLen))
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

// Size is about how many bytes of memory the rendered version takes.
func (r Rendered) Size() int {
	size := len(r.Stable)
	for _, rule := range r.Rules {
		size += len(rule.Text) + len(rule.Description) + 512
		for _, list := range [][]string{rule.Paths, rule.Not, rule.Words} {
			for _, s := range list {
				size += len(s) + 16
			}
		}
	}
	return size
}

// Render renders the pinned files and lists the rules. The list is left out
// when it would not fit with the pinned files.
//
// leftOut is how many more rules the package and those it requires have than
// fit.
func Render(pinned []PinnedFile, rules []Rule, leftOut int) Rendered {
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
	if leftOut > 0 {
		fmt.Fprintf(&b, "- %d more under %s are over the limit and never added; search for them.\n", leftOut, RulesDir)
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
			if len(r.Not) > 0 {
				parts = append(parts, "not "+strings.Join(r.Not, ", "))
			}
		}
		if len(r.Words) > 0 {
			parts = append(parts, "words "+strings.Join(r.Words, ", "))
		}
	}
	return clip(strings.Join(parts, "; "), api.AgentContextRuleLineMaxLen)
}

// Chosen maps the path of each rule a call gets to where the conversation
// first called for it.
type Chosen map[string]int

// RulesBlock renders the chosen rules, up to
// api.AgentContextRulesInjectMaxBytes, and returns those that fit. They are in
// the order they joined, so a new one neither moves nor displaces the others.
func (r Rendered) RulesBlock(chosen Chosen) (string, []PinnedFile) {
	var files []PinnedFile
	size := 0
	for _, rule := range r.InOrder(chosen) {
		n := len(RenderPinned([]PinnedFile{rule.PinnedFile})) + 1
		if size+n > api.AgentContextRulesInjectMaxBytes {
			continue
		}
		size += n
		files = append(files, rule.PinnedFile)
	}
	return RenderPinned(files), files
}

// InOrder returns the chosen rules in the order they joined.
func (r Rendered) InOrder(chosen Chosen) []Rule {
	var rules []Rule
	for _, rule := range r.Rules {
		if _, ok := chosen[rule.Path]; ok {
			rules = append(rules, rule)
		}
	}
	slices.SortStableFunc(rules, func(a, b Rule) int { return chosen[a.Path] - chosen[b.Path] })
	return rules
}

// Match returns the rules whose files or words the conversation names, and
// whether it read all of it. It goes through the texts in order and stops
// after api.AgentContextRuleMatchWork, so a longer conversation never changes
// what an earlier part of it decided.
func (r Rendered) Match(c Conversation) (Chosen, bool) {
	out := Chosen{}
	type openRule struct {
		path       string
		words      []string
		globs, not []ruleGlob
	}
	var open []openRule
	// A word without a slash or dot names a file only if a glob ends in it, as
	// Makefile does.
	names := map[string]bool{}
	for _, rule := range r.Rules {
		if rule.Always {
			out[rule.Path] = 0
			continue
		}
		o := openRule{path: rule.Path, words: rule.Words}
		for _, g := range rule.Paths {
			names[path.Base(g)] = true
			o.globs = append(o.globs, newRuleGlob(g))
		}
		for _, g := range rule.Not {
			o.not = append(o.not, newRuleGlob(g))
		}
		if len(o.words)+len(o.globs) > 0 {
			open = append(open, o)
		}
	}
	work := api.AgentContextRuleMatchWork
	join := func(i int, matches func(openRule) bool) {
		open = slices.DeleteFunc(open, func(o openRule) bool {
			if work <= 0 || !matches(o) {
				return false
			}
			out[o.path] = i
			return true
		})
	}
	seen := map[string]bool{}
	count := map[bool]int{}
	for i, said := range c.Said {
		if len(open) == 0 {
			return out, true
		}
		if said.User {
			words := " " + plainWords(said.Text) + " "
			join(i, func(o openRule) bool {
				return slices.ContainsFunc(o.words, func(w string) bool {
					work -= 1 + len(words)/64
					return strings.Contains(words, " "+w+" ")
				})
			})
		}
		// Users and tool calls have limits of their own, so a pasted log does
		// not hide the files the model edits.
		for word := range strings.FieldsFuncSeq(strings.ReplaceAll(said.Text, "](", " "), notInPath) {
			if count[said.User] >= api.AgentContextRulePathsMax || work <= 0 {
				break
			}
			if seen[word] {
				continue
			}
			var paths [][]string
			named := false
			for _, p := range spellings(word) {
				named = named || strings.ContainsAny(p, "/.") || names[p]
				paths = append(paths, strings.Split(strings.TrimPrefix(p, "/"), "/"))
			}
			if !named {
				continue
			}
			seen[word] = true
			count[said.User]++
			// An exclusion holds for the word, however it is spelled.
			anyPath := func(globs []ruleGlob) bool {
				return slices.ContainsFunc(globs, func(g ruleGlob) bool {
					return slices.ContainsFunc(paths, func(segs []string) bool { return g.match(segs, &work) })
				})
			}
			join(i, func(o openRule) bool { return anyPath(o.globs) && !anyPath(o.not) && work > 0 })
		}
		if work <= 0 {
			return out, false
		}
	}
	return out, true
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
	// Said holds the texts in the order of the conversation.
	Said []Said
	// Stored is a Responses call, which a later one can continue. Continues is
	// one that does: the provider holds what was said before it.
	Stored, Continues bool
}

// Said is a text a user wrote, or a value in a tool call's arguments.
type Said struct {
	Text string
	User bool
}

type conversationPart struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Input   json.RawMessage `json:"input"`
	ToolUse struct {
		Input json.RawMessage `json:"input"`
	} `json:"toolUse"`
	FunctionCall      functionCall `json:"functionCall"`
	FunctionCallSnake functionCall `json:"function_call"`
}

// functionCall is Gemini's, or the one Chat Completions had before tools.
type functionCall struct {
	Args      json.RawMessage `json:"args"`
	Arguments json.RawMessage `json:"arguments"`
}

type conversationItem struct {
	Type      string             `json:"type"`
	Role      string             `json:"role"`
	Content   json.RawMessage    `json:"content"`
	Parts     []conversationPart `json:"parts"`
	Arguments json.RawMessage    `json:"arguments"`
	Input     json.RawMessage    `json:"input"`
	// Action is a Responses shell call's, Operation a patch call's.
	Action       json.RawMessage `json:"action"`
	Operation    json.RawMessage `json:"operation"`
	FunctionCall functionCall    `json:"function_call"`
	ToolCalls    []struct {
		Function functionCall `json:"function"`
		Custom   struct {
			Input json.RawMessage `json:"input"`
		} `json:"custom"`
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
	if format == FormatOpenAI && top["messages"] == nil {
		c.Stored = true
		for _, key := range []string{"previous_response_id", "conversation"} {
			if v := string(top[key]); v != "" && v != "null" && v != `""` {
				c.Continues = true
			}
		}
	}
	say := func(text string) {
		text = withoutHarnessText(text)
		if strings.TrimSpace(text) == "" {
			return
		}
		if c.Task == "" {
			c.Task = strings.TrimSpace(text)
		}
		c.Said = append(c.Said, Said{Text: text, User: true})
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
		c.call(m.Action)
		c.call(m.Operation)
		c.call(m.FunctionCall.Arguments)
		for _, call := range m.ToolCalls {
			c.call(call.Function.Arguments)
			c.call(call.Custom.Input)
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
			c.call(p.FunctionCallSnake.Args)
			if fromUser {
				say(p.Text)
			}
		}
	}
	return c
}

// harnessTags wrap text that coding agents put into user messages and nobody
// wrote for the task.
var harnessTags = []string{"system-reminder", "environment_context", "user_instructions"}

// withoutHarnessText removes what Claude Code and Codex add to a user's text.
func withoutHarnessText(text string) string {
	tags := harnessTags
	if rest, ok := strings.CutPrefix(strings.TrimSpace(text), "# AGENTS.md instructions"); ok {
		_, text, _ = strings.Cut(rest, "\n")
		tags = append([]string{"INSTRUCTIONS"}, tags...)
	}
	for _, tag := range tags {
		var b strings.Builder
		for {
			before, rest, ok := strings.Cut(text, "<"+tag+">")
			_, after, closed := strings.Cut(rest, "</"+tag+">")
			if !ok || !closed {
				break
			}
			b.WriteString(before)
			text = after
		}
		b.WriteString(text)
		text = b.String()
	}
	return text
}

// call adds the values of a tool call's arguments, which some providers send
// as JSON in a string.
func (c *Conversation) call(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	if isString(raw) {
		inner := str(raw)
		if !json.Valid([]byte(inner)) {
			c.Said = append(c.Said, Said{Text: inner})
			return
		}
		raw = json.RawMessage(inner)
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		c.values(v)
	}
}

func (c *Conversation) values(v any) {
	switch t := v.(type) {
	case string:
		c.Said = append(c.Said, Said{Text: t})
	case []any:
		for _, e := range t {
			c.values(e)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			c.values(t[k])
		}
	}
}

// spellings are the paths a word can stand for: @web/a.ts is a mention or a
// scope, web/a.ts#L10 a line, (web/a.ts) an aside and web/(auth)/a.ts a route.
func spellings(word string) []string {
	// A URL's path is no file: its scheme ends at the colon.
	if len(word) > api.AgentContextPathMaxLen || strings.HasPrefix(word, "//") {
		return nil
	}
	words := []string{word}
	if strings.ContainsAny(word, "()") {
		parts := strings.FieldsFunc(word, func(r rune) bool { return r == '(' || r == ')' })
		words = append(words, parts[:min(len(parts), 8)]...)
	}
	var out []string
	add := func(p string) {
		p = strings.TrimPrefix(strings.TrimRight(p, "."), "./")
		if strings.Trim(p, "/.") != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, w := range words {
		add(w)
		add(strings.Trim(w, "[]"))
		w = strings.TrimPrefix(w, "@")
		add(w)
		if file, _, ok := strings.Cut(w, "#"); ok {
			add(file)
		}
	}
	return out
}

func notInPath(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-/@+~#$[]()", r)
}

// ruleGlob is a rule's glob with what cheaply rules out most paths: its last
// segment and a directory the path must have.
type ruleGlob struct {
	segs              []string
	last, suffix, dir string
	literal, bySuffix bool
	// wild is the length of the segments with wildcards.
	wild int
}

func newRuleGlob(glob string) ruleGlob {
	g := ruleGlob{segs: strings.Split(glob, "/")}
	g.last = g.segs[len(g.segs)-1]
	g.suffix, g.bySuffix = strings.CutPrefix(g.last, "*")
	g.bySuffix = g.bySuffix && !strings.ContainsAny(g.suffix, globMeta)
	g.literal = !strings.ContainsAny(g.last, globMeta)
	for _, s := range g.segs {
		switch {
		case strings.ContainsAny(s, globMeta):
			if s != "**" {
				g.wild += len(s)
			}
		case g.dir == "":
			g.dir = s
		}
	}
	// Agents name files from the root, from their directory and by absolute
	// path, so the end of a path may match too.
	if g.segs[0] != "**" {
		g.segs = append([]string{"**"}, g.segs...)
	}
	return g
}

// match compares a path, split at slashes, and takes the cost from work. A
// directory's glob needs a slash in the text: docs is mostly just a word.
// Without work left nothing matches.
func (g ruleGlob) match(segs []string, work *int) bool {
	if *work <= 0 {
		return false
	}
	*work--
	name := segs[len(segs)-1]
	switch {
	case g.last == "**":
		if len(segs) < 2 {
			return false
		}
	case g.literal:
		if name != g.last {
			return false
		}
	case g.bySuffix:
		if !strings.HasSuffix(name, g.suffix) {
			return false
		}
	default:
		*work -= 10 + len(g.last)*len(name)/3
		if ok, err := path.Match(g.last, name); err != nil || !ok {
			return false
		}
	}
	size := 0
	for _, s := range segs {
		size += len(s)
	}
	*work -= len(segs) / 16
	if g.dir != "" && !slices.Contains(segs, g.dir) {
		return false
	}
	*work -= 50 + len(g.segs)*len(segs)/4 + g.wild*size/3
	return matchSegments(g.segs, segs)
}

const globMeta = `*?[\`
