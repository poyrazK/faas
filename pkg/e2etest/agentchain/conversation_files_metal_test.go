//go:build metal

// adr: 20261224213000 — amendment 6: the files a user sends reach the VM of
// each turn, up to the most one turn may get, and a conversation's model
// budget stops its turns.
package agentchain_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

const (
	// filesHarness answers with the digest of every file the user sent, and
	// whether its prompt names them all. It writes the answer to a file too.
	filesHarness = `const fs=require("fs"),c=require("crypto"),d="/input/files",seen={};let named=true;const prompt=fs.readFileSync("/input/prompt.txt","utf8");` +
		`for(const f of fs.existsSync(d)?fs.readdirSync(d,{recursive:true}):[]){const p=d+"/"+f;if(!fs.statSync(p).isFile())continue;` +
		`seen[f]=c.createHash("sha256").update(fs.readFileSync(p)).digest("hex");named=named&&prompt.includes(p)}` +
		`fs.mkdirSync("/work/output",{recursive:true});const reply=JSON.stringify({seen,named});` +
		`fs.writeFileSync("/work/output/seen.json",reply);fs.writeFileSync("/work/output/result.json",JSON.stringify({reply}))`
	// callHarness calls the model once and fails when the platform refuses
	// the call; Anthropic's own 401 for the placeholder key is an answer.
	callHarness = `(async()=>{const r=await fetch(process.env.ANTHROPIC_BASE_URL+"/v1/messages",{method:"POST",headers:{"content-type":"application/json",` +
		`"anthropic-version":"2023-06-01","x-api-key":"relay"},body:JSON.stringify({model:"claude-haiku-4-5",max_tokens:1000,messages:[{role:"user",content:"ping"}]})});` +
		`console.log(r.status,await r.text());if(r.status!==401)process.exit(1);const fs=require("fs");fs.mkdirSync("/work/output",{recursive:true});` +
		`fs.writeFileSync("/work/output/result.json",JSON.stringify({reply:"called"}))})()`
)

func TestMetalAgentConversationFiles(t *testing.T) {
	ctx := context.Background()
	c := startWorkspaceChain(t, nil, "FAAS_AGENTD_OUTPUT_FILES=1")
	for _, flag := range []string{platformflags.CapabilityFlagKey("agent-conversations"), platformflags.AgentConversationTurns, platformflags.AgentConversationFiles} {
		releaseFlag(t, ctx, c.pool, flag)
	}
	for name, script := range map[string]string{"files": filesHarness, "calls": callHarness} {
		c.client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: name, AgentVersionSpec: api.AgentVersionSpec{
			Harness: api.AgentHarness{Preset: "claude-code", Run: []string{"node", "-e", script}}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
			Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000}}, nil)
	}
	t.Run("files", func(t *testing.T) {
		client := c.client
		client.t = t
		client.conversationFiles()
	})
	t.Run("budget", func(t *testing.T) {
		client := c.client
		client.t = t
		client.conversationBudget()
	})
}

func (c apiClient) conversationFiles() {
	c.t.Helper()
	conv, events := c.startConversation(api.CreateAgentConversationRequest{})
	// The largest start message there is: every file at once, all bytes used.
	random := rand.NewChaCha8([32]byte{6})
	sent, first := map[string]string{}, []string{}
	var content []byte
	for i := range api.AgentConversationMessageFilesMax {
		content = make([]byte, api.AgentConversationTurnFileBytesMax/api.AgentConversationMessageFilesMax)
		_, _ = random.Read(content)
		name := fmt.Sprintf("scan %d.bin", i)
		first = append(first, c.upload(conv, name, content))
		sent["1/"+name] = digest(content)
	}
	reply := c.say(conv, events, "look at these", first...)
	c.requireSeen(reply, sent, len(sent))
	if got := c.raw(http.MethodGet, conv+fmt.Sprintf("/messages/1/files/%s", url.PathEscape(fmt.Sprintf("scan %d.bin", len(first)-1))), nil, http.StatusOK); !bytes.Equal(got, content) {
		c.t.Errorf("a sent file came back as %d other bytes", len(got))
	}
	// The reply is the same JSON, but redaction has written it anew.
	var file, said any
	if got := c.raw(http.MethodGet, conv+fmt.Sprintf("/messages/%d/files/seen.json", reply.Seq), nil, http.StatusOK); json.Unmarshal(got, &file) != nil ||
		json.Unmarshal([]byte(reply.Content), &said) != nil || !reflect.DeepEqual(file, said) {
		c.t.Errorf("the agent's file is %s, want %s", got, reply.Content)
	}

	c.requireSeen(c.say(conv, events, "and again"), sent, len(sent)) // a later turn has them too

	// A new file takes room, so the oldest one that does not fit is left out.
	small := []byte("new")
	id := c.upload(conv, "small.txt", small)
	sent["5/small.txt"] = digest(small)
	reply = c.say(conv, events, "one more", id)
	if seen := c.requireSeen(reply, sent, len(sent)-1); seen["5/small.txt"] == "" {
		c.t.Errorf("the message's own file is missing: %v", seen)
	}
}

// requireSeen checks that a turn got n of the files sent, each whole and
// named in its prompt.
func (c apiClient) requireSeen(reply api.AgentConversationMessage, sent map[string]string, n int) map[string]string {
	c.t.Helper()
	var got struct {
		Seen  map[string]string
		Named bool
	}
	if err := json.Unmarshal([]byte(reply.Content), &got); err != nil || reply.State != api.AgentMessageDone {
		c.t.Fatalf("reply %+v error %+v: %v; outputs %+v", reply, reply.Error, err, c.outputs(reply.RunID))
	}
	want := maps.Clone(sent)
	maps.DeleteFunc(want, func(name, _ string) bool { return got.Seen[name] == "" })
	if len(got.Seen) != n || !maps.Equal(got.Seen, want) || !got.Named {
		c.t.Errorf("message %d: the turn got %v (named in the prompt: %v), want %d of %v", reply.ReplyTo, got.Seen, got.Named, n, sent)
	}
	return got.Seen
}

func (c apiClient) conversationBudget() {
	c.t.Helper()
	conv, events := c.startConversation(api.CreateAgentConversationRequest{AIBudgetMillicents: 1})
	reply := c.say(conv, events, "call the model")
	if reply.State != api.AgentMessageFailed || reply.Error == nil || reply.Error.Code != api.AgentOutcomeBudgetExhausted {
		c.t.Fatalf("a call that does not fit the budget: %+v error %+v; outputs %+v", reply, reply.Error, c.outputs(reply.RunID))
	}
	refused := c.raw(http.MethodPost, conv+"/messages", []byte(`{"content":"again"}`), http.StatusConflict)
	if !bytes.Contains(refused, []byte(api.CodeAgentConversationBudgetReached)) {
		c.t.Errorf("refusal: %s", refused)
	}
	raised := int64(100_000)
	c.do(http.MethodPatch, conv, api.UpdateAgentConversationRequest{AIBudgetMillicents: &raised}, nil)
	if reply = c.say(conv, events, "again"); reply.State != api.AgentMessageDone || reply.Content != "called" {
		c.t.Errorf("after a raise: %+v error %+v; outputs %+v", reply, reply.Error, c.outputs(reply.RunID))
	}
}

// startConversation returns the conversation's path and its stream.
func (c apiClient) startConversation(req api.CreateAgentConversationRequest) (string, <-chan streamEvent) {
	c.t.Helper()
	agent := "files"
	if req.AIBudgetMillicents > 0 {
		agent = "calls"
	}
	var conv api.AgentConversation
	c.do(http.MethodPost, "/v1/agents/"+agent+"/conversations", req, &conv)
	return "/v1/agent-conversations/" + conv.ID, c.follow(conv.ID)
}

func (c apiClient) say(conv string, events <-chan streamEvent, content string, files ...string) api.AgentConversationMessage {
	c.t.Helper()
	at := time.Now()
	var sent api.AgentConversationMessage
	c.do(http.MethodPost, conv+"/messages", api.SendAgentMessageRequest{Content: content, Files: files}, &sent)
	var turn turnTimes
	reply := c.awaitReply(events, sent.Seq, at, &turn)
	c.t.Logf("%q: reply after %d ms, %s", content, turn.Total, reply.State)
	return reply
}

func (c apiClient) upload(conv, name string, content []byte) string {
	c.t.Helper()
	var file api.AgentConversationUpload
	if err := json.Unmarshal(c.raw(http.MethodPost, conv+"/files?name="+url.QueryEscape(name), content, http.StatusCreated), &file); err != nil {
		c.t.Fatal(err)
	}
	return file.ID
}

// raw sends body as it is and returns the response, which must have status want.
func (c apiClient) raw(method, path string, body []byte, want int) []byte {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		c.t.Fatalf("%s %s = %d %.300s: %v, want %d", method, path, res.StatusCode, got, err, want)
	}
	return got
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
