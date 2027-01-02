package outbound

// adr: 20261222121500 — amendment 5: a run that keeps making the same tool
// calls with the same results is marked, and stopped when its version says so.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// step is one tool call and its result, for a conversation's text.
type step struct{ name, args, result string }

func repeated(n int, steps ...step) []step {
	var out []step
	for range n {
		out = append(out, steps...)
	}
	return out
}

// conversation renders steps in a provider's format, after a user's message.
func conversation(format string, steps []step) string {
	quote := func(s string) string { raw, _ := json.Marshal(s); return string(raw) }
	var items []string
	key := "messages"
	switch format {
	case "anthropic":
		items = append(items, `{"role":"user","content":"go"}`)
	case "chat":
		items = append(items, `{"role":"system","content":"s"}`, `{"role":"user","content":"go"}`)
	case "responses":
		key = "input"
		items = append(items, `{"role":"user","content":[{"type":"input_text","text":"go"}]}`)
	case "bedrock":
		items = append(items, `{"role":"user","content":[{"text":"go"}]}`)
	case "gemini":
		key = "contents"
		items = append(items, `{"role":"user","parts":[{"text":"go"}]}`)
	}
	for i, s := range steps {
		id := fmt.Sprintf("id-%d", i)
		switch format {
		case "anthropic":
			items = append(items, `{"role":"assistant","content":[{"type":"text","text":"again"},{"type":"tool_use","id":"`+id+`","name":"`+s.name+`","input":`+s.args+`}]}`,
				`{"role":"user","content":[{"type":"tool_result","tool_use_id":"`+id+`","content":[{"type":"text","text":`+quote(s.result)+`}]}]}`)
		case "chat":
			items = append(items, `{"role":"assistant","tool_calls":[{"id":"`+id+`","function":{"name":"`+s.name+`","arguments":`+quote(s.args)+`}}]}`,
				`{"role":"tool","tool_call_id":"`+id+`","content":`+quote(s.result)+`}`)
		case "responses":
			items = append(items, `{"type":"reasoning","summary":[]}`, `{"type":"function_call","call_id":"`+id+`","name":"`+s.name+`","arguments":`+quote(s.args)+`}`,
				`{"type":"function_call_output","call_id":"`+id+`","output":`+quote(s.result)+`}`)
		case "bedrock":
			items = append(items, `{"role":"assistant","content":[{"toolUse":{"toolUseId":"`+id+`","name":"`+s.name+`","input":`+s.args+`}}]}`,
				`{"role":"user","content":[{"toolResult":{"toolUseId":"`+id+`","content":[{"text":`+quote(s.result)+`}]}}]}`)
		case "gemini": // without IDs, as Gemini answers
			items = append(items, `{"role":"model","parts":[{"functionCall":{"name":"`+s.name+`","args":`+s.args+`}}]}`,
				`{"role":"user","parts":[{"functionResponse":{"name":"`+s.name+`","response":{"output":`+quote(s.result)+`}}}]}`)
		}
	}
	return `{"` + key + `":[` + strings.Join(items, ",") + `]}`
}

func TestFindRunLoop(t *testing.T) {
	test := step{"Bash", `{"command":"npm test","timeout":5}`, "1 failed"}
	edit, revert := step{"Edit", `{"file":"a"}`, "ok"}, step{"Edit", `{"file":"b"}`, "ok"}
	other := step{"Read", `{"file":"a"}`, "text"}
	timed := func(n int) (out []step) {
		for i := range n {
			out = append(out, step{"Bash", test.args, fmt.Sprintf("FAIL a.test.js\n1 failed (%d.%02d s) at 10:%02d:07", i, i, i)})
		}
		return out
	}
	polled := func(n int) (out []step) {
		for i := range n {
			out = append(out, step{"status", `{}`, fmt.Sprintf("%d%% done", i)})
		}
		return out
	}
	for _, format := range []string{"anthropic", "chat", "responses", "bedrock", "gemini"} {
		for _, tc := range []struct {
			name  string
			steps []step
			want  runLoop
		}{
			{"five times", append([]step{other}, repeated(5, test)...), runLoop{"Bash", 5, 1}},
			{"four times", append([]step{other}, repeated(4, test)...), runLoop{}},
			{"keys in another order", append(repeated(4, test), step{"Bash", `{"timeout":5, "command":"npm test"}`, test.result}), runLoop{"Bash", 5, 1}},
			{"a cycle of three", append([]step{other}, repeated(6, edit, test, revert)...), runLoop{"Edit", 6, 3}},
			{"the results show other times", timed(7), runLoop{"Bash", 7, 1}},
			{"the results show progress", polled(12), runLoop{}},
			{"other arguments", append(repeated(5, test), step{"Bash", `{"command":"ls"}`, "a"}), runLoop{}},
			{"far longer than the least", repeated(60, test), runLoop{"Bash", 60, 1}},
			{"past the highest limit", repeated(500, edit, test), runLoop{"Bash", 200, 2}},
			{"no tools", nil, runLoop{}},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				loop, found := findRunLoop([]byte(conversation(format, tc.steps)))
				if loop != tc.want || found != (tc.want != runLoop{}) {
					t.Errorf("found %v %+v, want %+v", found, loop, tc.want)
				}
			})
		}
	}
}

// A run that continues a looping one starts from its user's new message, and
// one answer may call several tools at once.
func TestFindRunLoopSearch(t *testing.T) {
	looping := conversation("anthropic", repeated(6, step{"Bash", `{"command":"x"}`, "no"}))
	continued := strings.TrimSuffix(looping, "]}") + `,{"role":"user","content":"try something else"}]}`
	if loop, found := findRunLoop([]byte(continued)); found {
		t.Errorf("the run before counts: %+v", loop)
	}
	reminded := strings.Replace(looping, `"content":[{"type":"text","text":"no"}]}]}]}`, `"content":[{"type":"text","text":"no"}]},{"type":"text","text":"reminder"}]}]}`, 1)
	if _, found := findRunLoop([]byte(reminded)); !found || reminded == looping {
		t.Error("a harness's note beside a result ended the search")
	}
	parallel := `{"messages":[{"role":"user","content":"go"}`
	for i := range 5 {
		parallel += fmt.Sprintf(`,{"role":"assistant","content":[{"type":"tool_use","id":"a%d","name":"A","input":{}},{"type":"tool_use","id":"b%d","name":"B","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"b%d","content":"b"},{"type":"tool_result","tool_use_id":"a%d","content":"a"}]}`, i, i, i, i)
	}
	if loop, _ := findRunLoop([]byte(parallel + "]}")); loop != (runLoop{"B", 5, 2}) {
		t.Errorf("parallel calls %+v", loop)
	}
	for _, body := range []string{"", "go", `{"input":"go"}`, `{"messages":"go"}`, `{"messages":[1,"x",null]}`} {
		if _, found := findRunLoop([]byte(body)); found {
			t.Errorf("a loop in %q", body)
		}
	}
}

// A result may hold more than text, and OpenAI's own tools name their
// arguments and results in their own ways.
func TestFindRunLoopReadsWholeSteps(t *testing.T) {
	anthropic := func(i int, content string) string {
		return fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"a%d","name":"look","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"a%d","content":%s}]}`, i, i, content)
	}
	image := func(data string) string {
		return `[{"type":"text","text":"Screenshot taken"},{"type":"image","source":{"type":"base64","data":"` + data + `"}}]`
	}
	for _, tc := range []struct {
		name string
		item func(i int) string
		tool string // empty: no loop
	}{
		{"other screenshots", func(i int) string { return anthropic(i, image(fmt.Sprint("AAAA", i))) }, ""},
		{"the same screenshot", func(int) string { return anthropic(0, image("AAAA")) }, "look"},
		{"the cache mark moves", func(i int) string {
			content := image("AAAA")
			if i == 4 {
				content = strings.Replace(content, `"type":"image",`, `"type":"image","cache_control":{"type":"ephemeral"},`, 1)
			}
			return anthropic(i, content)
		}, "look"},
		{"other images from Gemini", func(i int) string {
			return fmt.Sprintf(`{"role":"model","parts":[{"functionCall":{"name":"look","args":{}}}]},
				{"role":"user","parts":[{"functionResponse":{"name":"look","response":{"ok":true},"parts":[{"inlineData":{"data":"A%d"}}]}}]}`, i)
		}, ""},
		{"other file searches", func(i int) string {
			return fmt.Sprintf(`{"type":"file_search_call","id":"fs_%d","status":"completed","queries":["q%d"],"results":null}`, i, i)
		}, ""},
		{"the same file search", func(i int) string {
			return fmt.Sprintf(`{"type":"file_search_call","id":"fs_%d","status":"completed","queries":["q"],"results":null}`, i)
		}, "file_search"},
		{"the same file search finds more", func(i int) string {
			return fmt.Sprintf(`{"type":"file_search_call","id":"fs_%d","status":"completed","queries":["q"],"results":[{"file_id":"f%d"}]}`, i, i)
		}, ""},
		{"other code", func(i int) string {
			return fmt.Sprintf(`{"type":"code_interpreter_call","id":"ci_%d","container_id":"c","code":"print(%d)","outputs":null}`, i, i)
		}, ""},
		{"other patches", func(i int) string {
			return fmt.Sprintf(`{"type":"apply_patch_call","id":"p%d","call_id":"c%d","operation":{"type":"update_file","path":"a","diff":"+%d"}},
				{"type":"apply_patch_call_output","call_id":"c%d","status":"completed"}`, i, i, i, i)
		}, ""},
		{"an MCP tool answers otherwise", func(i int) string {
			return fmt.Sprintf(`{"type":"mcp_call","id":"m%d","server_label":"s","name":"poll","arguments":"{}","output":"%d%% done"}`, i, i)
		}, ""},
		{"an MCP tool answers the same", func(i int) string {
			return fmt.Sprintf(`{"type":"mcp_call","id":"m%d","server_label":"s","name":"poll","arguments":"{}","output":"no"}`, i)
		}, "poll"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []string{`{"role":"user","content":"go"}`}
			for i := range 5 {
				items = append(items, tc.item(i))
			}
			key := "input"
			if strings.Contains(items[1], `"role":"assistant"`) {
				key = "messages"
			} else if strings.Contains(items[1], `"role":"model"`) {
				key = "contents"
			}
			loop, found := findRunLoop([]byte(`{"` + key + `":[` + strings.Join(items, ",") + `]}`))
			if found != (tc.tool != "") || loop.Tool != tc.tool {
				t.Errorf("found %v %+v, want a loop of %q", found, loop, tc.tool)
			}
		})
	}
}

type loopStore struct {
	agentRunLedgerStub
	note    AgentRunLoopNote
	noteErr error
	noted   []string
	events  []string
}

func (s *loopStore) NoteAgentRunLoop(_ context.Context, _ AgentRunIdentity, tool string, repeats, calls int, stop bool) (AgentRunLoopNote, error) {
	s.noted = append(s.noted, fmt.Sprint(tool, repeats, calls, stop))
	return s.note, s.noteErr
}

func (s *loopStore) AppendRunEvent(_ context.Context, _, _, eventType string, data []byte, content RunEventContent) error {
	if content != (RunEventContent{}) {
		return errors.New("a loop has no content")
	}
	s.events = append(s.events, eventType+string(data))
	return nil
}

func TestCheckAgentRunLoop(t *testing.T) {
	looping := conversation("chat", repeated(6, step{"Bash", `{"command":"SECRET"}`, "SECRET"}))
	const stopped = `,"stopped":true}`
	for _, tc := range []struct {
		name    string
		body    string
		grant   AgentRunGrant
		note    AgentRunLoopNote
		noteErr error
		allowed bool
		noted   int
		event   string
	}{
		{"no loop", conversation("chat", nil), AgentRunGrant{LoopLimit: 5}, AgentRunLoopNote{}, nil, true, 0, ""},
		{"marked", looping, AgentRunGrant{}, AgentRunLoopNote{First: true}, nil, true, 1, "}"},
		{"marked before", looping, AgentRunGrant{}, AgentRunLoopNote{}, nil, true, 1, ""},
		{"under the limit", looping, AgentRunGrant{LoopLimit: 7}, AgentRunLoopNote{First: true}, nil, true, 1, "}"},
		{"at the limit", looping, AgentRunGrant{LoopLimit: 6}, AgentRunLoopNote{Stopped: true}, nil, false, 1, stopped},
		{"stopped before", conversation("chat", nil), AgentRunGrant{LoopStopped: true}, AgentRunLoopNote{}, nil, false, 0, ""},
		{"store down", looping, AgentRunGrant{}, AgentRunLoopNote{}, errors.New("down"), true, 1, ""},
		{"store down at the limit", looping, AgentRunGrant{LoopLimit: 5}, AgentRunLoopNote{}, errors.New("down"), false, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &loopStore{note: tc.note, noteErr: tc.noteErr}
			h := &Handler{AgentRunSpend: store}
			w := httptest.NewRecorder()
			if got := h.checkAgentRunLoop(t.Context(), w, AgentRunIdentity{RunID: "run-1"}, tc.grant, &aiRequest{body: []byte(tc.body)}, "m"); got != tc.allowed {
				t.Fatalf("allowed %v", got)
			}
			if !tc.allowed && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "outbound_agent_run_loop")) {
				t.Errorf("answered %d %s", w.Code, w.Body)
			}
			if len(store.noted) != tc.noted || (tc.event == "") != (len(store.events) == 0) {
				t.Fatalf("noted %v, events %v", store.noted, store.events)
			}
			for _, e := range store.events {
				if !strings.HasPrefix(e, api.AgentRunEventLoopDetected+`{"tool":"Bash","repeats":6,"calls":1,"thread":"`) || !strings.HasSuffix(e, tc.event) || strings.Contains(e, "SECRET") {
					t.Errorf("event %s", e)
				}
			}
		})
	}
}

// A long conversation must not hold up a model call.
func BenchmarkFindRunLoop(b *testing.B) {
	body := []byte(conversation("anthropic", repeated(400, step{"Bash", `{"command":"npm test"}`, strings.Repeat("a failing line 1.2 s\n", 200)})))
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if _, found := findRunLoop(body); !found {
			b.Fatal("no loop")
		}
	}
}

// Each model call says whether its conversation ended in a loop, so a reader
// sees that the run left one or came back to it.
func TestModelCallEventNamesItsLoop(t *testing.T) {
	test := step{"Bash", `{"command":"npm test"}`, "1 failed"}
	store := &loopStore{}
	h := &Handler{AgentRunSpend: store}
	ctx := withRelayPrincipal(t.Context(), relayPrincipal{agentRun: &AgentRunIdentity{RunID: "run-1"}})
	for _, steps := range [][]step{repeated(6, test), append(repeated(6, test), step{"Bash", `{"command":"ls"}`, "a"})} {
		h.noteModelCall(ctx, Integration{}, time.Time{}, settledAIUsage{runRequest: []byte(conversation("chat", steps))}, 0, false)
	}
	if len(store.events) != 2 || !strings.HasSuffix(store.events[0], `"loop":{"repeats":6,"calls":1}}`) || strings.Contains(store.events[1], `"loop"`) {
		t.Errorf("events %v", store.events)
	}
}
