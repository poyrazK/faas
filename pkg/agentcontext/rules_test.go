package agentcontext

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func ruleFile(path, text string) PinnedFile {
	return PinnedFile{Package: "shop", Version: 1, Path: path, Text: []byte(text)}
}

func matched(r Rendered, c Conversation) Chosen {
	out, _ := r.Match(c)
	return out
}

func TestParseRuleConditions(t *testing.T) {
	for name, tc := range map[string]struct {
		header string
		paths  string
		words  string
		desc   string
		always bool
	}{
		"claude":           {header: "paths: [\"src/**/*.go\", ./cmd/]", paths: "src/**/*.go cmd/**"},
		"cursor not YAML":  {header: "description: Errors\nglobs: *.ts,*.tsx\nalwaysApply: false", paths: "*.ts *.tsx", desc: "Errors"},
		"copilot braces":   {header: "applyTo: \"**/*.{ts,tsx},docs/**\"", paths: "**/*.ts **/*.tsx docs/**"},
		"copilot always":   {header: "applyTo: '**'", always: true},
		"cursor always":    {header: "alwaysApply: true", always: true},
		"words":            {header: "words: [Migration, schema change, c]", words: "migration,schema change"},
		"only exclusions":  {header: "paths: ['!vendor/**']"},
		"exclusions":       {header: "paths: ['src/**', '!src/gen/']", paths: "src/** !src/gen/**"},
		"all but some":     {header: "paths: ['**', '!src/gen/**']", paths: "**/* !src/gen/**"},
		"comments":         {header: "globs: *.ts # TS\nalwaysApply: true # all", paths: "*.ts", always: true},
		"no comments":      {header: "globs: *.ts,\"a # b\"\ndescription: C# isn't #1", paths: "*.ts a # b", desc: "C# isn't"},
		"aliases":          {header: "a: &a [x, y]\npaths: *a\nwords: [ok]", words: "ok"},
		"list not YAML":    {header: "paths:\n  - **/*.ts\n  - \"web/**\"\ndescription: T", paths: "**/*.ts web/**", desc: "T"},
		"nothing":          {header: "title: x"},
		"words not a list": {header: "words: 3"},
	} {
		t.Run(name, func(t *testing.T) {
			c := ParseRuleConditions([]byte("---\n" + tc.header + "\n---\nText"))
			paths := c.Paths
			for _, g := range c.Not {
				if len(c.Paths) > 0 {
					paths = append(paths, "!"+g)
				}
			}
			if strings.Join(paths, " ") != tc.paths || strings.Join(c.Words, ",") != tc.words || c.Description != tc.desc || c.Always != tc.always {
				t.Errorf("got %+v", c)
			}
			if c.empty() != (tc.paths == "" && tc.words == "" && tc.desc == "" && !tc.always) {
				t.Errorf("empty() = %v for %+v", c.empty(), c)
			}
		})
	}
	if c := ParseRuleConditions([]byte("No header.\n---\npaths: x\n---\n")); !c.empty() {
		t.Errorf("text without a header has conditions %+v", c)
	}
	steps := api.AgentContextRuleGlobSteps
	if globs, all := expandBraces(strings.Repeat("{a,b}", 30), 32, &steps); len(globs) > 32 || all {
		t.Errorf("nested braces made %d globs, all %v", len(globs), all)
	}
}

func TestRulesMatchTheConversation(t *testing.T) {
	rendered := Render(nil, ParseRules([]PinnedFile{
		ruleFile("rules/sql.md", "---\npaths: ['migrations/**', '*.sql']\nwords: [schema change]\n---\nSQL"),
		ruleFile("rules/ui.md", "---\npaths: ['web/**/*.tsx']\n---\nUI"),
		ruleFile("rules/make.md", "---\npaths: [Makefile]\n---\nM"),
		ruleFile("rules/tone.md", "---\ndescription: Writing to customers\n---\nT"),
		ruleFile("rules/none.md", "No header"),
	}), 0)
	if len(rendered.Rules) != 4 {
		t.Fatalf("rules = %+v", rendered.Rules)
	}
	chat := func(content string) string { return `{"messages":[{"role":"user","content":"` + content + `"}]}` }
	for name, tc := range map[string]struct {
		format Format
		body   string
		want   string
	}{
		"words, any case, one phrase":       {FormatOpenAI, chat("Plan the Schema-change today"), "rules/sql.md"},
		"part of a word":                    {FormatOpenAI, chat("schema changes"), ""},
		"path from the root, with a line":   {FormatOpenAI, chat("see (web/app/page.tsx:12)."), "rules/ui.md"},
		"absolute path":                     {FormatAnthropic, chat("/home/me/repo/migrations/001.up"), "rules/sql.md"},
		"diff header":                       {FormatOpenAI, chat(`+++ b/web/a/b/c.tsx\n@@ -1 +1 @@`), "rules/ui.md"},
		"a word is no directory":            {FormatOpenAI, chat("add migrations for login"), ""},
		"mention":                           {FormatOpenAI, chat("@web/app/page.tsx"), "rules/ui.md"},
		"line anchor":                       {FormatOpenAI, chat("web/app/page.tsx#L10-L20"), "rules/ui.md"},
		"route group":                       {FormatOpenAI, chat("web/(auth)/page.tsx"), "rules/ui.md"},
		"markdown link":                     {FormatOpenAI, chat("[the page](web/app/page.tsx)"), "rules/ui.md"},
		"in brackets":                       {FormatOpenAI, chat("[web/app/[id]/page.tsx]"), "rules/ui.md"},
		"shell call":                        {FormatOpenAI, `{"input":[{"type":"local_shell_call","action":{"command":["cat","db/a.sql"]}}]}`, "rules/sql.md"},
		"patch call":                        {FormatOpenAI, `{"input":[{"type":"apply_patch_call","operation":{"path":"migrations/1.up"}}]}`, "rules/sql.md"},
		"custom tool":                       {FormatOpenAI, `{"messages":[{"role":"assistant","tool_calls":[{"custom":{"input":"*** Update File: db/a.sql"}}]}]}`, "rules/sql.md"},
		"legacy function":                   {FormatOpenAI, `{"messages":[{"role":"assistant","function_call":{"arguments":"{\"p\":\"a.sql\"}"}}]}`, "rules/sql.md"},
		"Gemini snake":                      {FormatGemini, `{"contents":[{"role":"model","parts":[{"function_call":{"args":{"p":"a.sql"}}}]}]}`, "rules/sql.md"},
		"harness text":                      {FormatAnthropic, `{"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>a.sql</system-reminder>"},{"type":"text","text":"fix the Makefile"}]}]}`, "rules/make.md"},
		"argument names":                    {FormatOpenAI, `{"messages":[{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"a.sql\":1}"}}]}]}`, ""},
		"directory":                         {FormatOpenAI, chat("look at ./migrations/ please"), "rules/sql.md"},
		"file without extension":            {FormatOpenAI, chat("fix the Makefile."), "rules/make.md"},
		"URL":                               {FormatOpenAI, chat("https://x.com/migrations/1"), ""},
		"system prompt and tool results":    {FormatOpenAI, `{"messages":[{"role":"system","content":"a.sql"},{"role":"tool","content":"a.sql"},{"role":"user","content":"hi"}]}`, ""},
		"OpenAI tool call":                  {FormatOpenAI, `{"messages":[{"role":"assistant","content":null,"tool_calls":[{"function":{"arguments":"{\"cmd\":\"ls\\ncat db/a.sql\"}"}}]}]}`, "rules/sql.md"},
		"Responses text":                    {FormatOpenAI, `{"input":"edit a.sql"}`, "rules/sql.md"},
		"Responses items":                   {FormatOpenAI, `{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call","arguments":"{\"p\":\"a.sql\"}"}]}`, "rules/sql.md"},
		"Anthropic tool use, not results":   {FormatAnthropic, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","input":{"file_path":"/r/web/x.tsx"}}]},{"role":"user","content":[{"type":"tool_result","content":"a.sql"}]}]}`, "rules/ui.md"},
		"Gemini":                            {FormatGemini, `{"contents":[{"parts":[{"text":"a.sql"}]},{"role":"model","parts":[{"functionCall":{"args":{"p":["Makefile"]}}}]}]}`, "rules/make.md rules/sql.md"},
		"Converse":                          {FormatConverse, `{"messages":[{"role":"user","content":[{"text":"a.sql"}]},{"role":"assistant","content":[{"toolUse":{"input":{"p":"Makefile"}}}]}]}`, "rules/make.md rules/sql.md"},
		"the model's own text":              {FormatOpenAI, `{"messages":[{"role":"assistant","content":"I could edit a.sql"}]}`, ""},
		"not JSON":                          {FormatOpenAI, `x`, ""},
		"a field of another type is no end": {FormatOpenAI, `{"messages":[{"role":"user","content":"a.sql","parts":3}]}`, "rules/sql.md"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for p := range matched(rendered, ReadConversation(tc.format, []byte(tc.body))) {
				got = append(got, p)
			}
			slices.Sort(got)
			if strings.Join(got, " ") != tc.want {
				t.Errorf("matched %v, want %q", got, tc.want)
			}
		})
	}
}

func TestRulesExcludeFiles(t *testing.T) {
	r := Render(nil, ParseRules([]PinnedFile{
		ruleFile("rules/src.md", "---\npaths: ['src/**', '*.go', '!src/gen/**']\n---\nx"),
		ruleFile("rules/all.md", "---\npaths: ['**', '!src/gen/**']\n---\nx"),
	}), 0)
	if !strings.Contains(r.Stable, "files src/**, *.go; not src/gen/**") {
		t.Errorf("list = %s", r.Stable)
	}
	for text, want := range map[string]int{
		"src/gen/a.go": 0, "@src/gen/a.go": 0, "/home/me/src/gen/a.go#L3": 0, "src/gen/(x)/a.go": 0,
		"src/a.go": 2, "src/gen/a.go then src/a.go": 2, "src/gen/(x)/a.go then /a.go": 2, "just words": 0,
	} {
		if got := matched(r, Conversation{Said: []Said{{Text: text, User: true}}}); len(got) != want {
			t.Errorf("%q matched %v, want %d", text, got, want)
		}
	}
}

// Headers and conversations made to be expensive cost no more than others.
func TestCraftedRulesAreCheap(t *testing.T) {
	const limit = 10 * time.Second // For a slow machine with -race; without the bounds it takes minutes.
	big := api.AgentContextRuleMaxBytes - 100
	for name, header := range map[string]string{
		"braces":      `paths: "` + strings.Repeat("{a,b}", 5) + strings.Repeat("{}", big/2-20) + `"`,
		"many braces": `paths: "` + strings.Repeat("{a,b}{a,b}{a,b}"+strings.Repeat("{}", 200)+",", big/420) + `"`,
		"entries":     `paths: "` + strings.Repeat("!a,", big/3) + `"`,
		"aliases":     "a: &a [x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c]\npaths: [" + strings.Repeat("*d,", 5000) + "]",
		"nested":      "paths: " + strings.Repeat("[", 9000) + strings.Repeat("]", 9000),
	} {
		start := time.Now()
		for range 20 {
			ParseRuleConditions([]byte("---\n" + header + "\n---\n"))
		}
		t.Logf("%s: %v each", name, time.Since(start)/20)
		if d := time.Since(start); d > limit {
			t.Errorf("%s: 20 headers took %v", name, d)
		}
	}
	n := api.AgentContextPathMaxLen
	for name, tc := range map[string]struct{ glob, path string }{
		"class":    {"*[" + strings.Repeat("b", n-10) + "]x*", strings.Repeat("a", 240)},
		"segments": {strings.Repeat("?/", n/2-2) + "*", strings.Repeat("a/", 240) + "a"},
		"stars":    {strings.Repeat("**/", n/3-2) + "z*", strings.Repeat("a/", 240) + "z"},
		"parens":   {"*.go", strings.Repeat("(a)", 160)},
	} {
		var files []PinnedFile
		for i := range api.AgentContextRulesMax {
			files = append(files, ruleFile(fmt.Sprintf("rules/%d.md", i), "---\npaths: ['none', '"+tc.glob+"']\n---\nx"))
		}
		var c Conversation
		for i := range api.AgentContextRulePathsMax {
			c.Said = append(c.Said, Said{Text: fmt.Sprintf("d%d/%s", i, tc.path), User: true})
		}
		r := Render(nil, ParseRules(files), 0)
		start := time.Now()
		_, complete := r.Match(c)
		t.Logf("%s: %v, complete %v", name, time.Since(start), complete)
		if d := time.Since(start); d > limit {
			t.Errorf("%s: matching took %v", name, d)
		}
	}
}

func TestReadStoredResponses(t *testing.T) {
	for body, want := range map[string][2]bool{
		`{"input":"x"}`: {true, false},
		`{"input":"x","previous_response_id":null}`:  {true, false},
		`{"input":"x","previous_response_id":"r"}`:   {true, true},
		`{"input":"x","conversation":{"id":"c"}}`:    {true, true},
		`{"messages":[],"previous_response_id":"r"}`: {false, false},
	} {
		if c := ReadConversation(FormatOpenAI, []byte(body)); c.Stored != want[0] || c.Continues != want[1] {
			t.Errorf("%s: %+v", body, c)
		}
	}
}

func TestRenderRules(t *testing.T) {
	pinned := []PinnedFile{ruleFile("instructions/a.md", "Be brief.\n")}
	rules := ParseRules([]PinnedFile{ruleFile("rules/sql.md", "---\ndescription: SQL style.\npaths: ['*.sql']\nwords: [query]\n---\nUpper case.\n")})
	r := Render(pinned, rules, 0)
	if !strings.HasPrefix(r.Stable, InjectMarker) || !strings.Contains(r.Stable, "- shop@1/rules/sql.md: SQL style; files *.sql; words query\n") || strings.Contains(r.Stable, "Upper case") {
		t.Fatalf("stable = %q", r.Stable)
	}
	if got := Render(pinned, nil, 0).Stable; got != RenderPinned(pinned) {
		t.Fatalf("without rules = %q", got)
	}
	big := []PinnedFile{ruleFile("instructions/a.md", strings.Repeat("x", api.AgentContextInjectMaxBytes-60))}
	if got := Render(big, rules, 0).Stable; got != RenderPinned(big) {
		t.Fatal("the list must give way to the pinned files")
	}
	half := strings.Repeat("y", api.AgentContextRulesInjectMaxBytes/2)
	r = Render(nil, []Rule{{PinnedFile: ruleFile("rules/a.md", half)}, {PinnedFile: ruleFile("rules/b.md", half)}, {PinnedFile: ruleFile("rules/c.md", "c")}}, 0)
	text, files := r.RulesBlock(Chosen{"rules/a.md": 1, "rules/b.md": 0, "rules/c.md": 2})
	if len(files) != 2 || files[0].Path != "rules/b.md" || files[1].Path != "rules/c.md" || len(text) > api.AgentContextRulesInjectMaxBytes {
		t.Fatalf("%d bytes of %d files", len(text), len(files))
	}
}

func TestRuleWarnings(t *testing.T) {
	files := []File{newFile("rules/a.md", []byte("x")), newFile("rules/b.md", []byte("---\nwords: [bb]\n---\n")),
		newFile("rules/c.md", []byte("---\nwords: [cc]\n---\n"+strings.Repeat("c", api.AgentContextRuleMaxBytes))), newFile("knowledge/d.md", []byte("d"))}
	if got := ruleWarnings(Manifest{}, []File{newFile("rules/a.md", []byte("---\nwords: [ok]\npaths: ['"+strings.Repeat("a", api.AgentContextPathMaxLen+1)+"']\n---\n"))}); len(got) != 1 || !strings.Contains(got[0], "left out") {
		t.Fatalf("a path that is too long: %q", got)
	}
	got := ruleWarnings(Manifest{}, files)
	if len(got) != 2 || !strings.HasPrefix(got[0], "rules/a.md") || !strings.HasPrefix(got[1], "rules/c.md") {
		t.Fatalf("warnings = %q", got)
	}
	if got := ruleWarnings(Manifest{Pinned: []string{"rules/**"}}, files); len(got) != 0 {
		t.Fatalf("pinned rules warn: %q", got)
	}
}

func TestReplaceVersion(t *testing.T) {
	version := func(pin string, rules ...string) Rendered {
		var files []PinnedFile
		for i := 0; i < len(rules); i += 2 {
			files = append(files, ruleFile(rules[i], rules[i+1]))
		}
		return Render([]PinnedFile{ruleFile("instructions/a.md", pin)}, ParseRules(files), 0)
	}
	const sql, sqlNew = "---\nwords: [sql]\n---\nUse <upper> case\n", "---\nwords: [sql]\n---\nUse lower case\n"
	const tone, toneNew = "---\ndescription: tone\n---\nBe kind\n", "---\ndescription: tone\n---\nBe calm\n"
	for name, tc := range map[string]struct {
		base, candidate Rendered
		sent            string
		has, hasNot     []string
	}{
		"a rule changed":              {version("first", "rules/s.md", sql), version("second", "rules/s.md", sqlNew), "rules/s.md", []string{"second", "lower"}, []string{"first", "upper"}},
		"a rule is new":               {version("first"), version("second", "rules/s.md", sql), "", []string{"second", "upper"}, []string{"first"}},
		"a rule is gone":              {version("first", "rules/s.md", sql), version("second"), "rules/s.md", []string{"second", "no rules for this task"}, []string{"upper"}},
		"one added by meaning stays":  {version("first", "rules/t.md", tone), version("first", "rules/t.md", toneNew), "rules/t.md", []string{"calm"}, []string{"kind"}},
		"one not added is not added":  {version("first", "rules/t.md", tone), version("first", "rules/t.md", toneNew), "", []string{"first"}, []string{"calm", "kind"}},
		"other rules do not go along": {version("first", "rules/s.md", sql), version("first", "rules/s.md", sql, "rules/t.md", tone), "rules/s.md", []string{"upper"}, []string{"kind"}},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":"write sql"}]}`)
			var err error
			if text, _ := tc.base.RulesBlock(Chosen{tc.sent: 0}); text != "" {
				if body, err = Inject(FormatAnthropic, body, text); err != nil {
					t.Fatal(err)
				}
			}
			if body, err = Inject(FormatAnthropic, body, tc.base.Stable); err != nil {
				t.Fatal(err)
			}
			out, err := ReplaceVersion(FormatAnthropic, body, tc.base, tc.candidate)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range tc.has {
				if !strings.Contains(string(out), s) {
					t.Errorf("no %q in %s", s, out)
				}
			}
			for _, s := range tc.hasNot {
				if strings.Contains(string(out), s) {
					t.Errorf("%q in %s", s, out)
				}
			}
			if strings.Contains(string(out), `"text":""`) {
				t.Errorf("an empty block in %s", out)
			}
		})
	}
	// A capture is redacted: the rule was sent, but its text cannot be replaced.
	base := version("first", "rules/s.md", sql)
	text, _ := base.RulesBlock(Chosen{"rules/s.md": 0})
	body, _ := Inject(FormatAnthropic, []byte(`{"messages":[{"role":"user","content":"sql"}]}`), strings.ReplaceAll(text, "upper", "[REDACTED:email]"))
	body, _ = Inject(FormatAnthropic, body, base.Stable)
	if _, err := ReplaceVersion(FormatAnthropic, body, base, base); !errors.Is(err, ErrInjectedBlockNotFound) {
		t.Fatalf("redacted rule: err = %v", err)
	}
	if _, err := ReplaceVersion(FormatAnthropic, []byte(`{"messages":[]}`), version("first"), version("second")); !errors.Is(err, ErrInjectedBlockNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// A rule that joined stays where it is, however long the user's text gets and
// whichever rules join later.
func TestRulesStay(t *testing.T) {
	r := Render(nil, ParseRules([]PinnedFile{
		ruleFile("rules/a.md", "---\npaths: ['*.go']\n---\n"+strings.Repeat("a", 30<<10)),
		ruleFile("rules/m.md", "---\nwords: [mango]\n---\n"+strings.Repeat("m", 30<<10)),
		ruleFile("rules/z.md", "---\npaths: ['*.sql']\n---\n"+strings.Repeat("z", 30<<10)),
	}), 0)
	var log strings.Builder
	for i := range 2 * api.AgentContextRulePathsMax {
		log.WriteString("w" + strings.Repeat("x", i%300) + string(rune('a'+i%26)) + "/f.log ")
	}
	c := Conversation{Said: []Said{{Text: "a mango", User: true}, {Text: "db/x.sql"}}}
	before, _ := r.RulesBlock(matched(r, c))
	c.Said = append(c.Said, Said{Text: log.String(), User: true}, Said{Text: "main.go"})
	after, files := r.RulesBlock(matched(r, c))
	if after != before || len(files) != 2 || files[0].Path != "rules/m.md" || files[1].Path != "rules/z.md" {
		t.Fatalf("rules after = %d files", len(files))
	}
	if _, ok := matched(r, Conversation{Said: []Said{{Text: log.String(), User: true}, {Text: "db/x.sql"}}})["rules/z.md"]; !ok {
		t.Fatal("a pasted log hid the file of a tool call")
	}
}

func TestTaskWithoutHarnessText(t *testing.T) {
	for in, want := range map[string]string{
		"<system-reminder>\nx\n</system-reminder>\nWrite <b>it</b><system-reminder>y</system-reminder>": "Write <b>it</b>",
		"# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\nx\n</INSTRUCTIONS>\nGo":                  "Go",
		"<INSTRUCTIONS>Do it</INSTRUCTIONS>":                                                            "<INSTRUCTIONS>Do it</INSTRUCTIONS>",
		"what does <system-reminder> mean?":                                                             "what does <system-reminder> mean?",
		"<environment_context>x</environment_context>":                                                  "",
	} {
		if got := strings.TrimSpace(withoutHarnessText(in)); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

// Past the work limit nothing more matches, and what matched before stays.
func TestMatchStopsAtItsLimit(t *testing.T) {
	files := []PinnedFile{ruleFile("rules/a.md", "---\nwords: [mango]\n---\n"), ruleFile("rules/z.md", "---\npaths: ['*.sql']\n---\n")}
	for i := range 60 {
		files = append(files, ruleFile(fmt.Sprintf("rules/m%d.md", i), "---\npaths: ['none*/**/*.go']\n---\nx"))
	}
	r := Render(nil, ParseRules(files), 0)
	c := Conversation{Said: []Said{{Text: "a mango", User: true}}}
	for i := range api.AgentContextRulePathsMax {
		c.Said = append(c.Said, Said{Text: fmt.Sprintf("pkg/f%d.go", i)})
	}
	c.Said[len(c.Said)-1].Text = "x.sql"
	got, complete := r.Match(c)
	if _, late := got["rules/z.md"]; complete || late || len(got) != 1 {
		t.Fatalf("matched %v, complete %v", got, complete)
	}
}

// A long conversation is compared with every glob of every rule on each call.
// "near" is the worst case: every file has the right directory and suffix.
func BenchmarkMatchRules(b *testing.B) {
	for name, glob := range map[string]string{"far": "src/**/*.{zig,c,h}', 'lib/**", "near": "pkg/none*/**/*.go"} {
		b.Run(name, func(b *testing.B) {
			var files []PinnedFile
			for i := range api.AgentContextRulesMax {
				files = append(files, ruleFile("rules/"+strings.Repeat("a", i+1)+".md", "---\npaths: ['"+glob+"']\n---\nx"))
			}
			r := Render(nil, ParseRules(files), 0)
			var text strings.Builder
			for i := range api.AgentContextRulePathsMax {
				text.WriteString("pkg/some/dir/" + strings.Repeat("f", i%200+1) + string(rune('a'+i%26)) + ".go ")
			}
			c := Conversation{Said: []Said{{Text: text.String(), User: true}}}
			b.ResetTimer()
			for b.Loop() {
				r.Match(c)
			}
		})
	}
}
