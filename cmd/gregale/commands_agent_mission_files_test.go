package main

// adr: 20261225073835 slice 4
import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMissionFileArgs(t *testing.T) {
	for _, tc := range []struct {
		env, args []string
		mission   string
		number    int
		names     string
	}{
		{nil, []string{runMission, "3", "a.txt"}, runMission, 3, "a.txt"},
		{nil, []string{runMission, "#3"}, runMission, 3, ""},
		{nil, []string{runMission, "a.txt"}, "", 0, ""},
		{nil, []string{"3", "a.txt"}, "", 0, ""},
		{[]string{runMission, "4"}, []string{"a.txt", "b"}, runMission, 4, "a.txt b"},
		{[]string{runMission, "4"}, []string{"5", "a.txt"}, runMission, 5, "a.txt"},
		// Another mission does not get this mission's task number.
		{[]string{runMission, "4"}, []string{"b0000000-0000-4000-8000-000000000001", "a.txt"}, "", 0, ""},
	} {
		env := append(tc.env, "", "")
		t.Setenv(envMissionID, env[0])
		t.Setenv(envMissionTask, env[1])
		mission, number, names, ok := missionFileArgs(tc.args)
		if ok != (tc.mission != "") || mission != tc.mission || number != tc.number || strings.Join(names, " ") != tc.names {
			t.Errorf("%v %v: %q %d %v %v", tc.env, tc.args, mission, number, names, ok)
		}
	}
}

func TestSaveMissionFile(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", ".", "..", ".env", "../x", "a/b", `a\b`, "/etc/x"} {
		if _, err := saveMissionFile(dir, name, []byte("x")); err == nil {
			t.Errorf("saved %q", name)
		}
	}
	path, err := saveMissionFile(dir, "ok.txt", []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saveMissionFile(dir, "ok.txt", []byte("two")); err == nil {
		t.Fatal("replaced a file")
	}
	if b, _ := os.ReadFile(path); string(b) != "one" {
		t.Fatalf("%q", b)
	}
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := saveMissionFile(dir, "link", []byte("x")); err == nil {
		t.Fatal("wrote through a link")
	}
}

func TestMissionFilesAttachAndDownload(t *testing.T) {
	stored := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		switch {
		case r.Method == "PUT":
			b, _ := io.ReadAll(r.Body)
			stored[name] = string(b)
			_ = json.NewEncoder(w).Encode(api.AgentMissionFile{Task: 1, Name: name, Bytes: int64(len(b))})
		case strings.Contains(r.URL.Path, "/files/"):
			_, _ = io.WriteString(w, stored[name])
		default:
			_ = json.NewEncoder(w).Encode(api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 1},
				Files: []api.AgentMissionFile{{Task: 1, Name: "my report.md"}, {Task: 2, Name: "other"}}})
		}
	}))
	t.Cleanup(srv.Close)
	client := api.NewClient(srv.URL, "k")
	path := filepath.Join(t.TempDir(), "my report.md")
	if err := os.WriteFile(path, []byte("# Done"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "in")
	if code := missionFilesAttach(t.Context(), client, runMission, 1, []string{path}, ""); code != 0 || stored["my report.md"] != "# Done" {
		t.Fatalf("attach: %d %v", code, stored)
	}
	// Without names it takes the task's own files.
	if code := missionFilesDownload(t.Context(), client, runMission, 1, nil, out); code != 0 {
		t.Fatal(code)
	}
	if b, err := os.ReadFile(filepath.Join(out, "my report.md")); err != nil || string(b) != "# Done" {
		t.Fatalf("%q %v", b, err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 1 {
		t.Fatalf("%v", entries)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := missionFilesAttach(t.Context(), client, runMission, 1, []string{empty}, ""); code == 0 {
		t.Fatal("attached an empty file")
	}
}

// watchAPI is a mission that ends after one event.
type watchAPI struct {
	state   string
	fails   int // answers 503 this many times
	refused bool
	// threadFails is how many reads of the question's thread fail first.
	threadFails int
	reads       int
}

func (a *watchAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	problem := func(status int) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(api.Problem{Status: status, Code: "x", Title: "No"})
	}
	if a.refused {
		problem(http.StatusNotFound)
		return
	}
	question := api.AgentMissionTaskMessage{Seq: 5, Task: 1, Kind: "question", Author: "fix-bot", Body: "Which branch?"}
	switch path := strings.SplitAfter(r.URL.Path, runMission)[1]; path {
	case "/feed":
		switch after := r.URL.Query().Get("after"); after {
		case api.AgentMissionFeedLatest:
			_ = json.NewEncoder(w).Encode(api.AgentMissionFeed{MissionState: "open", Next: "1.1"})
		case "1.1":
			if a.fails--; a.fails >= 0 {
				problem(http.StatusServiceUnavailable)
				return
			}
			again := question
			again.Body = "Which file?"
			_ = json.NewEncoder(w).Encode(api.AgentMissionFeed{MissionState: a.state, Next: "2.2", Items: []api.AgentMissionFeedItem{{Message: &again}}})
		default:
			a.reads++
			_ = json.NewEncoder(w).Encode(api.AgentMissionFeed{MissionState: a.state, Next: "2.2"})
		}
	case "/tasks":
		_ = json.NewEncoder(w).Encode(api.AgentMissionTaskList{Items: []api.AgentMissionTask{{Number: 1, Title: "One", State: "blocked"}}})
	case "/tasks/1/messages":
		if a.threadFails--; a.threadFails >= 0 {
			problem(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(api.AgentMissionTaskMessageList{Messages: []api.AgentMissionTaskMessage{question}})
	default:
		_ = json.NewEncoder(w).Encode(api.AgentMission{ID: runMission, Title: "Fix", State: a.state, BudgetCents: 500, SpentMillicents: 7000})
	}
}

func stdoutOf(t *testing.T, fn func()) string {
	t.Helper()
	buf, restore := captureStdout(t)
	defer restore()
	fn()
	return buf.String()
}

func TestMissionWatch(t *testing.T) {
	watch := func(ctx context.Context, a *watchAPI) int {
		srv := httptest.NewServer(a)
		defer srv.Close()
		return (&missionWatch{client: api.NewClient(srv.URL, "k"), id: runMission, retry: time.Millisecond, patience: time.Minute}).run(ctx)
	}
	for state, want := range map[string]int{"finished": 0, "cancelled": 1, "expired": 1} {
		a := &watchAPI{state: state, fails: 2, threadFails: 1}
		var code int
		text := stdoutOf(t, func() { code = watch(t.Context(), a) })
		if code != want || a.reads != 1 {
			t.Fatalf("%s: exit %d after %d reads", state, code, a.reads)
		}
		for _, line := range []string{"Which branch?", "Which file?", "task answer " + runMission + " 1", "The mission is " + state} {
			if !strings.Contains(text, line) {
				t.Fatalf("%s misses %q:\n%s", state, line, text)
			}
		}
	}
	if code := watch(t.Context(), &watchAPI{refused: true}); code == 0 || code == 130 {
		t.Fatalf("refused: %d", code)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := watch(ctx, &watchAPI{state: "open"}); code != 130 {
		t.Fatalf("interrupted: %d", code)
	}

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	lines := strings.Split(strings.TrimSpace(stdoutOf(t, func() { watch(t.Context(), &watchAPI{state: "finished"}) })), "\n")
	if len(lines) != 2 || !json.Valid([]byte(lines[0])) || !strings.HasPrefix(lines[1], `{"mission":`) {
		t.Fatalf("json: %q", lines)
	}
}
