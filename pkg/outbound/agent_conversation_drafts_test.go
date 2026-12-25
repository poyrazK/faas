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
	saves := make(chan string, 10)
	d := newConversationDraft(func(text string) { saves <- text })
	now := time.Unix(100, 0)
	d.now = func() time.Time { return now }
	next := func() string {
		t.Helper()
		select {
		case text := <-saves:
			d.busy <- struct{}{} // wait for the save to end
			<-d.busy
			return text
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was saved")
			return ""
		}
	}
	say := func(text string) {
		raw, _ := json.Marshal(text)
		event := fmt.Sprintf("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%s}}\n\n", raw)
		// An event may arrive in two reads.
		d.Write([]byte(event[:len(event)/2]))
		d.Write([]byte(event[len(event)/2:]))
	}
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
	d.Write([]byte(`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Bash"}}` + "\n\n"))
	say("Done")
	d.end()
	d.Close()
	if got := next(); !strings.HasSuffix(got, "now. \n\nDone") {
		t.Fatalf("last draft %q", got)
	}
	var none *conversationDraft
	none.Write([]byte("x"))
	none.end()
	none.Close()
}

// A stream that breaks off may end in half a secret.
func TestConversationDraftOfABrokenStream(t *testing.T) {
	saves := make(chan string, 1)
	d := newConversationDraft(func(text string) { saves <- text })
	d.saved = d.now()
	d.Write([]byte(`data: {"choices":[{"delta":{"content":"key sk-abc"}}]}` + "\n\n"))
	d.Close()
	if got := <-saves; got != "key " {
		t.Fatalf("saved %q", got)
	}
}
