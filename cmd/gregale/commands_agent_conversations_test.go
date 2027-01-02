package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// conversationAPI answers every request with the scripted bodies of its
// "METHOD path", in order; the last one repeats.
func conversationAPI(t *testing.T, script map[string][]string) (out *bytes.Buffer, calls *[]string) {
	t.Helper()
	calls = &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		key := r.Method + " " + r.URL.Path
		left := script[key]
		if len(left) == 0 {
			t.Errorf("unexpected %s", key)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if len(left) > 1 {
			script[key] = left[1:]
		}
		if strings.HasSuffix(r.URL.Path, "/stream") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = io.WriteString(w, left[0])
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	out = &bytes.Buffer{}
	oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
	osStdout, osStderr, jsonOutput = out, io.Discard, false
	t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
	return out, calls
}

func sse(kind string, id int, data string) string {
	if id > 0 {
		return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", id, kind, data)
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", kind, data)
}

const conversationMessages = "/v1/agent-conversations/c1/messages"

// adr: 20261224213000 — send prints the reply to its own message, over a
// stream that closes on the way, and nothing of another turn.
func TestAgentConversationSend(t *testing.T) {
	out, calls := conversationAPI(t, map[string][]string{
		"POST " + conversationMessages: {`{"seq":3,"role":"user","state":"queued","content":"two"}`},
		"GET /v1/agent-conversations/c1/stream": {
			sse("message", 3, `{"seq":3,"role":"user","state":"queued","content":"two"}`) + sse("message", 4, `{"seq":4,"role":"assistant","state":"done","content":"ONE","reply_to":1}`),
			sse("message", 5, `{"seq":5,"role":"assistant","state":"done","content":"TWO\u001b[2J","reply_to":3}`),
		},
	})
	if code := cmdAgentConversations([]string{"send", "c1", "two"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := out.String(); got != "TWO\\x1b[2J\n" {
		t.Errorf("printed %q", got)
	}
	want := []string{`POST /v1/agent-conversations/c1/messages {"content":"two"}`, "GET /v1/agent-conversations/c1/stream?after=2", "GET /v1/agent-conversations/c1/stream?after=4"}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(*calls, "\n"))
	}
}

// A message that is refused or cancelled while it waits gets no reply: send
// must not wait for one.
func TestAgentConversationSendWithoutReply(t *testing.T) {
	_, _ = conversationAPI(t, map[string][]string{
		"POST " + conversationMessages: {`{"seq":3,"role":"user","state":"queued"}`},
		"GET /v1/agent-conversations/c1/stream": {sse("message", 3, `{"seq":3,"role":"user","state":"queued"}`) +
			sse("state", 0, `{"state":"working","run_id":"r1","queued_messages":1}`) + sse("state", 0, `{"state":"idle","queued_messages":0}`)},
		"GET " + conversationMessages: {`{"items":[{"seq":3,"role":"user","state":"queued"}]}`,
			`{"items":[{"seq":3,"role":"user","state":"cancelled","error":{"code":"cancelled"}}]}`},
	})
	if code := cmdAgentConversations([]string{"send", "c1", "two"}); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
}

// A message that somebody else edits gets no reply: send says so, and does not
// wait for one.
func TestAgentConversationSendReplaced(t *testing.T) {
	const own = `{"seq":3,"role":"user","state":"working","content":"two","run_id":"r1"}`
	const edit = `{"seq":5,"role":"user","state":"working","content":"2","run_id":"r2","replaces":3}`
	for name, script := range map[string]map[string][]string{
		"seen on the stream": {"GET /v1/agent-conversations/c1/stream": {sse("message", 3, own) + sse("message", 5, edit)}},
		"gone from the list": {"GET /v1/agent-conversations/c1/stream": {sse("state", 0, `{"state":"working","run_id":"r2"}`)},
			"GET " + conversationMessages: {`{"items":[` + edit + `]}`}},
	} {
		t.Run(name, func(t *testing.T) {
			script["POST "+conversationMessages] = []string{own}
			_, _ = conversationAPI(t, script)
			errOut := &bytes.Buffer{}
			osStderr = errOut
			if code := cmdAgentConversations([]string{"send", "c1", "two"}); code != 1 || !strings.Contains(errOut.String(), "took the place of message 3") {
				t.Fatalf("exit %d: %s", code, errOut)
			}
		})
	}
}

// retry names the user's last message, which replies to earlier ones may
// follow, and prints the new reply.
func TestAgentConversationRetry(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		body string
	}{
		"the same message": {[]string{"retry", "c1"}, `{"content":"","replaces":2}`},
		"another one":      {[]string{"retry", "c1", "I meant web"}, `{"content":"I meant web","replaces":2}`},
	} {
		t.Run(name, func(t *testing.T) {
			out, calls := conversationAPI(t, map[string][]string{
				"GET /v1/agent-conversations/c1": {`{"id":"c1","state":"idle","message_count":4}`},
				"GET " + conversationMessages: {`{"items":[{"seq":1,"role":"user","state":"done"},{"seq":2,"role":"user","state":"done"},
					{"seq":3,"role":"assistant","state":"done","reply_to":1},{"seq":4,"role":"assistant","state":"done","reply_to":2}]}`},
				"POST " + conversationMessages: {`{"seq":5,"role":"user","state":"working","replaces":2,"run_id":"r5"}`},
				"GET /v1/agent-conversations/c1/stream": {sse("message", 5, `{"seq":5,"role":"user","state":"working","run_id":"r5","replaces":2}`) +
					sse("message", 6, `{"seq":6,"role":"assistant","state":"done","content":"Better.","reply_to":5}`)},
			})
			if code := cmdAgentConversations(tc.args); code != 0 {
				t.Fatalf("exit %d", code)
			}
			if want := "POST " + conversationMessages + " " + tc.body; !slices.Contains(*calls, want) {
				t.Errorf("called %q, want %q", *calls, want)
			}
			if !strings.Contains(out.String(), "Better.") {
				t.Errorf("printed %q", out)
			}
		})
	}
}

func TestAgentConversationCommands(t *testing.T) {
	const conv = `{"id":"c1","agent":"support","agent_version":2,"state":"working","message_count":1}`
	out, calls := conversationAPI(t, map[string][]string{
		"POST /v1/agents/support/conversations":    {conv},
		"GET /v1/agent-conversations/c1/stream":    {sse("message", 2, `{"seq":2,"role":"assistant","state":"failed","reply_to":1,"error":{"code":"timed_out"}}`)},
		"GET /v1/agent-conversations":              {`{"items":[` + conv + `],"next_before":"c1"}`},
		"GET /v1/agent-conversations/c1":           {conv},
		"GET " + conversationMessages:              {`{"items":[{"seq":1,"role":"user","state":"done","content":"a\nb"}],"next_after":1}`},
		"POST /v1/agent-conversations/c1/stop":     {conv},
		"DELETE /v1/agent-conversations/c1":        {``},
		"POST /v1/agent-conversations/c1/tokens":   {`{"token":"gcv_x","max_messages":5,"allowed_origins":["https://a.example"]}`},
		"DELETE /v1/agent-conversations/c1/tokens": {``},
		"PATCH /v1/agent-conversations/c1":         {`{"id":"c1","agent":"support","agent_version":2,"state":"idle","ai_budget_millicents":250000,"ai_spent_millicents":1234}`},
	})
	for _, tc := range []struct {
		args  []string
		code  int
		call  string // the first request
		print string
	}{
		{args: []string{"start", "support", "hi", "--agent-version", "2", "--untrusted"}, code: 1,
			call: `POST /v1/agents/support/conversations {"version":2,"input_untrusted":true,"message":{"content":"hi"}}`},
		{args: []string{"start", "support"}, call: "POST /v1/agents/support/conversations {}"},
		{args: []string{"list", "--agent", "support"}, call: "GET /v1/agent-conversations?agent=support", print: "--before c1"},
		{args: []string{"get", "c1"}, call: "GET /v1/agent-conversations/c1", print: "support, version 2"},
		{args: []string{"messages", "c1", "--after", "3"}, call: "GET /v1/agent-conversations/c1/messages?after=3", print: "    a\n    b\n"},
		{args: []string{"stop", "c1"}, call: "POST /v1/agent-conversations/c1/stop"},
		{args: []string{"delete", "c1", "--yes"}, call: "DELETE /v1/agent-conversations/c1", print: "deleted"},
		{args: []string{"token-create", "c1", "--origin", "https://a.example", "--ttl", "10m", "--max-messages", "5"}, print: "gcv_x\n",
			call: `POST /v1/agent-conversations/c1/tokens {"allowed_origins":["https://a.example"],"ttl_seconds":600,"max_messages":5}`},
		{args: []string{"token-revoke", "c1"}, call: "DELETE /v1/agent-conversations/c1/tokens"},
		{args: []string{"token-create", "c1", "--origin", "https://a.example", "--files"},
			call: `POST /v1/agent-conversations/c1/tokens {"allowed_origins":["https://a.example"],"files":true}`},
		{args: []string{"start", "support", "--budget", "2.5"}, call: `POST /v1/agents/support/conversations {"ai_budget_millicents":250000}`},
		{args: []string{"budget", "c1", "2.5"}, call: `PATCH /v1/agent-conversations/c1 {"ai_budget_millicents":250000}`, print: "Model calls $0.0123 of $2.5000"},
		{args: []string{"budget", "c1", "none"}, call: `PATCH /v1/agent-conversations/c1 {"ai_budget_millicents":0}`},
		{args: []string{"move", "c1", "3"}, call: `PATCH /v1/agent-conversations/c1 {"agent_version":3}`, print: "support, version 2"},
		{args: []string{"move", "c1", "latest"}, call: `PATCH /v1/agent-conversations/c1 {"agent_version":0}`},
		{args: []string{"move", "c1", "0"}, code: 1},
		{args: []string{"retry", "c1", " "}, code: 1},
		{args: []string{"budget", "c1", "0"}, code: 1},
		{args: []string{"budget", "c1", "x"}, code: 1},
		{args: []string{"start", "support", "--file", "x"}, code: 1},
		{args: []string{"send", "c1", "hi", "--file", "/does/not/exist"}, code: 1},
		{args: []string{"file-get", "c1", "x", "a"}, code: 1},
		{args: []string{"send", "c1"}, code: 1},
		{args: []string{"send", "c1", " "}, code: 1},
		{args: []string{"token-create", "c1"}, code: 1},
		{args: []string{"nope"}, code: 1},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			*calls = nil
			out.Reset()
			if code := cmdAgentConversations(tc.args); code != tc.code {
				t.Errorf("exit %d, want %d", code, tc.code)
			}
			first := ""
			if len(*calls) > 0 {
				first = (*calls)[0]
			}
			if first != tc.call {
				t.Errorf("called %q, want %q", first, tc.call)
			}
			if !strings.Contains(out.String(), tc.print) {
				t.Errorf("printed %q, want %q in it", out, tc.print)
			}
		})
	}
}

// What the agent does is shown below the text and does not count as text.
func TestAgentReplyPrinterActivity(t *testing.T) {
	var out bytes.Buffer
	p := agentReplyPrinter{w: &out, live: true}
	p.draft(api.AgentConversationDraft{Text: "The build ", Reset: true})
	p.activity(api.AgentConversationActivity{}) // ends another call's; breaks no sentence
	p.draft(api.AgentConversationDraft{Text: "passed."})
	p.activity(api.AgentConversationActivity{Kind: api.AgentActivityBrowsing, Tool: "web_fetch"})
	p.draft(api.AgentConversationDraft{Text: "\n\nAll"})
	p.reply(api.AgentConversationMessage{Content: "The build passed.\n\nAll good."})
	if want := "The build passed.\nBrowsing (web_fetch)…\r\x1b[K\nAll good.\n"; out.String() != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
}

// On a terminal the reply grows as it is written, and its saved text adds only
// what the draft did not show.
func TestAgentReplyPrinter(t *testing.T) {
	draft := func(text string, reset bool) api.AgentConversationDraft {
		return api.AgentConversationDraft{Text: text, Reset: reset}
	}
	for name, tc := range map[string]struct {
		live   bool
		drafts []api.AgentConversationDraft
		reply  string
		want   string
	}{
		"grows":               {live: true, drafts: []api.AgentConversationDraft{draft("Hel", true), draft("lo", false)}, reply: "Hello there", want: "Hello there\n"},
		"shown in full":       {live: true, drafts: []api.AgentConversationDraft{draft("Hello\n", true)}, reply: "Hello", want: "Hello\n"},
		"a second model call": {live: true, drafts: []api.AgentConversationDraft{draft("Looking.", true), draft("Found", true)}, reply: "Found it", want: "Looking.\nFound it\n"},
		"after a reconnect":   {live: true, drafts: []api.AgentConversationDraft{draft("Hel", true), draft("Hello", true)}, reply: "Hello", want: "Hello\n"},
		"another text":        {live: true, drafts: []api.AgentConversationDraft{draft("Draft", true)}, reply: "Saved", want: "Draft\nSaved\n"},
		"not a terminal":      {drafts: []api.AgentConversationDraft{draft("Hel", true)}, reply: "a\nb", want: "a\nb\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			p := agentReplyPrinter{w: &out, live: tc.live}
			for _, d := range tc.drafts {
				p.draft(d)
			}
			p.reply(api.AgentConversationMessage{Content: tc.reply})
			if out.String() != tc.want {
				t.Errorf("printed %q, want %q", out.String(), tc.want)
			}
		})
	}
}

// adr: 20261224213000 amendment 5 — a person at a terminal decides a waiting
// call in the conversation, once; the question comes after the reply.
func TestAgentConversationApprovalAndQuestion(t *testing.T) {
	const approval = `{"items":[{"id":"p1","run_id":"r1","tool":"web_fetch","arguments_summary":"{\"url\":\"https://a.example\"}"}]}`
	// The answer comes while the first stream has closed and the next has not
	// started.
	stream := sse("message", 1, `{"seq":1,"role":"user","state":"working","run_id":"r1"}`) +
		sse("activity", 0, `{"run_id":"r1","tool":"mcp__gregale__web_fetch","kind":"browsing"}`) +
		sse("approvals", 0, approval) + sse("approvals", 0, approval)
	rest := sse("approvals", 0, `{"items":[]}`) +
		sse("message", 2, `{"seq":2,"role":"assistant","state":"done","content":"Hm.","reply_to":1,"question":{"text":"Which?","choices":["A","B"]}}`)
	for name, tc := range map[string]struct {
		input, body, says string
		tty               bool
	}{
		"approved":       {tty: true, input: "y\n", body: `{"decision":"approve"}`, says: "The call is approved."},
		"denied":         {tty: true, input: "no\n", body: `{"decision":"deny"}`, says: "The call is denied."},
		"later":          {tty: true, input: "\n", says: "gregale agent run approve r1 p1"},
		"not a terminal": {input: "y\n", says: "gregale agent run deny r1 p1"},
	} {
		t.Run(name, func(t *testing.T) {
			state := "denied"
			if strings.Contains(tc.body, "approve") {
				state = "approved"
			}
			out, calls := conversationAPI(t, map[string][]string{
				"POST " + conversationMessages:          {`{"seq":1,"role":"user","state":"working","run_id":"r1"}`},
				"GET /v1/agent-conversations/c1/stream": {stream, rest},
				"POST /v1/agent-runs/r1/approvals/p1":   {`{"id":"p1","run_id":"r1","state":"` + state + `"}`},
			})
			var said bytes.Buffer
			oldIn, oldTTY := osStdin, testOnlyTTY
			osStdin, testOnlyTTY, osStderr = strings.NewReader(tc.input), &tc.tty, &said
			t.Cleanup(func() { osStdin, testOnlyTTY = oldIn, oldTTY })
			if code := cmdAgentConversations([]string{"send", "c1", "hi"}); code != 0 {
				t.Fatalf("exit %d: %s", code, &said)
			}
			if !strings.Contains(said.String(), tc.says) || strings.Count(said.String(), "waits for your approval") != 1 || !strings.Contains(said.String(), "https://a.example") {
				t.Errorf("said %s", &said)
			}
			decided := ""
			for _, call := range *calls {
				if body, ok := strings.CutPrefix(call, "POST /v1/agent-runs/r1/approvals/p1 "); ok {
					decided += body
				}
			}
			if decided != tc.body {
				t.Errorf("decided %q, want %q", decided, tc.body)
			}
			if got := out.String(); !strings.HasSuffix(got, "Hm.\n\nWhich?\n  1. A\n  2. B\n") || strings.Contains(got, "Browsing (web_fetch)…") != tc.tty {
				t.Errorf("printed %q", got)
			}
		})
	}
}

// adr: 20261224213000 amendment 5 — a question about a call that no longer
// waits does not hold the reply back, though nobody answers it.
func TestAgentConversationApprovalEndsElsewhere(t *testing.T) {
	out, _ := conversationAPI(t, map[string][]string{
		"POST " + conversationMessages: {`{"seq":1,"role":"user","state":"working","run_id":"r1"}`},
		"GET /v1/agent-conversations/c1/stream": {sse("message", 1, `{"seq":1,"role":"user","state":"working","run_id":"r1"}`) +
			sse("approvals", 0, `{"items":[{"id":"p1","run_id":"r1","tool":"web_fetch"}]}`) +
			sse("draft", 0, `{"run_id":"r1","text":"Hm","reset":true}`) +
			sse("approvals", 0, `{"items":[]}`) + sse("message", 2, `{"seq":2,"role":"assistant","state":"done","content":"Hm.","reply_to":1}`)},
	})
	var said bytes.Buffer
	in, typed := io.Pipe()
	tty, oldIn, oldTTY := true, osStdin, testOnlyTTY
	osStdin, testOnlyTTY, osStderr = in, &tty, &said
	t.Cleanup(func() { _ = typed.Close(); osStdin, testOnlyTTY = oldIn, oldTTY })
	if code := cmdAgentConversations([]string{"send", "c1", "hi"}); code != 0 {
		t.Fatalf("exit %d: %s", code, &said)
	}
	if !strings.Contains(said.String(), "decided elsewhere") || out.String() != "Hm.\n" {
		t.Errorf("said %s\nprinted %q", &said, out)
	}
}

// A line that was being typed for one call must not decide the next one.
func TestAgentApprovalAnswerForAnotherCall(t *testing.T) {
	_, calls := conversationAPI(t, map[string][]string{"POST /v1/agent-runs/r1/approvals/p2": {`{"id":"p2","run_id":"r1","state":"approved"}`}})
	client, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	in, typed := io.Pipe()
	oldIn := osStdin
	osStdin = in
	t.Cleanup(func() { _ = typed.Close(); osStdin = oldIn })
	approvals := agentTurnApprovals{client: client, ask: true, answers: make(chan agentApprovalAnswer, 1)}
	approvals.show("r1", []api.AgentRunApproval{{ID: "p1", RunID: "r1"}})
	approvals.show("r1", []api.AgentRunApproval{{ID: "p2", RunID: "r1"}})
	for i, want := range []int{0, 1} {
		_, _ = io.WriteString(typed, "y\n")
		approvals.answer(t.Context(), <-approvals.answers)
		if len(*calls) != want {
			t.Fatalf("answer %d: calls %v", i+1, *calls)
		}
	}
}

// adr: 20261224213000 — amendment 6: files go up before their message, a new
// conversation starts without it, and a download never leaves its folder.
func TestAgentConversationFileCommands(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("a b.txt", []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	const reply = `{"seq":2,"role":"assistant","state":"done","content":"ok","reply_to":1,"files":[{"name":"out/r.csv","size":3}]}`
	out, calls := conversationAPI(t, map[string][]string{
		"POST /v1/agents/support/conversations":                     {`{"id":"c1","agent":"support"}`},
		"POST /v1/agent-conversations/c1/files":                     {`{"id":"f1","name":"a b.txt","size":5}`},
		"POST " + conversationMessages:                              {`{"seq":1,"role":"user","state":"queued"}`},
		"GET /v1/agent-conversations/c1/stream":                     {sse("message", 2, reply)},
		"GET /v1/agent-conversations/c1/messages/2/files/out/r.csv": {"1,2"},
	})
	if code := cmdAgentConversations([]string{"start", "support", "hi", "--file", "a b.txt"}); code != 0 {
		t.Fatalf("start: exit %d", code)
	}
	want := []string{"POST /v1/agents/support/conversations {}", "POST /v1/agent-conversations/c1/files?name=a+b.txt hello",
		"POST " + conversationMessages + ` {"content":"hi","files":["f1"]}`}
	if len(*calls) < 3 || strings.Join((*calls)[:3], "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(*calls, "\n"))
	}
	get := []string{"file-get", "c1", "2", "out/r.csv"}
	if code := cmdAgentConversations(get); code != 0 {
		t.Fatalf("file get: exit %d", code)
	}
	if got, err := os.ReadFile("r.csv"); err != nil || string(got) != "1,2" {
		t.Errorf("saved %q %v", got, err)
	}
	if code := cmdAgentConversations(get); code != 1 {
		t.Errorf("a file that exists was replaced: exit %d", code)
	}
	out.Reset()
	if code := cmdAgentConversations(append(get, "--output", "-")); code != 0 || out.String() != "1,2" {
		t.Errorf("exit %d, printed %q", code, out)
	}
	if code := cmdAgentConversations([]string{"send", "c1", "hi", "--file", "a b.txt", "--file", "./a b.txt"}); code != 1 {
		t.Error("two files of one name were sent")
	}
}
