package journeys

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Conversations with a hosted agent (ADR-20261224213000) against a deployed
// Gregale: turns that see what was said before, messages that wait, a web
// page's token, stop and delete.
//
// The agent is the codex preset with its command replaced by a script that
// answers with the message and how many earlier ones it was given, so no
// model runs. It also leaves a line in a file each turn, and counts them when
// asked for "files"; asked to "read", it answers with the file it was sent and
// makes one of its own. Live drafts come from a model's stream and are not covered.

// agentEchoScript is one turn: `python3 -c SCRIPT PROMPT`. Earlier messages
// are JSON lines before the message itself. {prompt} must not appear here.
const agentEchoScript = `
import glob, json, os, sys, time
lines = sys.argv[1].splitlines()
said = [l for l in lines if l.startswith("{") and '"role"' in l]
if lines[-1] == "sleep":
    time.sleep(240)
kept = len(open("/work/turns.txt").readlines()) if os.path.exists("/work/turns.txt") else 0
with open("/work/turns.txt", "a") as f:
    f.write("a turn\n")
reply = "heard %s after %d" % (lines[-1], len(said))
if lines[-1] == "files":
    reply = "files of %d turns" % kept
os.makedirs("/work/output", exist_ok=True)
if "read" in lines: # the paths of the files follow the message
    reply = "read " + " ".join(open(p).read() for p in glob.glob("/input/files/*/note.txt"))
    open("/work/output/answer.txt", "w").write("an answer")
with open("/work/output/result.json", "w") as f:
    json.dump({"reply": reply}, f)
`

const chatOrigin = "https://chat.example.com"

type agentConversationJourney struct {
	agentToolsJourney
	id    string
	token string
}

type conversationMessage struct {
	Seq     int64  `json:"seq"`
	Role    string `json:"role"`
	State   string `json:"state"`
	Content string `json:"content"`
	ReplyTo int64  `json:"reply_to"`
	Files   []struct {
		Name string `json:"name"`
	} `json:"files"`
}

// TestAgentConversations is a product that chats with its hosted agent, from
// its backend and from a web page.
func TestAgentConversations(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentConversationJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("chat")}}
	j.available(t)
	j.conversationsReleased(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	s := newStory(t)
	s.step("start", j.start)
	s.step("turns_remember", j.turnsRemember)
	s.step("browser_token", j.browserToken)
	s.check("browser_chat", j.browserChat)
	s.check("token_limits", j.tokenLimits)
	s.check("files_stay", j.filesStay)
	s.check("retry", j.retry)
	s.check("agent_version", j.agentVersion)
	s.check("reply_webhook", j.replyWebhook)
	s.check("stop", j.stop)
	s.check("budget", j.budget)
	s.check("sends_files", j.sendsFiles) // last: later prompts name the file too
	s.step("delete", j.delete)
}

// conversationsReleased asks the API itself: the public feature list never
// names an internal capability, whatever its flag says for this account.
func (j *agentConversationJourney) conversationsReleased(t *testing.T) {
	t.Helper()
	switch r := j.tg.apiCall(http.MethodGet, "/v1/agent-conversations", nil, j.key); r.status {
	case http.StatusOK:
	case http.StatusNotFound:
		t.Skip("the agent-conversations capability is not released to this account")
	default:
		t.Fatalf("GET /v1/agent-conversations: %s", r)
	}
}

func (j *agentConversationJourney) call(t *testing.T, method, path string, body any, want int) map[string]any {
	t.Helper()
	r := j.tg.apiCall(method, path, body, j.key)
	if r.err != nil || r.status != want {
		t.Fatalf("%s %s: want %d: %s", method, path, want, r)
	}
	if want == http.StatusNoContent {
		return nil
	}
	return jsonBody(t, r)
}

func (j *agentConversationJourney) start(t *testing.T) {
	j.tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name, nil, j.key) // from a failed run
	j.call(t, http.MethodPost, "/v1/agents", map[string]any{
		"name": j.name, "prompt_template": "Chat.", "timeout_sec": agentToolsTimeoutSec, "capability_policy": map[string]any{},
		"harness": map[string]any{"preset": "codex", "run": []string{"python3", "-c", agentEchoScript, "{prompt}"}},
	}, http.StatusCreated)
	j.created = true
	r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/conversations", map[string]any{"message": map[string]any{"content": "one"}}, j.key)
	if strings.Contains(string(r.body), "agent_conversations_unavailable") {
		t.Skip("conversations are switched off on this target")
	}
	if r.status != http.StatusCreated {
		t.Fatalf("start a conversation: %s", r)
	}
	got := jsonBody(t, r)
	if j.id = str(got, "id"); j.id == "" || str(got, "state") != "working" {
		t.Fatalf("conversation: %s", compact(got))
	}
}

func (j *agentConversationJourney) path(rest string) string {
	return "/v1/agent-conversations/" + j.id + rest
}

func (j *agentConversationJourney) send(t *testing.T, content string) int64 {
	t.Helper()
	return int64(num(j.call(t, http.MethodPost, j.path("/messages"), map[string]any{"content": content}, http.StatusAccepted), "seq"))
}

// reply waits for the answer to message seq.
func (j *agentConversationJourney) reply(t *testing.T, seq int64) conversationMessage {
	t.Helper()
	var reply conversationMessage
	eventually(t, fmt.Sprintf("the reply to message %d", seq), agentToolsRunWait, 3*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, j.path("/messages?limit=100"), nil, j.key)
		var page struct {
			Items []conversationMessage `json:"items"`
		}
		_ = json.Unmarshal(r.body, &page)
		for _, m := range page.Items {
			if m.Role == "assistant" && m.ReplyTo == seq {
				reply = m
				return true, ""
			}
		}
		return false, tail(string(r.body), 1500)
	})
	return reply
}

// turnsRemember sends the second message while the first turn runs: it waits,
// and its turn is given the first message and its reply.
func (j *agentConversationJourney) turnsRemember(t *testing.T) {
	second := j.send(t, "two")
	for seq, want := range map[int64]string{1: "heard one after 0", second: "heard two after 2"} {
		if got := j.reply(t, seq); got.State != "done" || got.Content != want {
			t.Fatalf("reply to %d: %+v, want %q", seq, got, want)
		}
	}
}

func (j *agentConversationJourney) browserToken(t *testing.T) {
	j.token = str(j.call(t, http.MethodPost, j.path("/tokens"), map[string]any{"allowed_origins": []string{chatOrigin}, "max_messages": 1}, http.StatusCreated), "token")
	if !strings.HasPrefix(j.token, "gcv_") {
		t.Fatal("no token came back")
	}
}

// chat is a web page's request; it returns the status.
func (j *agentConversationJourney) chat(ctx context.Context, t *testing.T, method, rest, body, origin string) int {
	t.Helper()
	resp := j.open(ctx, t, method, rest, body, origin)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func (j *agentConversationJourney) open(ctx context.Context, t *testing.T, method, rest, body, origin string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, j.tg.api+"/v1/agent-chat"+rest, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+j.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// browserChat follows the stream while it sends, and sees the reply arrive.
func (j *agentConversationJourney) browserChat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), agentToolsRunWait)
	defer cancel()
	stream := j.open(ctx, t, http.MethodGet, "/stream?after=4", "", chatOrigin)
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Access-Control-Allow-Origin") != chatOrigin {
		t.Fatalf("stream: %d, allowed origin %q", stream.StatusCode, stream.Header.Get("Access-Control-Allow-Origin"))
	}
	sentAt := time.Now()
	if sent := j.chat(ctx, t, http.MethodPost, "/messages", `{"content":"three"}`, chatOrigin); sent != http.StatusAccepted {
		t.Fatalf("send from a page: %d", sent)
	}
	var seen strings.Builder
	for lines := bufio.NewScanner(stream.Body); lines.Scan(); {
		seen.WriteString(lines.Text() + "\n")
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		var m conversationMessage
		if !ok || json.Unmarshal([]byte(data), &m) != nil || m.Role != "assistant" {
			continue
		}
		if m.Content != "heard three after 4" || strings.Contains(seen.String(), "run_id") {
			t.Fatalf("the page saw:\n%s", tail(seen.String(), 1500))
		}
		t.Logf("message to reply on the page: %s (no model time)", time.Since(sentAt).Round(10*time.Millisecond))
		return
	}
	t.Fatalf("the stream ended without a reply:\n%s", tail(seen.String(), 1500))
}

func (j *agentConversationJourney) tokenLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if got := j.chat(ctx, t, http.MethodPost, "/messages", `{"content":"four"}`, chatOrigin); got != http.StatusForbidden {
		t.Errorf("a spent token sent a message: %d", got)
	}
	if got := j.chat(ctx, t, http.MethodGet, "", "", "https://other.example.com"); got != http.StatusForbidden {
		t.Errorf("another site used the token: %d", got)
	}
	j.call(t, http.MethodDelete, j.path("/tokens"), nil, http.StatusNoContent)
	if got := j.chat(ctx, t, http.MethodGet, "", "", chatOrigin); got != http.StatusUnauthorized {
		t.Errorf("a revoked token works: %d", got)
	}
}

// filesStay: a turn finds the files the three turns before it left
// (FAAS_AGENTD_RUN_WORKSPACES).
func (j *agentConversationJourney) filesStay(t *testing.T) {
	if got := j.reply(t, j.send(t, "files")); got.State != "done" || got.Content != "files of 3 turns" {
		t.Fatalf("%+v, want the files of 3 turns", got)
	}
}

// retry asks for another answer: its turn finds the files as they were before
// the turn it replaces, and the old answer is gone.
func (j *agentConversationJourney) retry(t *testing.T) {
	first := j.send(t, "files")
	before := j.reply(t, first)
	r := j.tg.apiCall(http.MethodPost, j.path("/messages"), map[string]any{"replaces": first}, j.key)
	if r.status == http.StatusBadRequest && strings.Contains(string(r.body), "replaces") {
		t.Skip("messages cannot be replaced on this release")
	}
	if r.status != http.StatusAccepted {
		t.Fatalf("replace message %d: %s", first, r)
	}
	if got := j.reply(t, int64(num(jsonBody(t, r), "seq"))); got.State != "done" || got.Content != before.Content {
		t.Fatalf("%+v, want %q again", got, before.Content)
	}
	list := j.tg.apiCall(http.MethodGet, j.path("/messages?limit=100"), nil, j.key)
	var page struct {
		Items []conversationMessage `json:"items"`
	}
	if err := json.Unmarshal(list.body, &page); err != nil {
		t.Fatalf("list the messages: %s", list)
	}
	for _, m := range page.Items {
		if m.Seq == first || m.ReplyTo == first {
			t.Errorf("message %d is still listed", m.Seq)
		}
	}
}

// agentVersion moves the conversation to the version a new one would get,
// which is the only one here.
func (j *agentConversationJourney) agentVersion(t *testing.T) {
	r := j.tg.apiCall(http.MethodPatch, j.path(""), map[string]any{"agent_version": 0}, j.key)
	if r.status == http.StatusBadRequest && strings.Contains(string(r.body), "agent_version") {
		t.Skip("a conversation cannot change its agent version on this release")
	}
	if got := jsonBody(t, r); r.status != http.StatusOK || num(got, "agent_version") != 1 {
		t.Fatalf("move to the current version: %s", r)
	}
}

// replyWebhook: an account receiver hears of a reply. It answers 404; the
// delivery is what counts.
func (j *agentConversationJourney) replyWebhook(t *testing.T) {
	const hooks, event = "/v1/account/release-webhooks", "agent_conversation.replied"
	secret := uuid.NewString()
	j.tg.addSensitive(secret)
	r := j.tg.apiCall(http.MethodPost, hooks, map[string]any{"target_url": j.tg.api + "/e2e-agent-conversations", "webhook_secret": secret,
		"event_filter": []string{event}}, j.tg.token)
	if r.status == http.StatusBadRequest && strings.Contains(string(r.body), "is not an account event") {
		t.Skip("conversation events are not released on this target")
	}
	hook := str(jsonBody(t, r), "id")
	if r.status != http.StatusCreated || hook == "" {
		t.Fatalf("add the webhook: %s", r)
	}
	t.Cleanup(func() {
		if r := j.tg.apiCall(http.MethodDelete, hooks+"/"+hook, nil, j.tg.token); r.status/100 != 2 {
			t.Errorf("delete the webhook: %s", r)
		}
	})
	j.reply(t, j.send(t, "tell my backend"))
	eventually(t, "the reply's event was sent", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, hooks+"/"+hook+"/deliveries", nil, j.tg.token)
		return r.status == http.StatusOK && strings.Contains(string(r.body), event), r.String()
	})
}

func (j *agentConversationJourney) stop(t *testing.T) {
	seq := j.send(t, "sleep")
	j.call(t, http.MethodPost, j.path("/stop"), nil, http.StatusOK)
	if got := j.reply(t, seq); got.State != "cancelled" {
		t.Fatalf("stopped turn: %+v", got)
	}
}

// budget: the conversation says what its limit is and what it cost; no model
// ran, so the limit is never reached.
func (j *agentConversationJourney) budget(t *testing.T) {
	for _, want := range []float64{100000, 0} {
		got := j.call(t, http.MethodPatch, j.path(""), map[string]any{"ai_budget_millicents": want}, http.StatusOK)
		if num(got, "ai_budget_millicents") != want || num(got, "ai_spent_millicents") != 0 {
			t.Fatalf("budget %v: %s", want, compact(got))
		}
	}
}

// sendsFiles: the agent reads a file sent with a message, and the one it
// makes comes back with its reply.
func (j *agentConversationJourney) sendsFiles(t *testing.T) {
	const content = "from the user"
	status, body := j.file(t, http.MethodPost, "/files?name=note.txt", content)
	if strings.Contains(body, "agent_conversations_unavailable") {
		t.Skip("files in conversations are switched off on this target")
	}
	var up struct {
		ID string `json:"id"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(body), &up) != nil || up.ID == "" {
		t.Fatalf("upload: %d %s", status, body)
	}
	sent := j.call(t, http.MethodPost, j.path("/messages"), map[string]any{"content": "read", "files": []string{up.ID}}, http.StatusAccepted)
	got := j.reply(t, int64(num(sent, "seq")))
	if got.State != "done" || got.Content != "read "+content {
		t.Fatalf("reply %+v", got)
	}
	found := false
	for _, f := range got.Files {
		found = found || f.Name == "answer.txt"
	}
	if !found {
		t.Fatalf("the reply lists no answer.txt: %+v", got)
	}
	if status, body := j.file(t, http.MethodGet, fmt.Sprintf("/messages/%d/files/answer.txt", got.Seq), ""); status != http.StatusOK || body != "an answer" {
		t.Errorf("the agent's file: %d %q", status, body)
	}
}

func (j *agentConversationJourney) file(t *testing.T, method, rest, body string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, j.tg.api+j.path(rest), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(got)
}

func (j *agentConversationJourney) delete(t *testing.T) {
	j.call(t, http.MethodDelete, j.path(""), nil, http.StatusNoContent)
	if r := j.tg.apiCall(http.MethodGet, j.path(""), nil, j.key); r.status != http.StatusNotFound {
		t.Fatalf("a deleted conversation: %s", r)
	}
}
