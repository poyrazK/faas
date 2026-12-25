//go:build metal

// adr: 20261224213000 — a conversation's turns through the whole chain, each
// in a fresh VM, and how long a person waits for one: from sending a message
// until its reply is saved, and where that time goes.
package agentchain_test

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// echoHarness answers at once with its message and how many turns its
// workspace has seen, so a turn's time is the platform's alone.
const echoHarness = `const fs=require("fs");fs.appendFileSync("/work/turns","x");fs.mkdirSync("/work/output",{recursive:true});` +
	`fs.writeFileSync("/work/output/result.json",JSON.stringify({reply:fs.readFileSync("/input/prompt.txt","utf8").trim().split("\n").pop()+` +
	`" "+fs.readFileSync("/work/turns","utf8").length}))`

// startupProbe times Claude Code's own start in one VM, with and without its
// optional startup traffic, and prints the longest waits in its debug log.
const startupProbe = `const {spawnSync}=require("child_process"),fs=require("fs");
const run=(name,args,env)=>{const at=Date.now();spawnSync("claude",args,{env:{...process.env,...env},input:"",timeout:60000});console.log("PROBE",name,Date.now()-at,"ms")};
const quiet={CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:"1"};
run("version, cold",["--version"]);run("version, warm",["--version"]);
run("default",["-p","hi","--debug-file","/tmp/default.log"]);
run("quiet",["-p","hi","--debug-file","/tmp/quiet.log"],quiet);
run("default again",["-p","hi"]);run("quiet again",["-p","hi"],quiet);
for(const name of ["default","quiet"]){let last=0,before="";const gaps=[];
let text="";try{text=fs.readFileSync("/tmp/"+name+".log","utf8")}catch(e){console.log("PROBE no log",e.code)}
for(const line of text.split("\n")){const at=Date.parse(line.slice(0,24));if(!at)continue;if(last&&at-last>=200)gaps.push([at-last,before.slice(0,160),line.slice(0,160)]);last=at;before=line}
gaps.sort((a,b)=>b[0]-a[0]);for(const g of gaps.slice(0,5))console.log("PROBE gap",name,g[0],"ms\n  after ",g[1],"\n  before",g[2])}
fs.mkdirSync("/work/output",{recursive:true});fs.writeFileSync("/work/output/result.json",JSON.stringify({reply:"ok"}))`

// turnTimes is one turn, in milliseconds. Total is what the client waits;
// queue, start, run and finish are its parts by the run's own clock.
type turnTimes struct {
	Agent      string `json:"agent"`
	Turn       int    `json:"turn"`
	Total      int64  `json:"total_ms"`
	FirstDraft int64  `json:"first_draft_ms,omitempty"` // live text; 0: none
	Queue      int64  `json:"queue_ms"`                 // sent until agentd claims the run
	Start      int64  `json:"start_ms"`                 // claimed until a node has taken it
	Boot       int64  `json:"boot_ms"`                  // part of Run: until Firecracker has started the VM
	Run        int64  `json:"run_ms"`                   // the guest's boot, the workspace, the harness, and saving what it left
	Finish     int64  `json:"finish_ms"`                // finished until the client's stream has the reply
	State      string `json:"state"`
	reply      string
}

func TestMetalAgentConversationTurns(t *testing.T) {
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init) and FAAS_TEST_KERNEL; " +
			"FAAS_E2E_ANTHROPIC_API_KEY also talks to Claude")
	}
	key := os.Getenv("FAAS_E2E_ANTHROPIC_API_KEY")
	_ = os.Unsetenv("FAAS_E2E_ANTHROPIC_API_KEY") // the daemons inherit the environment
	turns := 6
	if n, err := strconv.Atoi(os.Getenv("FAAS_E2E_CONVERSATION_TURNS")); err == nil && n > 1 {
		turns = n
	}
	ctx := context.Background()
	storageRoot := moveStorage(t)
	admitAgentBase(t, ctx, base)
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd|e2etest.Outboundd,
		"FAAS_STORAGE_ROOT="+storageRoot, "FAAS_AI_GATEWAY_ENABLED=1", "FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local",
		"FAAS_VMMD_AGENT_RUNS=1", "FAAS_AGENTD_RUN_WORKSPACES=1", "FAAS_SCHEDD_AGENT_RUN_BASE_KEY="+base,
		"FAAS_SCHEDD_AGENT_RUN_LAYER_KEY="+agentLayer(t, t.TempDir()))
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	}()
	for _, flag := range []string{platformflags.AgentRunWorkspaces, platformflags.CapabilityFlagKey("agent-conversations"), platformflags.AgentConversationTurns} {
		releaseFlag(t, ctx, pool, flag)
	}
	client := apiClient{t: t, base: h.APIDURL, token: h.SeedAccount(ctx, api.PlanPro, "conversations")}

	var integration api.OutboundIntegrationOffer
	client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential",
		api.PutOutboundCredentialRequest{Authorization: cmp.Or(key, "sk-ant-e2e-placeholder")}, nil)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)
	for name, run := range map[string][]string{"echo": {"node", "-e", echoHarness}, "claude": nil, "startup": {"node", "-e", startupProbe}} {
		client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: name, AgentVersionSpec: api.AgentVersionSpec{
			Harness: api.AgentHarness{Preset: "claude-code", Run: run}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
			Integrations: map[string]string{"anthropic": integration.ID}, AIBudgetMillicents: 50_000}}, nil)
	}

	t.Run("platform", func(t *testing.T) {
		client := client
		client.t = t
		var all []turnTimes
		for i, got := range client.converse("echo", turns, func(i int) string { return fmt.Sprintf("message-%d", i) }) {
			if want := fmt.Sprintf("message-%d %d", i+1, i+1); got.State != api.AgentMessageDone || got.reply != want {
				t.Fatalf("turn %d: %s %q, want %q: the workspace did not carry over", i+1, got.State, got.reply, want)
			}
			all = append(all, got)
		}
		logTurns(t, all)
	})

	t.Run("startup", func(t *testing.T) {
		client := client
		client.t = t
		client.converse("startup", 2, func(int) string { return "go" })
	})

	t.Run("claude", func(t *testing.T) {
		client := client
		client.t = t
		// Without a key Anthropic refuses every call and the turns fail, but
		// they still time Claude Code's own start and resume.
		got := client.converse("claude", turns, func(i int) string {
			switch i {
			case 1:
				return "Remember the word heron. Reply with only: ok"
			case turns:
				return "Which word did I ask you to remember? Reply with only that word."
			}
			return fmt.Sprintf("What is %d plus %d? Reply with only the number.", i, i)
		})
		logTurns(t, got)
		if key == "" {
			return
		}
		for i, turn := range got {
			if turn.State != api.AgentMessageDone {
				t.Errorf("turn %d %s: %q", i+1, turn.State, turn.reply)
			}
		}
		if last := got[len(got)-1].reply; !strings.Contains(strings.ToLower(last), "heron") {
			t.Errorf("the last turn does not remember the first: %q", last)
		}
	})
}

// converse holds one conversation, sending each message when the last one's
// reply is in.
func (c apiClient) converse(agent string, turns int, message func(turn int) string) []turnTimes {
	c.t.Helper()
	var conv api.AgentConversation
	c.do(http.MethodPost, "/v1/agents/"+agent+"/conversations", api.CreateAgentConversationRequest{}, &conv)
	events := c.follow(conv.ID)
	out := make([]turnTimes, 0, turns)
	for i := 1; i <= turns; i++ {
		var sent api.AgentConversationMessage
		at := time.Now()
		c.do(http.MethodPost, "/v1/agent-conversations/"+conv.ID+"/messages", api.SendAgentMessageRequest{Content: message(i)}, &sent)
		turn := turnTimes{Agent: agent, Turn: i}
		reply := c.awaitReply(events, sent.Seq, at, &turn)
		var run api.AgentRun
		c.do(http.MethodGet, "/v1/agent-runs/"+reply.RunID, nil, &run)
		c.addRun(&turn, run, at)
		turn.State, turn.reply = reply.State, reply.Content
		if i == 2 {
			c.logTimeline(agent, run)
		}
		out = append(out, turn)
	}
	return out
}

// logTimeline prints when each step of a run happened, counted from when a
// node took it, and what the harness printed.
func (c apiClient) logTimeline(agent string, run api.AgentRun) {
	c.t.Helper()
	var page api.AgentRunEventList
	c.do(http.MethodGet, "/v1/agent-runs/"+run.ID+"/events", nil, &page)
	for _, e := range page.Items {
		c.t.Logf("TIMELINE %s %+d ms %s %s", agent, e.At.Sub(*run.RunningAt).Milliseconds(), e.Type, e.Data)
	}
	var out api.AgentRunOutputs
	c.do(http.MethodGet, "/v1/agent-runs/"+run.ID+"/outputs", nil, &out)
	c.t.Logf("TIMELINE %s %+d ms finished, outcome %+v, log %q", agent, run.FinishedAt.Sub(*run.RunningAt).Milliseconds(), run.Outcome, out.LogTail)
}

type streamEvent struct {
	kind string
	data []byte
	at   time.Time
}

// follow reads the conversation's stream until the test ends.
func (c apiClient) follow(id string) <-chan streamEvent {
	c.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/agent-conversations/"+id+"/stream", nil)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		c.t.Fatalf("stream = %d", res.StatusCode)
	}
	events := make(chan streamEvent, 256)
	go func() {
		defer close(events)
		defer func() { _ = res.Body.Close() }()
		lines, kind := bufio.NewScanner(res.Body), ""
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				kind = name
			} else if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				select {
				case events <- streamEvent{kind, []byte(data), time.Now()}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return events
}

func (c apiClient) awaitReply(events <-chan streamEvent, seq int64, sent time.Time, turn *turnTimes) api.AgentConversationMessage {
	c.t.Helper()
	timeout := time.After(6 * time.Minute)
	for {
		select {
		case <-timeout:
			c.t.Fatalf("message %d got no reply", seq)
		case e, ok := <-events:
			if !ok {
				c.t.Fatalf("the stream ended before the reply to %d", seq)
			}
			var draft api.AgentConversationDraft
			if e.kind == "draft" && turn.FirstDraft == 0 && json.Unmarshal(e.data, &draft) == nil && draft.Text != "" {
				turn.FirstDraft = e.at.Sub(sent).Milliseconds()
			}
			var m api.AgentConversationMessage
			if e.kind == "message" && json.Unmarshal(e.data, &m) == nil && m.ReplyTo == seq {
				turn.Total = e.at.Sub(sent).Milliseconds()
				return m
			}
		}
	}
}

func (c apiClient) addRun(turn *turnTimes, run api.AgentRun, sent time.Time) {
	c.t.Helper()
	if run.StartedAt == nil || run.RunningAt == nil || run.FinishedAt == nil {
		c.t.Fatalf("turn %d's run never ran: %+v outcome %+v", turn.Turn, run, run.Outcome)
	}
	turn.Queue = run.StartedAt.Sub(sent).Milliseconds()
	turn.Start = run.RunningAt.Sub(*run.StartedAt).Milliseconds()
	turn.Run = run.FinishedAt.Sub(*run.RunningAt).Milliseconds()
	turn.Finish = turn.Total - run.FinishedAt.Sub(sent).Milliseconds()
	if run.Usage != nil && run.Usage.BootMS != nil {
		turn.Boot = int64(*run.Usage.BootMS)
	}
}

// logTurns prints every turn, and the medians of the turns after the first,
// which restore a workspace.
func logTurns(t *testing.T, all []turnTimes) {
	t.Helper()
	median := func(of func(turnTimes) int64) int64 {
		var v []int64
		for _, turn := range all[1:] {
			v = append(v, of(turn))
		}
		slices.Sort(v)
		return v[len(v)/2]
	}
	for _, turn := range all {
		raw, err := json.Marshal(turn)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("TURN %s", raw)
	}
	t.Logf("MEDIAN %s after the first turn: total %d, first draft %d, queue %d, start %d (boot %d), run %d, finish %d ms", all[0].Agent,
		median(func(v turnTimes) int64 { return v.Total }), median(func(v turnTimes) int64 { return v.FirstDraft }),
		median(func(v turnTimes) int64 { return v.Queue }), median(func(v turnTimes) int64 { return v.Start }),
		median(func(v turnTimes) int64 { return v.Boot }), median(func(v turnTimes) int64 { return v.Run }),
		median(func(v turnTimes) int64 { return v.Finish }))
}
