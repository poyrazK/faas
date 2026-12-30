package outbound

// adr: 20261224213000

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAnswersMessage(t *testing.T) {
	message := "Fix the <b>\"login\"</b> page\nplease, für mich"
	body := func(tools, text string) []byte {
		quoted, _ := json.Marshal(text)
		// As JavaScript writes it.
		raw := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(quoted))
		return []byte(`{"model":"m",` + tools + `"messages":[{"role":"user","content":` + raw + `}]}`)
	}
	const tools = `"tools":[{"name":"Bash"}],`
	for name, tc := range map[string]struct {
		body []byte
		want bool
	}{
		"the agent's own call":      {body(tools, "Notes. "+message+" More notes."), true},
		"a title, without tools":    {body("", message), false},
		"no tools left":             {body(`"tools":[],`, message), false},
		"a subagent's other prompt": {body(tools, "Search the repository for login"), false},
		"not JSON":                  {[]byte("x"), false},
	} {
		if got := answersMessage(tc.body, message); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if answersMessage(body(tools, "x"), " ") {
		t.Error("an empty message matched")
	}
}

func TestConversationDraftFollowsTheAnswer(t *testing.T) {
	saves := make(chan turnDraft, 10)
	d := newConversationDraft(func(said turnDraft) { saves <- said })
	now := time.Unix(100, 0)
	d.now = func() time.Time { return now }
	save := func() turnDraft {
		t.Helper()
		select {
		case said := <-saves:
			d.busy <- struct{}{} // wait for the save to end
			<-d.busy
			return said
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was saved")
			return turnDraft{}
		}
	}
	next := func() string { t.Helper(); return save().text }
	say := func(text string) {
		raw, _ := json.Marshal(text)
		event := fmt.Sprintf("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%s}}\n\n", raw)
		// An event may arrive in two reads.
		d.Write([]byte(event[:len(event)/2]))
		d.Write([]byte(event[len(event)/2:]))
	}
	// A new model call ends what the one before it did.
	d.Write([]byte("event: message_start\n"))
	if got := save(); got != (turnDraft{}) {
		t.Fatalf("start %+v", got)
	}
	now = now.Add(draftFlushEvery)
	say("Looking at the key AKIAQQQQ")
	if got := next(); got != "Looking at the key " {
		t.Fatalf("first draft %q", got)
	}
	// Within the interval nothing is saved.
	say("QQQQQQQQQQQQ now. ")
	now = now.Add(draftFlushEvery)
	d.Write([]byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden"}}` + "\n\n"))
	if got := next(); strings.Contains(got, "AKIA") || strings.Contains(got, "hidden") || !strings.HasSuffix(got, "now. ") {
		t.Fatalf("second draft %q", got)
	}
	now = now.Add(draftFlushEvery)
	d.Write([]byte(`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Bash"}}` + "\n\n"))
	if got := save(); got.activity != "Bash" || !strings.HasSuffix(got.text, "now. \n\n") {
		t.Fatalf("a tool %+v", got)
	}
	say("Done")
	d.end()
	d.Close()
	if got := save(); !strings.HasSuffix(got.text, "now. \n\nDone") || got.activity != "" {
		t.Fatalf("last draft %+v", got)
	}
	var none *conversationDraft
	none.Write([]byte("x"))
	none.end()
	none.Close()
}

// A stream that breaks off may end in half a secret.
func TestConversationDraftOfABrokenStream(t *testing.T) {
	saves := make(chan string, 1)
	d := newConversationDraft(func(said turnDraft) { saves <- said.text })
	d.saved = d.now()
	d.Write([]byte(`data: {"choices":[{"delta":{"content":"key sk-abc"}}]}` + "\n\n"))
	d.Close()
	if got := <-saves; got != "key " {
		t.Fatalf("saved %q", got)
	}
}

// The model writes a tool's name, so it could hold anything.
func TestToolNameIsPlain(t *testing.T) {
	for name, want := range map[string]string{
		"mcp__gregale__gregale_browse": "mcp__gregale__gregale_browse", "Bash": "Bash", "acme.search:v2": "acme.search:v2",
		"": "", "run <b>": "tool", strings.Repeat("a", draftToolNameMaxBytes+1): "tool",
		"AKIA" + strings.Repeat("Q", 16): "tool",
	} {
		if got := toolName(name); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}
