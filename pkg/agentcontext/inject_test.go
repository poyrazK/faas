package agentcontext

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseInjectRef(t *testing.T) {
	cases := []struct {
		in      string
		name    string
		version int
		bad     bool
	}{
		{in: "frontend", name: "frontend"},
		{in: "frontend@live", name: "frontend"},
		{in: " frontend@3 ", name: "frontend", version: 3},
		{in: "frontend@0", bad: true},
		{in: "frontend@x", bad: true},
		{in: "Front End@1", bad: true},
		{in: "@1", bad: true},
	}
	for _, tc := range cases {
		name, version, err := ParseInjectRef(tc.in)
		if tc.bad != (err != nil) || name != tc.name || version != tc.version {
			t.Errorf("ParseInjectRef(%q) = %q, %d, %v", tc.in, name, version, err)
		}
	}
}

func TestRenderPinned(t *testing.T) {
	got := RenderPinned([]PinnedFile{
		{Package: "base", Version: 2, Path: "instructions/style.md", Text: []byte("Short sentences.\n")},
		{Package: "frontend", Version: 7, Path: "instructions/ui.md", Text: []byte("Use Dialog.")},
	})
	want := "<!-- context: base@2/instructions/style.md -->\nShort sentences.\n\n<!-- context: frontend@7/instructions/ui.md -->\nUse Dialog.\n"
	if got != want {
		t.Fatalf("RenderPinned =\n%q\nwant\n%q", got, want)
	}
}

func decodeTop(t *testing.T, body []byte) map[string]json.RawMessage {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatalf("injected body is not JSON: %v: %s", err, body)
	}
	return top
}

func TestInjectPlacement(t *testing.T) {
	const text = "<!-- context: p@1/instructions/a.md -->\nRule <b>&\n"
	cases := []struct {
		name   string
		format Format
		body   string
		field  string
		want   string
	}{
		{"anthropic string system", FormatAnthropic, `{"system":"Be terse.","messages":[],"max_tokens":12345678901}`, "system",
			`[{"text":"` + jsonText(text) + `","type":"text"},{"text":"Be terse.","type":"text"}]`},
		{"anthropic block system", FormatAnthropic, `{"system":[{"type":"text","text":"A","cache_control":{"type":"ephemeral"}}],"messages":[]}`, "system",
			`[{"text":"` + jsonText(text) + `","type":"text"},{"type":"text","text":"A","cache_control":{"type":"ephemeral"}}]`},
		{"anthropic no system", FormatAnthropic, `{"messages":[]}`, "system", `[{"text":"` + jsonText(text) + `","type":"text"}]`},
		{"openai chat", FormatOpenAI, `{"messages":[{"role":"user","content":"hi"}]}`, "messages",
			`[{"content":"` + jsonText(text) + `","role":"system"},{"role":"user","content":"hi"}]`},
		{"openai responses", FormatOpenAI, `{"input":"hi","instructions":"Be terse."}`, "instructions", `"` + jsonText(text+"\nBe terse.") + `"`},
		{"gemini", FormatGemini, `{"contents":[],"systemInstruction":{"parts":[{"text":"A"}]}}`, "systemInstruction",
			`{"parts":[{"text":"` + jsonText(text) + `"},{"text":"A"}]}`},
		{"converse", FormatConverse, `{"messages":[],"system":[{"text":"A"}]}`, "system", `[{"text":"` + jsonText(text) + `"},{"text":"A"}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Inject(tc.format, []byte(tc.body), text)
			if err != nil {
				t.Fatal(err)
			}
			top := decodeTop(t, out)
			if got := string(top[tc.field]); got != tc.want {
				t.Fatalf("%s =\n%s\nwant\n%s", tc.field, got, tc.want)
			}
			if tc.format == FormatAnthropic && strings.Contains(tc.body, "12345678901") && !strings.Contains(string(out), "12345678901") {
				t.Fatalf("numbers changed: %s", out)
			}
		})
	}
	for _, bad := range []struct {
		format Format
		body   string
	}{{FormatOpenAI, `{"prompt":"x"}`}, {FormatAnthropic, `not json`}, {FormatConverse, `{"system":"x"}`}, {FormatUnknown, `{}`}} {
		if _, err := Inject(bad.format, []byte(bad.body), text); !errors.Is(err, ErrInjectUnsupported) {
			t.Errorf("Inject(%v, %s) err = %v; want ErrInjectUnsupported", bad.format, bad.body, err)
		}
	}
}

func jsonText(s string) string {
	b, _ := encodeNoEscape(s)
	return strings.Trim(string(b), `"`)
}

func TestMarkInjectedBreakpoint(t *testing.T) {
	big := InjectMarker + "p@1/a.md -->\n" + strings.Repeat("x", int(api.OutboundAIPromptCacheMinTokens*api.OutboundAIReserveBytesPerToken))
	inject := func(format Format, body string) []byte {
		out, err := Inject(format, []byte(body), big)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out, ok := MarkInjectedBreakpoint(FormatAnthropic, inject(FormatAnthropic, `{"system":"A","messages":[]}`), len(big))
	if !ok || !strings.Contains(string(decodeTop(t, out)["system"]), `"cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("anthropic breakpoint missing: %v %s", ok, out)
	}
	if _, ok := MarkInjectedBreakpoint(FormatAnthropic, inject(FormatAnthropic, `{"messages":[]}`), 100); ok {
		t.Fatal("a short block got a breakpoint")
	}
	full := `{"system":[{"type":"text","text":"a","cache_control":{"type":"ephemeral"}},{"type":"text","text":"b","cache_control":{"type":"ephemeral"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"c","cache_control":{"type":"ephemeral"}},{"type":"text","text":"d","cache_control":{"type":"ephemeral"}}]}]}`
	if _, ok := MarkInjectedBreakpoint(FormatAnthropic, inject(FormatAnthropic, full), len(big)); ok {
		t.Fatal("a request with four breakpoints got a fifth")
	}
	out, ok = MarkInjectedBreakpoint(FormatConverse, inject(FormatConverse, `{"system":[{"text":"A"}],"messages":[]}`), len(big))
	var system []map[string]json.RawMessage
	_ = json.Unmarshal(decodeTop(t, out)["system"], &system)
	if !ok || len(system) != 3 || len(system[1]["cachePoint"]) == 0 {
		t.Fatalf("converse cachePoint not after the injected block: %v %s", ok, out)
	}
	if _, ok := MarkInjectedBreakpoint(FormatOpenAI, inject(FormatOpenAI, `{"messages":[]}`), len(big)); ok {
		t.Fatal("OpenAI got an explicit breakpoint")
	}
	if _, ok := MarkInjectedBreakpoint(FormatAnthropic, []byte(`{"system":"`+strings.Repeat("y", 8000)+`"}`), len(big)); ok {
		t.Fatal("a request without an injected block got a breakpoint")
	}
}

func TestMarkInjectedSegments(t *testing.T) {
	body, err := Inject(FormatAnthropic, []byte(`{"system":"Be terse.","messages":[{"role":"user","content":"hi"}]}`), InjectMarker+"p@1/a.md -->\nX\n")
	if err != nil {
		t.Fatal(err)
	}
	segs := SegmentRequest(FormatAnthropic, body)
	MarkInjectedSegments(FormatAnthropic, body, segs, 1)
	if len(segs) != 3 || segs[0].Kind != api.AgentContextSegmentInjected || segs[1].Kind != api.AgentContextSegmentSystem {
		t.Fatalf("segments = %+v", segs)
	}
	responses := []RawSegment{{Kind: api.AgentContextSegmentSystem}}
	MarkInjectedSegments(FormatOpenAI, []byte(`{"input":"x"}`), responses, 1)
	if responses[0].Kind != api.AgentContextSegmentSystem {
		t.Fatal("a Responses call's instructions were relabelled")
	}
}
