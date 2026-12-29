package mcpmanagement

// adr: 20261225073835 slice 2
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// missionsAPI answers the mission routes with one ready task and records
// the last body sent to each path.
type missionsAPI struct{ sent map[string]string }

func (f *missionsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/v1/agent-missions")
	f.sent[r.Method+" "+path] = string(body)
	task := api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 7, Title: "Fix", State: "claimed"}}
	var out any
	switch r.Method + " " + path {
	case "POST /m1/claims":
		if strings.Contains(string(body), "role=none") {
			out = api.AgentMissionTaskClaimResponse{}
			break
		}
		out = api.AgentMissionTaskClaimResponse{Claim: &api.AgentMissionTaskHold{Task: task, Token: "mtask_t"}}
	case "GET /m1/tasks/7/messages":
		out = api.AgentMissionTaskMessageList{Messages: []api.AgentMissionTaskMessage{{Seq: 3, Task: 7, Kind: "answer", Body: "use main"}}}
	case "POST /m1/tasks/7/complete":
		task.State = "done"
		out = task.AgentMissionTask
	case "GET /m1/feed":
		out = api.AgentMissionFeed{MissionState: "open", Items: []api.AgentMissionFeedItem{}, Next: "4.2"}
	case "PUT /m1/tasks/7/files/report.md":
		out = api.AgentMissionFile{Task: 7, Name: "report.md", Bytes: int64(len(body)), Author: "fix-bot"}
	case "GET /m1/tasks/7/files/long.txt":
		_, _ = io.WriteString(w, longMissionFile)
		return
	case "GET /m1/tasks/7/files/shot.png":
		_, _ = io.WriteString(w, "\x89PNG\xff")
		return
	case "GET ":
		out = api.AgentMissionList{}
	default:
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(404)
		out = api.Problem{Status: 404, Code: "not_found", Title: "Not found"}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// longMissionFile has a two-byte character across the first page's end.
var longMissionFile = strings.Repeat("x", api.AgentMissionFileInlineMaxBytes-1) + "é end"

func connectMissions(t *testing.T, opts Options) (*missionsAPI, func(string, map[string]any) (string, bool), map[string]bool) {
	t.Helper()
	f := &missionsAPI{sent: map[string]string{}}
	backend := httptest.NewServer(f)
	t.Cleanup(backend.Close)
	opts.APIBase, opts.Token = backend.URL, testToken
	s, err := NewServer(api.NewClient(backend.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "missions-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	return f, call, listedTools(t, ctx, cs)
}

func TestMissionTools(t *testing.T) {
	f, call, listed := connectMissions(t, Options{AllowWrites: true, Toolsets: []string{ToolsetMissions}})
	for _, name := range missionTools {
		if !listed[name] {
			t.Errorf("%s not listed", name)
		}
	}
	text, bad := call(claimMissionTaskTool, map[string]any{"mission_id": "m1", "labels": []string{"role=fix"}, "lease_seconds": 600})
	if bad || !strings.Contains(text, `"mtask_t"`) || !strings.Contains(text, "use main") || !strings.Contains(f.sent["POST /m1/claims"], `"lease_seconds":600`) {
		t.Fatalf("claim: %v %s", bad, text)
	}
	if text, bad = call(claimMissionTaskTool, map[string]any{"mission_id": "m1", "labels": []string{"role=none"}}); bad || !strings.Contains(text, `"claimed":false`) {
		t.Fatalf("no task: %v %s", bad, text)
	}
	if text, bad = call(updateMissionTaskTool, map[string]any{"mission_id": "m1", "task": 7, "action": "complete"}); !bad || !strings.Contains(text, "needs the token") {
		t.Fatalf("complete without a token: %s", text)
	}
	text, bad = call(updateMissionTaskTool, map[string]any{"mission_id": "m1", "task": 7, "action": "complete", "token": "mtask_t", "result": map[string]any{"pr": 5}, "cost_usd": 0.25})
	if sent := f.sent["POST /m1/tasks/7/complete"]; bad || !strings.Contains(sent, `"result":{"pr":5}`) || !strings.Contains(sent, `"cost_usd":0.25`) {
		t.Fatalf("complete: %s sent %s", text, sent)
	}
	if text, bad = call(waitMissionTool, map[string]any{"mission_id": "m1"}); bad || !strings.Contains(text, `"4.2"`) {
		t.Fatalf("wait: %s", text)
	}
	if text, bad = call(listMissionTasksTool, map[string]any{"mission_id": "gone"}); !bad || !strings.Contains(text, "agent mission invite") {
		t.Fatalf("unknown mission: %s", text)
	}
}

func TestMissionFileTools(t *testing.T) {
	f, call, _ := connectMissions(t, Options{AllowWrites: true, Toolsets: []string{ToolsetMissions}})
	file := func(name string, more map[string]any) map[string]any {
		args := map[string]any{"mission_id": "m1", "task": 7, "name": name}
		maps.Copy(args, more)
		return args
	}
	for _, args := range []map[string]any{{"content": "aGk=", "encoding": "base64"}, {"content": "hi"}} {
		text, bad := call(attachMissionFileTool, file("report.md", args))
		if sent := f.sent["PUT /m1/tasks/7/files/report.md"]; bad || sent != "hi" || !strings.Contains(text, `"report.md"`) {
			t.Fatalf("attach: %s sent %q", text, sent)
		}
	}
	for _, args := range []map[string]any{file("a/b", map[string]any{"content": "x"}), file("report.md", map[string]any{"content": ""}),
		file("report.md", map[string]any{"content": strings.Repeat("x", api.AgentMissionFileInlineMaxBytes+1)}),
		file("report.md", map[string]any{"content": "???", "encoding": "base64"}), file("report.md", map[string]any{"content": "x", "encoding": "zip"})} {
		if text, bad := call(attachMissionFileTool, args); !bad {
			t.Fatalf("attached %v: %s", args["name"], text)
		}
	}
	var got strings.Builder
	for offset := 0; ; {
		text, bad := call(getMissionFileTool, file("long.txt", map[string]any{"offset": offset}))
		var part missionFileView
		if err := json.Unmarshal([]byte(text), &part); bad || err != nil || part.Encoding != "utf-8" || part.Bytes != len(longMissionFile) {
			t.Fatalf("read: %v %.200s", err, text)
		}
		got.WriteString(part.Content)
		if part.NextOffset == 0 {
			break
		}
		offset = part.NextOffset
	}
	if got.String() != longMissionFile {
		t.Fatalf("read %d of %d", got.Len(), len(longMissionFile))
	}
	if text, bad := call(getMissionFileTool, file("shot.png", nil)); bad || !strings.Contains(text, `"base64"`) || !strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("\x89PNG\xff"))) {
		t.Fatalf("a file that is not text: %s", text)
	}
	if text, bad := call(getMissionFileTool, file("none", nil)); !bad {
		t.Fatalf("a missing file: %s", text)
	}
}

func TestMissionToolsNeedAnAccountWideConnection(t *testing.T) {
	_, _, listed := connectMissions(t, Options{Toolsets: []string{ToolsetMissions}})
	if !listed[listMissionsTool] || listed[claimMissionTaskTool] {
		t.Fatalf("read-only connection lists %v", listed)
	}
	_, _, listed = connectMissions(t, Options{AllowWrites: true, Toolsets: []string{ToolsetAll}, Org: "acme"})
	if listed[listMissionsTool] {
		t.Fatal("an organization connection lists missions")
	}
}
