package agentcontext

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// The context inspector (ADR-20261218233807 §5) splits each model request
// of a context run into segments: tool definitions, system prompt parts,
// messages by role, tool results keyed to their tool's name, images and
// documents. A segment keeps its size and a digest, never its text.

// Format is a request body's wire format.
type Format int

const (
	FormatUnknown Format = iota
	// FormatOpenAI covers Chat Completions and the Responses API.
	FormatOpenAI
	// FormatAnthropic covers Messages, on Anthropic, Vertex and Bedrock
	// invoke.
	FormatAnthropic
	FormatGemini
	FormatConverse
)

// RawSegment is a segment before scaling and keying: Sum is the SHA-256 of
// its canonical form, kept only in memory.
type RawSegment struct {
	Kind  string
	Role  string
	Name  string
	Bytes int64
	Sum   [32]byte
}

// Usage is a call's provider-reported input: InputTokens includes cached
// reads and writes.
type Usage struct {
	Known             bool
	InputTokens       int64
	CachedInputTokens int64
}

// SegmentRequest splits a request body in provider prefix order: tools,
// then system, then messages. A body it cannot parse is one "other"
// segment.
func SegmentRequest(format Format, body []byte) []RawSegment {
	var top map[string]json.RawMessage
	if len(body) == 0 || json.Unmarshal(body, &top) != nil {
		if len(body) == 0 {
			return nil
		}
		return []RawSegment{rawOther(body)}
	}
	s := &segmenter{toolNames: map[string]string{}}
	switch format {
	case FormatAnthropic:
		s.anthropic(top)
	case FormatOpenAI:
		if _, chat := top["messages"]; chat {
			s.openAIChat(top)
		} else {
			s.openAIResponses(top)
		}
	case FormatGemini:
		s.gemini(top)
	case FormatConverse:
		s.converse(top)
	default:
		return []RawSegment{rawOther(body)}
	}
	return s.out
}

type segmenter struct {
	out []RawSegment
	// toolNames maps a tool call's ID to its tool's name, so a later tool
	// result is named after it.
	toolNames map[string]string
}

func (s *segmenter) add(kind, role, name string, raw json.RawMessage) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	s.out = append(s.out, RawSegment{Kind: kind, Role: role, Name: name, Bytes: int64(len(raw)), Sum: canonicalSum(raw)})
}

func rawOther(body []byte) RawSegment {
	return RawSegment{Kind: api.AgentContextSegmentOther, Bytes: int64(len(body)), Sum: sha256.Sum256(body)}
}

// canonicalSum digests a JSON value with sorted keys and the cache markers
// the gateway or caller place (cache_control, cachePoint) removed, so a
// moved breakpoint does not change a segment.
func canonicalSum(raw json.RawMessage) [32]byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return sha256.Sum256(raw)
	}
	out, err := json.Marshal(stripCacheMarkers(v))
	if err != nil {
		return sha256.Sum256(raw)
	}
	return sha256.Sum256(out)
}

func stripCacheMarkers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		delete(t, "cache_control")
		delete(t, "cachePoint")
		for k, child := range t {
			t[k] = stripCacheMarkers(child)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = stripCacheMarkers(child)
		}
		return t
	}
	return v
}

func objects(raw json.RawMessage) []map[string]json.RawMessage {
	var list []map[string]json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

func str(raw json.RawMessage) string {
	var v string
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return v
}

func isString(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '"'
}

func marshal(v any) json.RawMessage {
	out, _ := json.Marshal(v)
	return out
}

// onlyCacheMarker reports a block that holds nothing but a cache marker.
func onlyCacheMarker(block map[string]json.RawMessage) bool {
	_, point := block["cachePoint"]
	return point && len(block) == 1
}

// --- Anthropic Messages -------------------------------------------------

func (s *segmenter) anthropic(top map[string]json.RawMessage) {
	for _, tool := range objects(top["tools"]) {
		name := str(tool["name"])
		if name == "" {
			name = str(tool["type"])
		}
		s.add(api.AgentContextSegmentTool, "", name, marshal(tool))
	}
	if system := top["system"]; isString(system) {
		s.add(api.AgentContextSegmentSystem, "", "", system)
	} else {
		for _, block := range objects(system) {
			s.add(api.AgentContextSegmentSystem, "", "", marshal(block))
		}
	}
	for _, msg := range objects(top["messages"]) {
		role := str(msg["role"])
		content := msg["content"]
		if isString(content) {
			s.add(api.AgentContextSegmentMessage, role, "", content)
			continue
		}
		var rest []map[string]json.RawMessage
		for _, block := range objects(content) {
			switch str(block["type"]) {
			case "tool_use", "server_tool_use":
				s.toolNames[str(block["id"])] = str(block["name"])
				rest = append(rest, block)
			case "tool_result", "web_search_tool_result":
				s.add(api.AgentContextSegmentToolResult, role, s.toolNames[str(block["tool_use_id"])], marshal(block))
			case "image":
				s.add(api.AgentContextSegmentImage, role, "", marshal(block))
			case "document":
				s.add(api.AgentContextSegmentDocument, role, "", marshal(block))
			default:
				rest = append(rest, block)
			}
		}
		if len(rest) > 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(rest))
		}
	}
}

// --- OpenAI Chat Completions ----------------------------------------------

func openAIToolName(tool map[string]json.RawMessage) string {
	var fn struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(tool["function"], &fn) == nil && fn.Name != "" {
		return fn.Name
	}
	if name := str(tool["name"]); name != "" {
		return name
	}
	return str(tool["type"])
}

func (s *segmenter) openAIChat(top map[string]json.RawMessage) {
	for _, tool := range objects(top["tools"]) {
		s.add(api.AgentContextSegmentTool, "", openAIToolName(tool), marshal(tool))
	}
	for _, msg := range objects(top["messages"]) {
		role := str(msg["role"])
		for _, call := range objects(msg["tool_calls"]) {
			s.toolNames[str(call["id"])] = openAIToolName(call)
		}
		switch role {
		case "system", "developer":
			s.add(api.AgentContextSegmentSystem, role, "", marshal(msg))
			continue
		case "tool":
			s.add(api.AgentContextSegmentToolResult, role, s.toolNames[str(msg["tool_call_id"])], marshal(msg))
			continue
		}
		content := msg["content"]
		if isString(content) || len(objects(content)) == 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(msg))
			continue
		}
		rest := map[string]json.RawMessage{}
		for k, v := range msg {
			if k != "content" {
				rest[k] = v
			}
		}
		var kept []map[string]json.RawMessage
		for _, part := range objects(content) {
			switch str(part["type"]) {
			case "image_url", "input_image":
				s.add(api.AgentContextSegmentImage, role, "", marshal(part))
			case "file", "input_file", "input_audio":
				s.add(api.AgentContextSegmentDocument, role, "", marshal(part))
			default:
				kept = append(kept, part)
			}
		}
		rest["content"] = marshal(kept)
		s.add(api.AgentContextSegmentMessage, role, "", marshal(rest))
	}
}

// --- OpenAI Responses -----------------------------------------------------

func (s *segmenter) openAIResponses(top map[string]json.RawMessage) {
	for _, tool := range objects(top["tools"]) {
		s.add(api.AgentContextSegmentTool, "", openAIToolName(tool), marshal(tool))
	}
	if instructions := top["instructions"]; isString(instructions) {
		s.add(api.AgentContextSegmentSystem, "", "", instructions)
	}
	input := top["input"]
	if isString(input) {
		s.add(api.AgentContextSegmentMessage, "user", "", input)
		return
	}
	for _, item := range objects(input) {
		role := str(item["role"])
		switch str(item["type"]) {
		case "function_call", "custom_tool_call":
			s.toolNames[str(item["call_id"])] = str(item["name"])
			s.add(api.AgentContextSegmentMessage, "assistant", "", marshal(item))
			continue
		case "function_call_output", "custom_tool_call_output":
			s.add(api.AgentContextSegmentToolResult, "tool", s.toolNames[str(item["call_id"])], marshal(item))
			continue
		}
		if role == "system" || role == "developer" {
			s.add(api.AgentContextSegmentSystem, role, "", marshal(item))
			continue
		}
		content := item["content"]
		if isString(content) || len(objects(content)) == 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(item))
			continue
		}
		var kept []map[string]json.RawMessage
		for _, part := range objects(content) {
			switch str(part["type"]) {
			case "input_image":
				s.add(api.AgentContextSegmentImage, role, "", marshal(part))
			case "input_file":
				s.add(api.AgentContextSegmentDocument, role, "", marshal(part))
			default:
				kept = append(kept, part)
			}
		}
		if len(kept) > 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(kept))
		}
	}
}

// --- Gemini ------------------------------------------------------------------

func (s *segmenter) gemini(top map[string]json.RawMessage) {
	for _, tool := range objects(top["tools"]) {
		decls := objects(tool["functionDeclarations"])
		if len(decls) == 0 {
			decls = objects(tool["function_declarations"])
		}
		if len(decls) == 0 {
			s.add(api.AgentContextSegmentTool, "", firstKey(tool), marshal(tool))
		}
		for _, decl := range decls {
			s.add(api.AgentContextSegmentTool, "", str(decl["name"]), marshal(decl))
		}
	}
	system := top["systemInstruction"]
	if system == nil {
		system = top["system_instruction"]
	}
	if system != nil {
		s.add(api.AgentContextSegmentSystem, "", "", system)
	}
	for _, content := range objects(top["contents"]) {
		role := str(content["role"])
		var kept []map[string]json.RawMessage
		for _, part := range objects(content["parts"]) {
			switch {
			case part["functionResponse"] != nil || part["function_response"] != nil:
				resp := part["functionResponse"]
				if resp == nil {
					resp = part["function_response"]
				}
				var named struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(resp, &named)
				s.add(api.AgentContextSegmentToolResult, role, named.Name, marshal(part))
			case part["inlineData"] != nil || part["fileData"] != nil || part["inline_data"] != nil || part["file_data"] != nil:
				s.add(mediaKind(part), role, "", marshal(part))
			default:
				kept = append(kept, part)
			}
		}
		if len(kept) > 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(kept))
		}
	}
}

func firstKey(m map[string]json.RawMessage) string {
	for k := range m {
		return k
	}
	return ""
}

func mediaKind(part map[string]json.RawMessage) string {
	for _, key := range []string{"inlineData", "fileData", "inline_data", "file_data"} {
		var data struct {
			MimeType  string `json:"mimeType"`
			MimeType2 string `json:"mime_type"`
		}
		if json.Unmarshal(part[key], &data) == nil {
			mime := data.MimeType + data.MimeType2
			if strings.HasPrefix(mime, "image/") {
				return api.AgentContextSegmentImage
			}
			if mime != "" {
				return api.AgentContextSegmentDocument
			}
		}
	}
	return api.AgentContextSegmentDocument
}

// --- Bedrock Converse --------------------------------------------------------

func (s *segmenter) converse(top map[string]json.RawMessage) {
	var toolConfig struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(top["toolConfig"], &toolConfig)
	for _, tool := range toolConfig.Tools {
		if onlyCacheMarker(tool) {
			continue
		}
		var spec struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(tool["toolSpec"], &spec)
		s.add(api.AgentContextSegmentTool, "", spec.Name, marshal(tool))
	}
	for _, block := range objects(top["system"]) {
		if !onlyCacheMarker(block) {
			s.add(api.AgentContextSegmentSystem, "", "", marshal(block))
		}
	}
	for _, msg := range objects(top["messages"]) {
		role := str(msg["role"])
		var kept []map[string]json.RawMessage
		for _, block := range objects(msg["content"]) {
			switch {
			case onlyCacheMarker(block):
			case block["toolUse"] != nil:
				var use struct {
					ID   string `json:"toolUseId"`
					Name string `json:"name"`
				}
				_ = json.Unmarshal(block["toolUse"], &use)
				s.toolNames[use.ID] = use.Name
				kept = append(kept, block)
			case block["toolResult"] != nil:
				var result struct {
					ID string `json:"toolUseId"`
				}
				_ = json.Unmarshal(block["toolResult"], &result)
				s.add(api.AgentContextSegmentToolResult, role, s.toolNames[result.ID], marshal(block))
			case block["image"] != nil || block["video"] != nil:
				s.add(api.AgentContextSegmentImage, role, "", marshal(block))
			case block["document"] != nil:
				s.add(api.AgentContextSegmentDocument, role, "", marshal(block))
			default:
				kept = append(kept, block)
			}
		}
		if len(kept) > 0 {
			s.add(api.AgentContextSegmentMessage, role, "", marshal(kept))
		}
	}
}

// --- Finishing ---------------------------------------------------------------

// FinishSegments folds segments past api.AgentContextTurnSegmentsMax into
// one "other" segment, keys each digest with the account's key, and shares
// the provider's input tokens among them by size. Shares are estimates
// unless the call has one segment; a segment is cached when it lies wholly
// inside the cached prefix.
func FinishSegments(raw []RawSegment, usage Usage, key []byte) []api.AgentContextSegment {
	raw, folded := foldSegments(raw, api.AgentContextTurnSegmentsMax)
	out := make([]api.AgentContextSegment, len(raw))
	var estimates int64
	for i, seg := range raw {
		mac := hmac.New(sha256.New, key)
		mac.Write(seg.Sum[:])
		out[i] = api.AgentContextSegment{Kind: seg.Kind, Role: seg.Role, Name: seg.Name, Bytes: seg.Bytes,
			Tokens: (seg.Bytes + 3) / 4, Estimate: true, Digest: hex.EncodeToString(mac.Sum(nil))}
		estimates += out[i].Tokens
	}
	if folded > 0 {
		out[len(out)-1].Folded = folded
	}
	if usage.Known && usage.InputTokens > 0 && estimates > 0 {
		var given int64
		for i := range out {
			share := out[i].Tokens * usage.InputTokens / estimates
			if i == len(out)-1 {
				share = usage.InputTokens - given
			}
			out[i].Tokens, given = share, given+share
		}
		if len(out) == 1 {
			out[0].Estimate = false
		}
	}
	if usage.Known && usage.CachedInputTokens > 0 {
		var through int64
		for i := range out {
			through += out[i].Tokens
			if through > usage.CachedInputTokens {
				break
			}
			out[i].Cached = true
		}
	}
	return out
}

func foldSegments(raw []RawSegment, max int) ([]RawSegment, int) {
	if len(raw) <= max {
		return raw, 0
	}
	kept := append([]RawSegment(nil), raw[:max-1]...)
	sum := sha256.New()
	other := RawSegment{Kind: api.AgentContextSegmentOther}
	for _, seg := range raw[max-1:] {
		other.Bytes += seg.Bytes
		sum.Write(seg.Sum[:])
	}
	copy(other.Sum[:], sum.Sum(nil))
	return append(kept, other), len(raw) - (max - 1)
}

// ValidRunKey reports a context run key: 1 to 128 bytes of letters,
// digits and . _ : @ + = | -, with no slash so the key is one path segment.
func ValidRunKey(key string) bool {
	if key == "" || len(key) > api.AgentContextRunKeyMaxLen {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("._:@+=|-", r):
		default:
			return false
		}
	}
	return true
}

// HostedKey reports a key the platform gives the runs it starts itself.
func HostedKey(key string) bool {
	return strings.HasPrefix(key, "agent-run:") || strings.HasPrefix(key, "run:") || strings.HasPrefix(key, SuiteContextPrefix)
}

// HostedRunKey is the context run key of a hosted agent run or a
// disposable Run (§4): agent-run:<id> or run:<id>.
func HostedRunKey(source, id string) string {
	if source == api.AgentContextRunSourceAgentRun {
		return "agent-run:" + id
	}
	return "run:" + id
}

// Turn is one model call of a context run, as the AI gateway settles it.
type Turn struct {
	AccountID     string
	RunKey        string
	Source        string
	IntegrationID string
	CallID        string
	Model         string
	// UsageKnown is false when the provider's usage could not be read.
	UsageKnown        bool
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	CostMillicents    int64
	Segments          []RawSegment
	// ContentKept marks a call whose capture holds its text.
	ContentKept bool
}
