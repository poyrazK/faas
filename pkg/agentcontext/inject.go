package agentcontext

// Opt-in injection (ADR-20261218233807 §3): a call that names a context gets
// the resolution's pinned files as a new first system block. The block is
// version-stable, so it stays a cached prefix across turns, agents and runs.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// InjectMarker starts every rendered file; the segmenter and the breakpoint
// step find the injected block by it.
const InjectMarker = "<!-- context: "

// ErrInjectUnsupported is a body injection cannot place a block in.
var ErrInjectUnsupported = errors.New("agentcontext: injection unsupported for this request")

// ParseInjectRef reads an X-Gregale-Agent-Context value: <name>,
// <name>@live or <name>@<N>. Version 0 is live.
func ParseInjectRef(value string) (string, int, error) {
	name, ref, found := strings.Cut(strings.TrimSpace(value), "@")
	if !ValidName(name) {
		return "", 0, fmt.Errorf("the context must be <name>@<version|live>, not %q", value)
	}
	if !found || ref == "live" {
		return name, 0, nil
	}
	v, err := strconv.Atoi(ref)
	if err != nil || v < 1 {
		return "", 0, fmt.Errorf("the context version must be a positive number or live, not %q", ref)
	}
	return name, v, nil
}

// PinnedFile is one pinned file of a resolution with its text.
type PinnedFile struct {
	Package string
	Version int
	Path    string
	Text    []byte
}

// RenderPinned renders pinned files, in resolution order, into one block.
// Each file is preceded by a <!-- context: package@N/path --> line.
func RenderPinned(files []PinnedFile) string {
	var b strings.Builder
	for i, f := range files {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s%s@%d/%s -->\n", InjectMarker, f.Package, f.Version, f.Path)
		b.Write(f.Text)
		if len(f.Text) == 0 || f.Text[len(f.Text)-1] != '\n' {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// PinnedBytes is the size RenderPinned's block will have, which
// api.AgentContextInjectMaxBytes bounds.
func PinnedBytes(files []PinnedFile) int {
	return len(RenderPinned(files))
}

// Inject places text as the request's first system block:
//   - Anthropic Messages (and Bedrock invoke, Vertex Claude): a new first
//     system block; a string system prompt becomes the second block.
//   - OpenAI Chat: a new first system message.
//   - OpenAI Responses: prepended to instructions.
//   - Gemini: a new first systemInstruction part.
//   - Converse: a new first system entry.
func Inject(format Format, body []byte, text string) ([]byte, error) {
	var top map[string]json.RawMessage
	if decodeNumbers(body, &top) != nil || top == nil {
		return nil, ErrInjectUnsupported
	}
	var err error
	switch format {
	case FormatAnthropic:
		top["system"], err = prependBlocks(top["system"], map[string]any{"type": "text", "text": text},
			func(s string) any { return map[string]any{"type": "text", "text": s} })
	case FormatOpenAI:
		if _, chat := top["messages"]; chat {
			top["messages"], err = prependArray(top["messages"], map[string]any{"role": "system", "content": text})
		} else if _, responses := top["input"]; responses {
			top["instructions"], err = prependInstructions(top["instructions"], text)
		} else {
			return nil, ErrInjectUnsupported
		}
	case FormatGemini:
		key := "systemInstruction"
		if _, ok := top["system_instruction"]; ok {
			key = "system_instruction"
		}
		top[key], err = prependGeminiPart(top[key], text)
	case FormatConverse:
		top["system"], err = prependBlocks(top["system"], map[string]any{"text": text}, nil)
	default:
		return nil, ErrInjectUnsupported
	}
	if err != nil {
		return nil, err
	}
	return encodeNoEscape(top)
}

func decodeNumbers(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(v)
}

func encodeNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// prependBlocks puts block first in a system field that is absent, an array,
// or (when wrap is set) a string, which becomes the second block.
func prependBlocks(raw json.RawMessage, block any, wrap func(string) any) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return encodeNoEscape([]any{block})
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if wrap == nil {
			return nil, ErrInjectUnsupported
		}
		if strings.TrimSpace(s) == "" {
			return encodeNoEscape([]any{block})
		}
		return encodeNoEscape([]any{block, wrap(s)})
	}
	return prependArray(raw, block)
}

func prependArray(raw json.RawMessage, item any) (json.RawMessage, error) {
	var items []json.RawMessage
	if len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &items) != nil {
			return nil, ErrInjectUnsupported
		}
	}
	first, err := encodeNoEscape(item)
	if err != nil {
		return nil, err
	}
	return encodeNoEscape(append([]json.RawMessage{first}, items...))
}

func prependInstructions(raw json.RawMessage, text string) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return encodeNoEscape(text)
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, ErrInjectUnsupported
	}
	if strings.TrimSpace(s) == "" {
		return encodeNoEscape(text)
	}
	return encodeNoEscape(text + "\n" + s)
}

func prependGeminiPart(raw json.RawMessage, text string) (json.RawMessage, error) {
	part := map[string]any{"text": text}
	if len(raw) == 0 || string(raw) == "null" {
		return encodeNoEscape(map[string]any{"parts": []any{part}})
	}
	var content map[string]json.RawMessage
	if decodeNumbers(raw, &content) != nil || content == nil {
		return nil, ErrInjectUnsupported
	}
	parts, err := prependArray(content["parts"], part)
	if err != nil {
		return nil, err
	}
	content["parts"] = parts
	return encodeNoEscape(content)
}

// MarkInjectedBreakpoint gives the injected block its own cache breakpoint
// (ADR-1437 wire forms) when it holds at least
// api.OutboundAIPromptCacheMinTokens and the request holds fewer than four
// breakpoints. It runs after automatic prompt caching, so a caller's or the
// gateway's own breakpoints count first. Formats without explicit
// breakpoints (OpenAI, Gemini) are left as they are.
func MarkInjectedBreakpoint(format Format, body []byte, injectedBytes int) ([]byte, bool) {
	if int64(injectedBytes)/api.OutboundAIReserveBytesPerToken < api.OutboundAIPromptCacheMinTokens {
		return body, false
	}
	var top map[string]json.RawMessage
	if decodeNumbers(body, &top) != nil || top == nil {
		return body, false
	}
	var blocks []map[string]json.RawMessage
	if decodeNumbers(top["system"], &blocks) != nil || len(blocks) == 0 || !strings.HasPrefix(str(blocks[0]["text"]), InjectMarker) {
		return body, false
	}
	switch format {
	case FormatAnthropic:
		if bytes.Count(body, []byte(`"cache_control"`)) >= 4 || len(blocks[0]["cache_control"]) > 0 {
			return body, false
		}
		blocks[0]["cache_control"] = json.RawMessage(`{"type":"ephemeral"}`)
	case FormatConverse:
		if bytes.Count(body, []byte(`"cachePoint"`)) >= 4 {
			return body, false
		}
		if len(blocks) > 1 && len(blocks[1]["cachePoint"]) > 0 {
			return body, false
		}
		point := map[string]json.RawMessage{"cachePoint": json.RawMessage(`{"type":"default"}`)}
		blocks = append(blocks[:1], append([]map[string]json.RawMessage{point}, blocks[1:]...)...)
	default:
		return body, false
	}
	system, err := encodeNoEscape(blocks)
	if err != nil {
		return body, false
	}
	top["system"] = system
	out, err := encodeNoEscape(top)
	if err != nil {
		return body, false
	}
	return out, true
}

// MarkInjectedSegments relabels the segments of the blocks injected blocks,
// which the segmenter reads as the first system segments. Responses and
// Gemini calls carry the blocks inside one system field with the caller's
// text, so their system segment keeps its kind.
func MarkInjectedSegments(format Format, body []byte, segs []RawSegment, blocks int) {
	switch {
	case format == FormatAnthropic, format == FormatConverse:
	case format == FormatOpenAI && bytes.Contains(body, []byte(`"messages"`)):
	default:
		return
	}
	for i := range segs {
		if blocks > 0 && segs[i].Kind == api.AgentContextSegmentSystem {
			segs[i].Kind = api.AgentContextSegmentInjected
			blocks--
		}
	}
}
